// SPDX-License-Identifier: MPL-2.0

//go:build aws && openbao

package aws_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"
	"uuid"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/keepsmith/agent/internal/generated/mocks"
	"github.com/keepsmith/agent/internal/stackproviders/openbao/aws"
)

func TestStackInitializationClaimer(t *testing.T) {
	const instanceID = "i-123"

	logger := slog.New(slog.NewTextHandler(t.Output(), nil))

	testCases := []struct {
		name      string
		mocksFunc func(s3Client *mocks.S3Client)
		want      aws.StackInitializationClaimResult
		wantErr   string
	}{
		{
			name: "success",
			mocksFunc: func(s3Client *mocks.S3Client) {
				s3Client.EXPECT().PutObject(mock.Anything, mock.Anything).
					Run(func(_ context.Context, input *s3.PutObjectInput, _ ...func(*s3.Options)) {
						assert.Equal(t, "my-bucket", *input.Bucket)
						assert.Equal(t, "openbao/bootstrap/claim.json", *input.Key)
						assert.Equal(t, "application/json", *input.ContentType)
						assert.Equal(t, "*", *input.IfNoneMatch)
					}).
					Return(&s3.PutObjectOutput{}, nil)
			},
			want: aws.StackInitializationClaimResultAcquired,
		},
		{
			name: "PutObject unretriable error",
			mocksFunc: func(s3Client *mocks.S3Client) {
				s3Client.EXPECT().PutObject(mock.Anything, mock.Anything).
					Return(nil, errors.New("boom"))
			},
			wantErr: "put object: boom",
		},
		{
			name: "PutObject context canceled",
			mocksFunc: func(s3Client *mocks.S3Client) {
				s3Client.EXPECT().PutObject(mock.Anything, mock.Anything).
					Return(nil, context.Canceled)
			},
			wantErr: "put object: context canceled",
		},
		{
			name: "PutObject 412 PreconditionFailed, matching claim",
			mocksFunc: func(s3Client *mocks.S3Client) {
				var idempotencyKey uuid.UUID

				s3Client.EXPECT().PutObject(mock.Anything, mock.Anything).
					Run(func(_ context.Context, input *s3.PutObjectInput, _ ...func(*s3.Options)) {
						var inClaim aws.ClaimBody
						require.NoError(t, json.NewDecoder(input.Body).Decode(&inClaim))

						idempotencyKey = inClaim.IdempotencyKey
					}).
					Return(nil, &smithy.GenericAPIError{Code: "PreconditionFailed"})

				s3Client.EXPECT().GetObject(mock.Anything, mock.Anything).
					RunAndReturn(func(_ context.Context, input *s3.GetObjectInput, _ ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
						assert.Equal(t, "my-bucket", *input.Bucket)
						assert.Equal(t, "openbao/bootstrap/claim.json", *input.Key)

						claimBody := aws.ClaimBody{IdempotencyKey: idempotencyKey, InstanceID: instanceID}
						claimBodyBytes, err := json.Marshal(claimBody)
						require.NoError(t, err)

						return &s3.GetObjectOutput{Body: io.NopCloser(bytes.NewReader(claimBodyBytes))}, nil
					})
			},
			want: aws.StackInitializationClaimResultAcquired,
		},
		{
			name: "PutObject 412 PreconditionFailed, not matching claim",
			mocksFunc: func(s3Client *mocks.S3Client) {
				s3Client.EXPECT().
					PutObject(mock.Anything, mock.Anything).
					Return(nil, &smithy.GenericAPIError{Code: "PreconditionFailed"})

				s3Client.EXPECT().GetObject(mock.Anything, mock.Anything).
					RunAndReturn(func(_ context.Context, _ *s3.GetObjectInput, _ ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
						claimBody := aws.ClaimBody{IdempotencyKey: uuid.New(), InstanceID: instanceID}
						claimBodyBytes, err := json.Marshal(claimBody)
						require.NoError(t, err)

						return &s3.GetObjectOutput{Body: io.NopCloser(bytes.NewReader(claimBodyBytes))}, nil
					})
			},
			want: aws.StackInitializationClaimResultAlreadyClaimed,
		},
		{
			name: "PutObject 412 PreconditionFailed, NoSuchKey error from GetObject",
			mocksFunc: func(s3Client *mocks.S3Client) {
				s3Client.EXPECT().
					PutObject(mock.Anything, mock.Anything).
					Return(nil, &smithy.GenericAPIError{Code: "PreconditionFailed"})

				s3Client.EXPECT().GetObject(mock.Anything, mock.Anything).
					Return(nil, &smithy.GenericAPIError{Message: "no such key", Code: "NoSuchKey"}).
					Once()

				s3Client.EXPECT().GetObject(mock.Anything, mock.Anything).
					Return(nil, errors.New("boom"))
			},
			wantErr: "get object: boom",
		},
		{
			name: "PutObject 409 ConditionalRequestConflict, S3 error from GetObject, retry successful",
			mocksFunc: func(s3Client *mocks.S3Client) {
				var idempotencyKey uuid.UUID

				s3Client.EXPECT().
					PutObject(mock.Anything, mock.Anything).
					Run(func(_ context.Context, input *s3.PutObjectInput, _ ...func(*s3.Options)) {
						var inClaim aws.ClaimBody
						require.NoError(t, json.NewDecoder(input.Body).Decode(&inClaim))

						idempotencyKey = inClaim.IdempotencyKey
					}).
					Return(nil, &smithy.GenericAPIError{Code: "ConditionalRequestConflict"}).
					Once()

				s3Client.EXPECT().GetObject(mock.Anything, mock.Anything).
					Return(nil, &smithy.GenericAPIError{Message: "no such key", Code: "NoSuchKey"}).
					Once()

				// Retry after delay:
				s3Client.EXPECT().PutObject(mock.Anything, mock.Anything).
					Run(func(_ context.Context, input *s3.PutObjectInput, _ ...func(*s3.Options)) {
						var inClaim aws.ClaimBody
						require.NoError(t, json.NewDecoder(input.Body).Decode(&inClaim))

						assert.Equal(t, idempotencyKey, inClaim.IdempotencyKey)
						assert.Equal(t, "*", *input.IfNoneMatch)
					}).
					Return(&s3.PutObjectOutput{}, nil)
			},
			want: aws.StackInitializationClaimResultAcquired,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			s3Client := mocks.NewS3Client(t)
			if tc.mocksFunc != nil {
				tc.mocksFunc(s3Client)
			}

			claimer := aws.NewStackInitializationClaimer(s3Client, "my-bucket", time.Nanosecond, logger)

			got, err := claimer.Claim(t.Context(), instanceID)
			if tc.wantErr == "" {
				require.NoError(t, err)
				assert.Equal(t, tc.want, got)
			} else {
				require.EqualError(t, err, tc.wantErr)
			}
		})
	}
}
