//go:build aws && openbao

package aws

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"

	"github.com/stackforger/agent/internal/cloudproviders/aws"
	openbaov1 "github.com/stackforger/agent/internal/generated/grpc/openbao/v1"
	sharedv1 "github.com/stackforger/agent/internal/generated/grpc/shared/v1"
	openbaotypes "github.com/stackforger/agent/internal/stackproviders/openbao/types"
	"github.com/stackforger/agent/internal/types"
)

const (
	logrotateConfigPath = "/etc/stackforger/logrotate-openbao.conf"
	logrotateStatePath  = "/var/lib/logrotate/openbao.status"
)

var deviceNamesToDirs = map[string]string{
	"primary":   "/var/log/openbao",
	"secondary": "/var/log/openbao-secondary",
}

// AuditLogsUploader uploads rotated OpenBao audit log files to S3.
type AuditLogsUploader struct {
	s3Client    aws.S3Client
	apiClient   openbaotypes.APIClient
	commandFunc types.CommandFunc
	bucketName  string
	instanceID  string
	logger      *slog.Logger
}

// NewAuditLogsUploader returns a new *AuditLogsUploader.
func NewAuditLogsUploader(
	s3Client aws.S3Client,
	apiClient openbaotypes.APIClient,
	commandFunc types.CommandFunc,
	bucketName string,
	instanceID string,
	logger *slog.Logger,
) *AuditLogsUploader {
	return &AuditLogsUploader{
		s3Client:    s3Client,
		apiClient:   apiClient,
		commandFunc: commandFunc,
		bucketName:  bucketName,
		instanceID:  instanceID,
		logger:      logger,
	}
}

// ForceRotate calls logrotate for OpenBao logs with --force.
func (u *AuditLogsUploader) ForceRotate(ctx context.Context) error {
	cmd := u.commandFunc(ctx, "sudo", "/usr/sbin/logrotate", "--force", "--state", logrotateStatePath, logrotateConfigPath)
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("force logrotate: %w: %s", err, string(output))
	}

	return nil
}

// UploadRotatedLogs scans the audit log directories for rotated log files
// and uploads any that haven't already been uploaded to S3, and records the
// upload with the API.
func (u *AuditLogsUploader) UploadRotatedLogs(ctx context.Context) error {
	uploads := make([]*openbaov1.AuditLogUpload, 0, len(deviceNamesToDirs))

	defer func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()

		if _, reqErr := u.apiClient.RecordUploadAuditLogs(ctx, &openbaov1.RecordUploadAuditLogsRequest{
			NodeIdentity: &sharedv1.NodeIdentity{
				CloudProvider:   sharedv1.CloudProvider_CLOUD_PROVIDER_AWS,
				CloudInstanceId: u.instanceID,
			},
			Uploads: uploads,
		}); reqErr != nil {
			u.logger.Error("Error recording audit log upload", "err", reqErr)
		}
	}()

	var err error
	for deviceName, dir := range deviceNamesToDirs {
		n, uploadErr := u.uploadDir(ctx, dir)

		var errPtr *string
		if uploadErr != nil {
			err = errors.Join(err, uploadErr)
			errPtr = new(uploadErr.Error())
		}

		uploads = append(uploads, &openbaov1.AuditLogUpload{
			DeviceName:    deviceName,
			UploadedBytes: n,
			UploadError:   errPtr,
		})
	}

	return err
}

func (u *AuditLogsUploader) uploadDir(ctx context.Context, dir string) (int64, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, fmt.Errorf("read dir %s: %w", dir, err)
	}

	type pendingUpload struct {
		path string
		key  string
	}

	var errs error
	var pending []pendingUpload
	prefixes := make(map[string]struct{})

	for _, entry := range entries {
		if entry.IsDir() || !isRotatedLog(entry.Name()) {
			continue
		}

		path := filepath.Join(dir, entry.Name())
		info, err := entry.Info()
		if err != nil {
			errs = errors.Join(errs, fmt.Errorf("%s: info: %w", path, err))
			continue
		}

		modTime := info.ModTime().UTC()
		prefixes[u.keyPrefix(dir, modTime)] = struct{}{}
		pending = append(pending, pendingUpload{path: path, key: u.key(dir, path, modTime)})
	}

	uploaded, err := u.listUploadedKeys(ctx, prefixes)
	if err != nil {
		return 0, errors.Join(errs, fmt.Errorf("list uploaded keys for %s: %w", dir, err))
	}

	var total int64
	for _, p := range pending {
		if _, ok := uploaded[p.key]; ok {
			continue
		}

		n, err := u.upload(ctx, p.key, p.path)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return total, err
			}
			errs = errors.Join(errs, fmt.Errorf("%s: %w", p.path, err))
			continue
		}

		total += n
	}

	return total, errs
}

func (u *AuditLogsUploader) keyPrefix(dir string, modTime time.Time) string {
	return fmt.Sprintf("audit-logs/%d/%02d/%02d/%s/%s/",
		modTime.Year(), modTime.Month(), modTime.Day(),
		u.instanceID,
		filepath.Base(dir),
	)
}

func (u *AuditLogsUploader) key(dir string, path string, modTime time.Time) string {
	return u.keyPrefix(dir, modTime) + filepath.Base(path)
}

func (u *AuditLogsUploader) listUploadedKeys(ctx context.Context, prefixes map[string]struct{}) (map[string]struct{}, error) {
	keys := make(map[string]struct{})
	for prefix := range prefixes {
		var token *string
		for {
			out, err := u.s3Client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
				Bucket:            new(u.bucketName),
				Prefix:            new(prefix),
				ContinuationToken: token,
			})
			if err != nil {
				return nil, fmt.Errorf("list objects %s: %w", prefix, err)
			}

			for _, obj := range out.Contents {
				if obj.Key != nil {
					keys[*obj.Key] = struct{}{}
				}
			}

			if out.IsTruncated == nil || !*out.IsTruncated {
				break
			}

			token = out.NextContinuationToken
		}
	}

	return keys, nil
}

func (u *AuditLogsUploader) upload(ctx context.Context, key string, path string) (int64, error) {
	f, err := os.Open(path) //nolint:gosec // Safe to pass variable to os.Open
	if err != nil {
		return 0, fmt.Errorf("open: %w", err)
	}
	defer f.Close() //nolint:errcheck

	info, err := f.Stat()
	if err != nil {
		return 0, fmt.Errorf("stat: %w", err)
	}

	u.logger.Info("Uploading audit log", "path", path, "key", key, "size", info.Size())

	_, err = u.s3Client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        new(u.bucketName),
		Key:           new(key),
		Body:          f,
		ContentLength: awssdk.Int64(info.Size()),
		IfNoneMatch:   new("*"),
	})
	if err != nil {
		if isPreconditionFailed(err) {
			return 0, fmt.Errorf("object already exists despite not being listed: %s", key)
		}
		return 0, fmt.Errorf("put object: %w", err)
	}

	return info.Size(), nil
}

// isPreconditionFailed returns true if the error indicates the If-None-Match
// condition was not met (object already exists).
func isPreconditionFailed(err error) bool {
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		return apiErr.ErrorCode() == "PreconditionFailed"
	}
	return false
}

func isRotatedLog(name string) bool {
	return strings.Contains(name, ".log") && !strings.HasSuffix(name, ".log")
}
