// SPDX-License-Identifier: MPL-2.0

//go:build aws && openbao

package aws

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"time"
	"uuid"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"

	cloudprovidersaws "github.com/keepsmith/agent/internal/cloudproviders/aws"
)

// StackInitializationClaimer is responsible for claiming the right to
// initialize a stack.
type StackInitializationClaimer struct {
	s3Client      cloudprovidersaws.S3Client
	bucketName    string
	retryInterval time.Duration
	logger        *slog.Logger
}

// NewStackInitializationClaimer creates a new [StackInitializationClaimer].
func NewStackInitializationClaimer(
	s3Client cloudprovidersaws.S3Client,
	bucketName string,
	retryInterval time.Duration,
	logger *slog.Logger,
) *StackInitializationClaimer {
	return &StackInitializationClaimer{
		s3Client:      s3Client,
		bucketName:    bucketName,
		retryInterval: retryInterval,
		logger:        logger,
	}
}

// StackInitializationClaimResult is the result of an attempted stack
// initialization claim.
type StackInitializationClaimResult int

// StackInitializationClaimResult constants.
const (
	StackInitializationClaimResultUnspecified StackInitializationClaimResult = iota
	StackInitializationClaimResultAcquired
	StackInitializationClaimResultAlreadyClaimed
)

// String implements [fmt.Stringer].
func (r StackInitializationClaimResult) String() string {
	switch r {
	case StackInitializationClaimResultUnspecified:
		return "unspecified"
	case StackInitializationClaimResultAcquired:
		return "acquired"
	case StackInitializationClaimResultAlreadyClaimed:
		return "already_claimed"
	default:
		return "unknown"
	}
}

// ClaimBody is the body of the stack initialization claim.
type ClaimBody struct {
	IdempotencyKey uuid.UUID `json:"idempotency_key"`
	InstanceID     string    `json:"instance_id"`
}

// Claim attempts to claim the right to initialize a stack.
func (c *StackInitializationClaimer) Claim(ctx context.Context, instanceID string) (StackInitializationClaimResult, error) {
	claimBody := ClaimBody{IdempotencyKey: uuid.New(), InstanceID: instanceID}

	const timeout = 3 * time.Minute
	ctx, cancel := context.WithTimeoutCause(ctx, timeout, fmt.Errorf("timed out after %v claiming stack initialization", timeout))
	defer cancel()

	ticker := time.NewTicker(c.retryInterval)
	defer ticker.Stop()

	for {
		result, retry, err := c.claim(ctx, claimBody)
		if err != nil {
			c.logger.Error("Error claiming stack initialization", "err", err, "retry", retry)
			if !retry {
				return StackInitializationClaimResultUnspecified, err
			}
		} else {
			return result, nil
		}

		select {
		case <-ticker.C:
			// continue
		case <-ctx.Done():
			return StackInitializationClaimResultUnspecified, context.Cause(ctx)
		}
	}

}

func (c *StackInitializationClaimer) claim(ctx context.Context, claimBody ClaimBody) (StackInitializationClaimResult, bool, error) {
	const key = "openbao/bootstrap/claim.json"

	claimBodyBytes, err := json.Marshal(claimBody)
	if err != nil {
		return StackInitializationClaimResultUnspecified, false, fmt.Errorf("marshal JSON: %w", err)
	}

	_, err = c.s3Client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:      new(c.bucketName),
		Key:         new(key),
		Body:        bytes.NewReader(claimBodyBytes),
		ContentType: new("application/json"),
		IfNoneMatch: new("*"),
	})
	if err != nil {
		if ctx.Err() == nil && isAmbiguousError(err) {
			getObjectOutput, getErr := c.s3Client.GetObject(ctx, &s3.GetObjectInput{
				Bucket: new(c.bucketName),
				Key:    new(key),
			})
			if getErr != nil {
				if apiErr, ok := errors.AsType[smithy.APIError](getErr); ok && apiErr.ErrorCode() == "NoSuchKey" {
					return StackInitializationClaimResultUnspecified, true, fmt.Errorf("get object: %w", getErr)
				}

				return StackInitializationClaimResultUnspecified, false, fmt.Errorf("get object: %w", getErr)
			}
			defer getObjectOutput.Body.Close() //nolint:errcheck

			var gotClaimBody ClaimBody
			if err := json.NewDecoder(getObjectOutput.Body).Decode(&gotClaimBody); err != nil {
				return StackInitializationClaimResultUnspecified, false, fmt.Errorf("decode claim body: %w", err)
			}

			if gotClaimBody.IdempotencyKey == claimBody.IdempotencyKey {
				return StackInitializationClaimResultAcquired, false, nil
			}

			return StackInitializationClaimResultAlreadyClaimed, false, nil
		}

		return StackInitializationClaimResultUnspecified, false, fmt.Errorf("put object: %w", err)
	}

	return StackInitializationClaimResultAcquired, false, nil
}

func isAmbiguousError(err error) bool {
	if apiErr, ok := errors.AsType[smithy.APIError](err); ok {
		errCode := apiErr.ErrorCode()
		return errCode == "PreconditionFailed" || errCode == "ConditionalRequestConflict"
	}

	if netErr, ok := errors.AsType[net.Error](err); ok && netErr.Timeout() {
		return true
	}

	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}

	return false
}
