// SPDX-License-Identifier: MPL-2.0

// Package nodectl provides the functionality for the nodectl binary for
// controlling OpenBao nodes from the Keepsmith agent.
package nodectl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"

	"github.com/keepsmith/agent/internal/types"
)

const (
	logrotateConfigPath = "/etc/keepsmith/logrotate-openbao.conf"
	logrotateStatePath  = "/var/lib/logrotate/openbao.status"

	// uploadTimeout bounds a single periodic upload.
	uploadTimeout = 15 * time.Second

	// flushTimeout bounds the final rotation and upload performed when the run
	// loop's context is cancelled.
	flushTimeout = 120 * time.Second

	apiGateCheckInterval = 5 * time.Second
)

// Service manages an OpenBao node in the same process space.
//
// It provides the following functionality:
//
//   - periodic upload of rotated audit logs to an S3 bucket
//   - shutdown node
//   - API gate, to prevent access to the API during cluster initialization
//
// Shutdown node:
//
//   - waits for any in-progress upload to finish
//   - shuts down OpenBao systemd service
//   - rotates and uploads audit logs
type Service struct {
	s3Client                S3Client
	commandFunc             types.CommandFunc
	auditLogsBucketName     string
	auditLogsUploadInterval time.Duration
	deviceNamesToDirs       map[string]string
	instanceID              string
	shutdownMu              sync.Mutex
	shutdownDone            bool
	closeC                  chan struct{}
	closedC                 chan struct{}
	apiGate                 *APIGate
	logger                  *slog.Logger
}

// S3Client is an S3 client.
type S3Client interface {
	PutObject(ctx context.Context, params *s3.PutObjectInput, optFns ...func(*s3.Options)) (*s3.PutObjectOutput, error)
	ListObjectsV2(ctx context.Context, params *s3.ListObjectsV2Input, optFns ...func(*s3.Options)) (*s3.ListObjectsV2Output, error)
}

// NewService returns a new [*Service].
func NewService(
	s3Client S3Client,
	instanceID string,
	commandFunc types.CommandFunc,
	deviceNamesToDirs map[string]string,
	bucketName string,
	auditLogsUploadInterval time.Duration,
	apiGate *APIGate,
	logger *slog.Logger,
) *Service {
	return &Service{
		s3Client:                s3Client,
		instanceID:              instanceID,
		commandFunc:             commandFunc,
		auditLogsBucketName:     bucketName,
		auditLogsUploadInterval: auditLogsUploadInterval,
		deviceNamesToDirs:       deviceNamesToDirs,
		closeC:                  make(chan struct{}, 1),
		closedC:                 make(chan struct{}, 1),
		logger:                  logger,
		apiGate:                 apiGate,
	}
}

// Run uploads audit logs periodically, and flushes them before returning if
// ctx is cancelled.
func (s *Service) Run(ctx context.Context) error {
	defer close(s.closedC)

	timer := time.NewTimer(s.auditLogsUploadInterval)
	defer timer.Stop()

	gateTicker := time.NewTicker(apiGateCheckInterval)
	defer gateTicker.Stop()
	s.checkAPIGate(ctx)

	for {
		select {
		case <-timer.C:
			s.uploadPeriodically(ctx)
			timer.Reset(s.auditLogsUploadInterval)
		case <-gateTicker.C:
			s.checkAPIGate(ctx)
		case <-s.closeC:
			return nil
		case <-ctx.Done():
			s.uploadOnClose(ctx)
			return ctx.Err()
		}
	}
}

func (s *Service) checkAPIGate(ctx context.Context) {
	if err := s.apiGate.Check(ctx); err != nil && ctx.Err() == nil {
		s.logger.Warn("Error checking API gate status. The gate remains closed.", "err", err)
	}
}

func (s *Service) uploadPeriodically(ctx context.Context) {
	uploadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), uploadTimeout)
	defer cancel()

	s.uploadRotatedLogs(uploadCtx)
}

func (s *Service) uploadOnClose(ctx context.Context) {
	// Avoid deadlock: yield to an ongoing shutdown if it exists.
	if !s.shutdownMu.TryLock() {
		return
	}
	defer s.shutdownMu.Unlock()

	if s.shutdownDone {
		return
	}

	s.logger.Info("Flushing audit logs before shutdown...")

	flushCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), flushTimeout)
	defer cancel()

	if err := s.forceRotate(flushCtx); err != nil {
		s.logger.Error("Error rotating audit logs before shutdown", "err", err)
	}

	s.uploadRotatedLogs(flushCtx)
}

// stop stops the uploader periodically uploading logs, waiting for any active
// uploads to complete before returning.
func (s *Service) stop() {
	s.closeC <- struct{}{}
	<-s.closedC
}

// Handler returns an HTTP handler providing a single POST /shutdown endpoint.
func (s *Service) Handler() http.Handler {
	const shutdownPath = "/shutdown"

	jsonResponse := func(w http.ResponseWriter, statusCode int, success bool) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(statusCode)
		if err := json.NewEncoder(w).Encode(map[string]any{"success": success}); err != nil {
			s.logger.Error("Error writing body", "err", err)
		}
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != shutdownPath {
			jsonResponse(w, http.StatusNotFound, false)
			return
		}

		s.logger.Info("Received shutdown request")
		defer s.logger.Info("Completed processing shutdown request")

		// Detach context, so that if the client times out we want to continue
		// regardless. If the client then retries it will be caught by the mutex and
		// block until complete.
		if err := s.doShutdownOnce(context.WithoutCancel(r.Context())); err != nil {
			s.logger.Error("Error shutting down node", "err", err)
			jsonResponse(w, http.StatusInternalServerError, false)
			return
		}

		jsonResponse(w, http.StatusOK, true)
	})
}

func (s *Service) doShutdownOnce(ctx context.Context) error {
	s.shutdownMu.Lock()
	defer s.shutdownMu.Unlock()

	if s.shutdownDone {
		return nil
	}

	if err := s.doShutdown(ctx); err != nil {
		return err
	}

	s.shutdownDone = true

	return nil
}

func (s *Service) doShutdown(ctx context.Context) error {
	s.stop()

	if err := s.shutdownService(ctx); err != nil {
		return fmt.Errorf("shutdown service: %w", err)
	}

	if err := s.forceRotate(ctx); err != nil {
		return fmt.Errorf("force rotate: %w", err)
	}

	if ok := s.uploadRotatedLogs(ctx); !ok {
		return errors.New("failed to upload rotated logs")
	}

	return nil
}

func (s *Service) shutdownService(ctx context.Context) error {
	s.logger.Info("Shutting down OpenBao systemd service...")

	cmd := s.commandFunc(ctx, "sudo", "systemctl", "stop", "openbao")
	if output, err := cmd.CombinedOutput(); err != nil {
		var exitCode *int
		if cmd.ProcessState != nil {
			exitCodeVal := cmd.ProcessState.ExitCode()
			exitCode = &exitCodeVal
		}
		s.logger.Error("Command failed", "name", cmd.Path, "args", cmd.Args, "exit_code", exitCode, "output", string(output))
		return fmt.Errorf("run command: %w", err)
	}

	defer s.logger.Info("Shut down OpenBao systemd service")

	return nil
}

// forceRotate calls logrotate for OpenBao logs with --force.
func (s *Service) forceRotate(ctx context.Context) error {
	s.logger.Info("Rotating audit logs...")

	cmd := s.commandFunc(ctx, "sudo", "/usr/sbin/logrotate", "--force", "--state", logrotateStatePath, logrotateConfigPath)
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("force logrotate: %w: %s", err, string(output))
	}

	s.logger.Info("Rotated audit logs")

	return nil
}

// uploadRotatedLogResult is returned by UploadRotatedLogs.
type uploadRotatedLogResult struct {
	UploadCount   int
	UploadedBytes int64
	UploadErrors  []error
}

// uploadRotatedLogs uploads rotate logs into a bucket in the same AWS
// account, logging the result.
//
// Returns true if all logs were uploaded successfully.
func (s *Service) uploadRotatedLogs(ctx context.Context) bool {
	s.logger.Info("Uploading rotated audit logs...")

	deviceNames := slices.Collect(maps.Keys(s.deviceNamesToDirs))
	slices.Sort(deviceNames)

	var result uploadRotatedLogResult
	for _, deviceName := range deviceNames {
		dir := s.deviceNamesToDirs[deviceName]

		uploadCount, uploadedBytes, uploadErr := s.uploadDir(ctx, dir)

		if uploadErr != nil {
			if errors.Is(uploadErr, fs.ErrNotExist) {
				s.logger.Warn("Log directory does not exist, skipping", "dir", dir)
			} else {
				uploadErr = fmt.Errorf("%s: %w", deviceName, uploadErr)
				result.UploadErrors = append(result.UploadErrors, uploadErr)
			}
		} else {
			result.UploadCount += uploadCount
			result.UploadedBytes += uploadedBytes
		}
	}

	args := []any{"upload_count", result.UploadCount, "uploaded_bytes", result.UploadedBytes}
	if len(result.UploadErrors) > 0 {
		var errString string
		if result.UploadCount == 0 {
			errString = "Error uploading rotated audit logs (all attempted uploads failed)"
		} else {
			errString = fmt.Sprintf("Error uploading rotated audit logs (%d of %d uploads failed)", len(result.UploadErrors), len(result.UploadErrors)+result.UploadCount)
		}

		s.logger.Error(errString, append([]any{"upload_errors", result.UploadErrors}, args...)...)
		return false
	}

	s.logger.Info("Uploaded rotated audit logs", args...)
	return true
}

// uploadDir uploads all of the rotated audit log files in the provided dir.
func (s *Service) uploadDir(ctx context.Context, dir string) (uploadCount int, uploadedBytes int64, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0, fmt.Errorf("read dir %s: %w", dir, err)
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
		info, infoErr := entry.Info()
		if infoErr != nil {
			errs = errors.Join(errs, fmt.Errorf("%s: info: %w", path, infoErr))
			continue
		}

		modTime := info.ModTime().UTC()
		prefixes[s.keyPrefix(dir, modTime)] = struct{}{}
		pending = append(pending, pendingUpload{path: path, key: s.key(dir, path, modTime)})
	}

	uploaded, err := s.listUploadedKeys(ctx, prefixes)
	if err != nil {
		return 0, 0, errors.Join(errs, fmt.Errorf("list uploaded keys for %s: %w", dir, err))
	}

	var totalUploadCount int
	var totalUploadedBytes int64
	for _, p := range pending {
		if _, ok := uploaded[p.key]; ok {
			s.logger.Info("Skipping already uploaded audit log", "path", p.path)
			continue
		}

		uploadedBytes, err := s.upload(ctx, p.key, p.path)
		if err != nil {
			// If the context has failed, we can't continue.
			if ctx.Err() != nil {
				return totalUploadCount, totalUploadedBytes, err
			}
			errs = errors.Join(errs, fmt.Errorf("%s: %w", p.path, err))
			continue
		}

		totalUploadCount++
		totalUploadedBytes += uploadedBytes
	}

	return totalUploadCount, totalUploadedBytes, errs
}

func (s *Service) keyPrefix(dir string, modTime time.Time) string {
	return fmt.Sprintf("audit-logs/%d/%02d/%02d/%s/%s/",
		modTime.Year(), modTime.Month(), modTime.Day(),
		s.instanceID,
		filepath.Base(dir),
	)
}

func (s *Service) key(dir string, path string, modTime time.Time) string {
	return s.keyPrefix(dir, modTime) + filepath.Base(path)
}

func (s *Service) listUploadedKeys(ctx context.Context, prefixes map[string]struct{}) (map[string]struct{}, error) {
	keys := make(map[string]struct{})
	for prefix := range prefixes {
		var token *string
		for {
			out, err := s.s3Client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
				Bucket:            new(s.auditLogsBucketName),
				Prefix:            new(prefix),
				ContinuationToken: token,
			})
			if err != nil {
				return nil, fmt.Errorf("list objects %s: %w", prefix, err)
			}

			for _, obj := range out.Contents {
				if key := awssdk.ToString(obj.Key); key != "" {
					keys[key] = struct{}{}
				}
			}

			if !awssdk.ToBool(out.IsTruncated) {
				break
			}

			token = out.NextContinuationToken
		}
	}

	return keys, nil
}

func (s *Service) upload(ctx context.Context, key string, path string) (int64, error) {
	f, err := os.Open(path) //nolint:gosec // Safe to pass variable to os.Open
	if err != nil {
		return 0, fmt.Errorf("open: %w", err)
	}
	defer f.Close() //nolint:errcheck

	info, err := f.Stat()
	if err != nil {
		return 0, fmt.Errorf("stat: %w", err)
	}

	s.logger.Info("Uploading audit log", "path", path, "key", key, "size", info.Size())

	_, err = s.s3Client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        new(s.auditLogsBucketName),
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
	if apiErr, ok := errors.AsType[smithy.APIError](err); ok {
		return apiErr.ErrorCode() == "PreconditionFailed"
	}
	return false
}

// isRotatedLog returns true if the file looks like a rotated log file, e.g.
// audit.log.gz.
func isRotatedLog(name string) bool {
	return strings.Contains(name, ".log") && !strings.HasSuffix(name, ".log")
}
