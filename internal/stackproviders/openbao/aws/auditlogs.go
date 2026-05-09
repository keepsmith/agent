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

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"

	"github.com/stackforger/agent/internal/cloudproviders/aws"
)

// AuditLogsUploader uploads rotated OpenBao audit log files to S3.
type AuditLogsUploader struct {
	s3Client   aws.S3Client
	bucketName string
	instanceID string
	logger     *slog.Logger
}

// NewAuditLogsUploader returns a new *AuditLogsUploader.
func NewAuditLogsUploader(
	s3Client aws.S3Client,
	bucketName string,
	instanceID string,
	logger *slog.Logger,
) *AuditLogsUploader {
	return &AuditLogsUploader{
		s3Client:   s3Client,
		bucketName: bucketName,
		instanceID: instanceID,
		logger:     logger,
	}
}

// UploadRotatedLogs scans the audit log directories for rotated log files
// and uploads any that haven't already been uploaded to S3.
func (u *AuditLogsUploader) UploadRotatedLogs(ctx context.Context) error {
	dirs := []string{
		"/var/log/openbao",
		"/var/log/openbao-secondary",
	}

	for _, dir := range dirs {
		if err := u.uploadDir(ctx, dir); err != nil {
			if errors.Is(err, context.Canceled) {
				return err
			}
			u.logger.Error("Failed to upload audit logs from dir", "dir", dir, "err", err)
		}
	}

	return nil
}

func (u *AuditLogsUploader) uploadDir(ctx context.Context, dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read dir: %w", err)
	}

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}

		if !isRotatedLog(entry.Name()) {
			continue
		}

		path := filepath.Join(dir, entry.Name())
		if err := u.upload(ctx, dir, path); err != nil {
			u.logger.Error("Failed to upload audit log", "path", path, "err", err)
			continue
		}
	}

	return nil
}

func (u *AuditLogsUploader) upload(ctx context.Context, dir string, path string) error {
	f, err := os.Open(path) //nolint:gosec // Safe to pass variable to os.Open
	if err != nil {
		return fmt.Errorf("open: %w", err)
	}
	defer f.Close() //nolint:errcheck

	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat: %w", err)
	}

	modTime := info.ModTime().UTC()
	key := fmt.Sprintf("audit-logs/%d/%02d/%02d/%s/%s/%s",
		modTime.Year(), modTime.Month(), modTime.Day(),
		u.instanceID,
		filepath.Base(dir),
		filepath.Base(path),
	)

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
			u.logger.Info("Audit log already uploaded, skipping", "path", path, "key", key)
			return nil
		}
		return fmt.Errorf("put object: %w", err)
	}

	return nil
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

// isRotatedLog returns true if the filename looks like a rotated log file
// (e.g. "audit.log.1", "audit.log.2.gz") rather than the active log file.
func isRotatedLog(name string) bool {
	return strings.Contains(name, ".log.")
}
