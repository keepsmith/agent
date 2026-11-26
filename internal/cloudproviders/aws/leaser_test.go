// SPDX-License-Identifier: MPL-2.0

//go:build aws

package aws_test

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/keepsmith/agent/internal/cloudproviders/aws"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/keepsmith/agent/internal/generated/mocks"
	"github.com/keepsmith/agent/internal/types"
)

func TestLeaseLock(t *testing.T) {
	testCases := []struct {
		name     string
		mockFunc func(t *testing.T, s3Client *mocks.S3Client)
		want     types.Lease
		wantErr  string
	}{
		{
			name: "lock does not exist, lease succeeds",
			mockFunc: func(_ *testing.T, s3Client *mocks.S3Client) {
				s3Client.EXPECT().GetObject(
					mock.Anything,
					&s3.GetObjectInput{
						Bucket: awssdk.String("bucket"),
						Key:    awssdk.String("leases/key.json"),
					},
				).Return(nil, &smithy.GenericAPIError{Code: "NoSuchKey"})

				s3Client.EXPECT().PutObject(
					mock.Anything,
					mock.MatchedBy(func(input *s3.PutObjectInput) bool {
						return *input.Bucket == "bucket" &&
							*input.Key == "leases/key.json" &&
							*input.IfNoneMatch == "*"
					})).
					Return(&s3.PutObjectOutput{ETag: awssdk.String("etag")}, nil)
			},
			want: types.Lease{Key: "key", ID: "etag"},
		},
		{
			name: "lock does not exist, lease attempt fails with PreconditionFailed",
			mockFunc: func(_ *testing.T, s3Client *mocks.S3Client) {
				s3Client.EXPECT().GetObject(
					mock.Anything,
					&s3.GetObjectInput{
						Bucket: awssdk.String("bucket"),
						Key:    awssdk.String("leases/key.json"),
					},
				).Return(nil, &smithy.GenericAPIError{Code: "NoSuchKey"})

				s3Client.EXPECT().PutObject(
					mock.Anything,
					mock.MatchedBy(func(input *s3.PutObjectInput) bool {
						return *input.Bucket == "bucket" &&
							*input.Key == "leases/key.json" &&
							*input.IfNoneMatch == "*"
					})).
					Return(nil, &smithy.GenericAPIError{Code: "PreconditionFailed"})
			},
			wantErr: types.ErrLeaseRetriable.Error(),
		},
		{
			name: "lock does not exist, lease attempt fails with ConditionalRequestConflict",
			mockFunc: func(_ *testing.T, s3Client *mocks.S3Client) {
				s3Client.EXPECT().GetObject(
					mock.Anything,
					&s3.GetObjectInput{
						Bucket: awssdk.String("bucket"),
						Key:    awssdk.String("leases/key.json"),
					},
				).Return(nil, &smithy.GenericAPIError{Code: "NoSuchKey"})

				s3Client.EXPECT().PutObject(
					mock.Anything,
					mock.MatchedBy(func(input *s3.PutObjectInput) bool {
						return *input.Bucket == "bucket" &&
							*input.Key == "leases/key.json" &&
							*input.IfNoneMatch == "*"
					})).
					Return(nil, &smithy.GenericAPIError{Code: "ConditionalRequestConflict"})
			},
			wantErr: types.ErrLeaseRetriable.Error(),
		},
		{
			name: "lock does not exist, lease attempt fails with unexpected error",
			mockFunc: func(_ *testing.T, s3Client *mocks.S3Client) {
				s3Client.EXPECT().GetObject(
					mock.Anything,
					&s3.GetObjectInput{
						Bucket: awssdk.String("bucket"),
						Key:    awssdk.String("leases/key.json"),
					},
				).Return(nil, &smithy.GenericAPIError{Code: "NoSuchKey"})

				s3Client.EXPECT().PutObject(
					mock.Anything,
					mock.MatchedBy(func(input *s3.PutObjectInput) bool {
						return *input.Bucket == "bucket" &&
							*input.Key == "leases/key.json" &&
							*input.IfNoneMatch == "*"
					})).
					Return(nil, errors.New("boom"))
			},
			wantErr: "put object: boom",
		},
		{
			name: "lock exists, etag is empty",
			mockFunc: func(_ *testing.T, s3Client *mocks.S3Client) {
				s3Client.EXPECT().GetObject(
					mock.Anything,
					&s3.GetObjectInput{
						Bucket: awssdk.String("bucket"),
						Key:    awssdk.String("leases/key.json"),
					},
				).Return(&s3.GetObjectOutput{
					ETag: awssdk.String(""),
					Body: io.NopCloser(bytes.NewBuffer([]byte(`{"owner": "me", "expires_at": "2046-01-25T05:36:43.348+01:00"}`))),
				}, nil)
			},
			wantErr: "check lease: etag missing",
		},
		{
			name: "lock exists, expiry is in the future",
			mockFunc: func(_ *testing.T, s3Client *mocks.S3Client) {
				s3Client.EXPECT().GetObject(
					mock.Anything,
					&s3.GetObjectInput{
						Bucket: awssdk.String("bucket"),
						Key:    awssdk.String("leases/key.json"),
					},
				).Return(&s3.GetObjectOutput{
					ETag: awssdk.String("old_etag"),
					Body: io.NopCloser(bytes.NewBuffer([]byte(`{"owner": "me", "expires_at": "2046-01-25T05:36:43.348+01:00"}`))),
				}, nil)
			},
			wantErr: types.ErrLeaseUnavailable.Error(),
		},
		{
			name: "lock exists, but has expired, lease succeeds",
			mockFunc: func(_ *testing.T, s3Client *mocks.S3Client) {
				s3Client.EXPECT().GetObject(
					mock.Anything,
					&s3.GetObjectInput{
						Bucket: awssdk.String("bucket"),
						Key:    awssdk.String("leases/key.json"),
					},
				).Return(&s3.GetObjectOutput{
					ETag: awssdk.String("old_etag"),
					Body: io.NopCloser(bytes.NewBuffer([]byte(`{"owner": "me", "expires_at": "2026-01-25T05:36:43.348+01:00"}`))),
				}, nil)

				s3Client.EXPECT().PutObject(
					mock.Anything,
					mock.MatchedBy(func(input *s3.PutObjectInput) bool {
						return *input.Bucket == "bucket" &&
							*input.Key == "leases/key.json" &&
							*input.IfMatch == "old_etag"
					})).
					Return(&s3.PutObjectOutput{ETag: awssdk.String("etag")}, nil)
			},
			want: types.Lease{Key: "key", ID: "etag"},
		},
		{
			name: "checking the lock returns an unexpected error",
			mockFunc: func(_ *testing.T, s3Client *mocks.S3Client) {
				s3Client.EXPECT().GetObject(
					mock.Anything,
					&s3.GetObjectInput{
						Bucket: awssdk.String("bucket"),
						Key:    awssdk.String("leases/key.json"),
					},
				).Return(nil, errors.New("boom"))
			},
			wantErr: "check lease: get object: boom",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			logger := slog.New(slog.DiscardHandler)

			s3Client := mocks.NewS3Client(t)
			tc.mockFunc(t, s3Client)

			leaser := aws.NewLeaser("bucket", s3Client, logger)

			lease, err := leaser.Lease(t.Context(), "key", "owner")
			if tc.wantErr == "" {
				require.NoError(t, err)
				assert.Equal(t, tc.want, lease)
			} else {
				require.EqualError(t, err, tc.wantErr)
			}
		})
	}
}

func TestForceReleaseIfOwner(t *testing.T) {
	testCases := []struct {
		name       string
		staleOwner string
		mockFunc   func(t *testing.T, s3Client *mocks.S3Client)
		wantErr    string
	}{
		{
			name:       "lock does not exist",
			staleOwner: "i-stale",
			mockFunc: func(_ *testing.T, s3Client *mocks.S3Client) {
				s3Client.EXPECT().GetObject(
					mock.Anything,
					&s3.GetObjectInput{
						Bucket: awssdk.String("bucket"),
						Key:    awssdk.String("leases/key.json"),
					},
				).Return(nil, &smithy.GenericAPIError{Code: "NoSuchKey"})
			},
		},
		{
			name:       "lock held by different owner",
			staleOwner: "i-stale",
			mockFunc: func(_ *testing.T, s3Client *mocks.S3Client) {
				s3Client.EXPECT().GetObject(
					mock.Anything,
					&s3.GetObjectInput{
						Bucket: awssdk.String("bucket"),
						Key:    awssdk.String("leases/key.json"),
					},
				).Return(&s3.GetObjectOutput{
					ETag: awssdk.String("etag"),
					Body: io.NopCloser(bytes.NewBuffer([]byte(`{"owner": "i-other", "expires_at": "2046-01-25T05:36:43.348+01:00"}`))),
				}, nil)
			},
		},
		{
			name:       "lock held by stale owner, delete succeeds",
			staleOwner: "i-stale",
			mockFunc: func(_ *testing.T, s3Client *mocks.S3Client) {
				s3Client.EXPECT().GetObject(
					mock.Anything,
					&s3.GetObjectInput{
						Bucket: awssdk.String("bucket"),
						Key:    awssdk.String("leases/key.json"),
					},
				).Return(&s3.GetObjectOutput{
					ETag: awssdk.String("stale-etag"),
					Body: io.NopCloser(bytes.NewBuffer([]byte(`{"owner": "i-stale", "expires_at": "2046-01-25T05:36:43.348+01:00"}`))),
				}, nil)

				s3Client.EXPECT().DeleteObject(
					mock.Anything,
					&s3.DeleteObjectInput{
						Bucket:  awssdk.String("bucket"),
						Key:     awssdk.String("leases/key.json"),
						IfMatch: awssdk.String("stale-etag"),
					},
				).Return(&s3.DeleteObjectOutput{}, nil)
			},
		},
		{
			name:       "lock held by stale owner, delete fails with PreconditionFailed",
			staleOwner: "i-stale",
			mockFunc: func(_ *testing.T, s3Client *mocks.S3Client) {
				s3Client.EXPECT().GetObject(mock.Anything, mock.Anything).
					Return(&s3.GetObjectOutput{
						ETag: awssdk.String("stale-etag"),
						Body: io.NopCloser(bytes.NewBuffer([]byte(`{"owner": "i-stale", "expires_at": "2046-01-25T05:36:43.348+01:00"}`))),
					}, nil)

				s3Client.EXPECT().DeleteObject(mock.Anything, mock.Anything).
					Return(nil, &smithy.GenericAPIError{Code: "PreconditionFailed"})
			},
		},
		{
			name:       "lock held by stale owner, delete fails with ConditionalRequestConflict",
			staleOwner: "i-stale",
			mockFunc: func(_ *testing.T, s3Client *mocks.S3Client) {
				s3Client.EXPECT().GetObject(mock.Anything, mock.Anything).
					Return(&s3.GetObjectOutput{
						ETag: awssdk.String("stale-etag"),
						Body: io.NopCloser(bytes.NewBuffer([]byte(`{"owner": "i-stale", "expires_at": "2046-01-25T05:36:43.348+01:00"}`))),
					}, nil)

				s3Client.EXPECT().DeleteObject(mock.Anything, mock.Anything).
					Return(nil, &smithy.GenericAPIError{Code: "ConditionalRequestConflict"})
			},
		},
		{
			name:       "lock held by stale owner, delete fails with NoSuchKey",
			staleOwner: "i-stale",
			mockFunc: func(_ *testing.T, s3Client *mocks.S3Client) {
				s3Client.EXPECT().GetObject(mock.Anything, mock.Anything).
					Return(&s3.GetObjectOutput{
						ETag: awssdk.String("stale-etag"),
						Body: io.NopCloser(bytes.NewBuffer([]byte(`{"owner": "i-stale", "expires_at": "2046-01-25T05:36:43.348+01:00"}`))),
					}, nil)

				s3Client.EXPECT().DeleteObject(mock.Anything, mock.Anything).
					Return(nil, &smithy.GenericAPIError{Code: "NoSuchKey"})
			},
		},
		{
			name:       "lock held by stale owner, delete fails with unexpected error",
			staleOwner: "i-stale",
			mockFunc: func(_ *testing.T, s3Client *mocks.S3Client) {
				s3Client.EXPECT().GetObject(mock.Anything, mock.Anything).
					Return(&s3.GetObjectOutput{
						ETag: awssdk.String("stale-etag"),
						Body: io.NopCloser(bytes.NewBuffer([]byte(`{"owner": "i-stale", "expires_at": "2046-01-25T05:36:43.348+01:00"}`))),
					}, nil)

				s3Client.EXPECT().DeleteObject(mock.Anything, mock.Anything).
					Return(nil, errors.New("boom"))
			},
			wantErr: "delete object: boom",
		},
		{
			name:       "GET returns unexpected error",
			staleOwner: "i-stale",
			mockFunc: func(_ *testing.T, s3Client *mocks.S3Client) {
				s3Client.EXPECT().GetObject(mock.Anything, mock.Anything).
					Return(nil, errors.New("boom"))
			},
			wantErr: "check lease: get object: boom",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			logger := slog.New(slog.DiscardHandler)

			s3Client := mocks.NewS3Client(t)
			tc.mockFunc(t, s3Client)

			leaser := aws.NewLeaser("bucket", s3Client, logger)

			err := leaser.ForceReleaseIfOwner(t.Context(), "key", tc.staleOwner)
			if tc.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.EqualError(t, err, tc.wantErr)
			}
		})
	}
}
