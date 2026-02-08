//go:build aws

package aws

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"

	"github.com/stackforger/agent/internal/types"
)

const leaseDuration = 5 * time.Minute // TODO: make configurable

// Leaser manages leases with an S3 bucket.
type Leaser struct {
	bucketName string
	s3Client   S3Client
	logger     *slog.Logger
}

// NewLeaser builds a new AWSLeaser.
func NewLeaser(bucketName string, s3Client S3Client, logger *slog.Logger) *Leaser {
	return &Leaser{bucketName: bucketName, s3Client: s3Client, logger: logger}
}

type leasePayload struct {
	Owner     string    `json:"owner"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Lease attempts to take a lease.
//
// If it fails, it may return [types.ErrLeaseUnavalable] which indicates that
// the lease is held by another user. It may also return [types.ErrRetriable];
// in this case, the caller should retry with backoff and attempt to obtain the
// lease again.
func (l *Leaser) Lease(ctx context.Context, key string, owner string) (types.Lease, error) {
	l.logger.Info("Obtaining lease", "key", key)

	payload, etag, err := l.checkIfLeaseHeld(ctx, key)
	if err != nil {
		return types.Lease{}, fmt.Errorf("check lease: %w", err)
	}
	exists := etag != nil

	if exists && payload.ExpiresAt.After(time.Now()) {
		l.logger.Warn("Obtaining lease failed", "owner", payload.Owner, "expires", payload.ExpiresAt)
		return types.Lease{}, types.ErrLeaseUnavailable
	}

	newPayload, err := json.Marshal(leasePayload{Owner: owner, ExpiresAt: time.Now().Add(leaseDuration)})
	if err != nil {
		return types.Lease{}, fmt.Errorf("marshal payload: %w", err)
	}

	putObjectInput := &s3.PutObjectInput{
		Bucket:      aws.String(l.bucketName),
		Key:         aws.String(l.buildS3Key(key)),
		Body:        bytes.NewReader(newPayload),
		ContentType: aws.String("application/json"),
	}

	if exists {
		putObjectInput.IfMatch = etag
	} else {
		putObjectInput.IfNoneMatch = aws.String("*")
	}

	putObjectOutput, err := l.s3Client.PutObject(ctx, putObjectInput)
	if err != nil {
		var apiErr smithy.APIError
		if errors.As(err, &apiErr) {
			switch apiErr.ErrorCode() {
			case "PreconditionFailed", "ConditionalRequestConflict":
				return types.Lease{}, types.ErrLeaseRetriable
			default:
				return types.Lease{}, fmt.Errorf("received %q from API request: %w", apiErr.ErrorCode(), err)
			}
		} else {
			return types.Lease{}, fmt.Errorf("put object: %w", err)
		}
	}

	return types.Lease{
		ID:  deref(putObjectOutput.ETag),
		Key: key,
	}, nil
}

// IsHeld checks if a lease if held, and returns the owner (and true) if so.
func (l *Leaser) IsHeld(ctx context.Context, key string) (string, bool, error) {
	payload, eTag, err := l.checkIfLeaseHeld(ctx, key)
	switch {
	case err != nil:
		return "", false, fmt.Errorf("check if lease held: %w", err)
	case eTag == nil:
		return "", false, nil
	}

	return payload.Owner, true, nil
}

// checkIfLeaseHold fetches an existing lease for this key. It may return a zero
// value leasePayload and nil etag, if the lease does not exist. If leasePayload
// is non-zero then etag is guaranteed to be a non-nil pointer to a non-zero
// string value.
func (l *Leaser) checkIfLeaseHeld(ctx context.Context, key string) (_ leasePayload, etag *string, _ error) {
	getObjectOutput, err := l.s3Client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(l.bucketName),
		Key:    aws.String(l.buildS3Key(key)),
	})
	if err != nil {
		var apiErr smithy.APIError
		if errors.As(err, &apiErr) && apiErr.ErrorCode() == "NoSuchKey" {
			return leasePayload{}, nil, nil
		}
		return leasePayload{}, nil, fmt.Errorf("get object: %w", err)
	}
	defer getObjectOutput.Body.Close() //nolint:errcheck

	payload, err := readPayload(getObjectOutput.Body)
	if err != nil {
		return leasePayload{}, nil, fmt.Errorf("read payload: %w", err)
	}

	if getObjectOutput.ETag == nil || *getObjectOutput.ETag == "" {
		return leasePayload{}, nil, errors.New("etag missing")
	}

	return payload, getObjectOutput.ETag, nil
}

func readPayload(r io.Reader) (leasePayload, error) {
	body, err := io.ReadAll(r)
	if err != nil {
		return leasePayload{}, fmt.Errorf("read lease payload: %w", err)
	}

	var p leasePayload
	if err = json.Unmarshal(body, &p); err != nil {
		return leasePayload{}, fmt.Errorf("unmarshal lease payload: %w", err)
	}

	return p, nil
}

// Release releases a lease.
//
// It may return [types.ErrLeaseUnavailable] which indicates that another caller
// now holds the lock.
func (l *Leaser) Release(ctx context.Context, lease types.Lease) error {
	l.logger.Info("Releasing lease", "key", lease.Key)

	_, err := l.s3Client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket:  aws.String(l.bucketName),
		Key:     aws.String(l.buildS3Key(lease.Key)),
		IfMatch: aws.String(lease.ID),
	})
	if err != nil {
		var apiErr smithy.APIError
		if errors.As(err, &apiErr) {
			switch apiErr.ErrorCode() {
			case "PreconditionFailed":
				return types.ErrLeaseUnavailable
			case "ConditionalRequestConflict":
				return types.ErrLeaseRetriable
			default:
				return fmt.Errorf("received %q from API request: %w", apiErr.ErrorCode(), err)
			}
		} else {
			return fmt.Errorf("delete object: %w", err)
		}
	}

	return nil
}

// ForceRelease force releases a lease.
func (l *Leaser) ForceRelease(ctx context.Context, key string) error {
	l.logger.Info("Force-releasing lease", "key", key)

	_, err := l.s3Client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(l.bucketName),
		Key:    aws.String(l.buildS3Key(key)),
	})
	if err != nil {
		var apiErr smithy.APIError
		if errors.As(err, &apiErr) {
			switch apiErr.ErrorCode() {
			case "NoSuchKey":
				return nil
			default:
				return fmt.Errorf("received %q from API request: %w", apiErr.ErrorCode(), err)
			}
		} else {
			return fmt.Errorf("delete object: %w", err)
		}
	}

	return nil
}

func (l *Leaser) buildS3Key(key string) string {
	return fmt.Sprintf("leases/%s.json", key)
}

func deref[T any](v *T) T {
	if v == nil {
		return *new(T)
	}

	return *v
}
