// SPDX-License-Identifier: MPL-2.0

//go:build aws && openbao

package aws_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/keepsmith/agent/internal/generated/mocks"
	"github.com/keepsmith/agent/internal/stackproviders/openbao/aws"
)

func TestPutSnapshot(t *testing.T) {
	testCases := []struct {
		name      string
		snapshot  []byte
		mocksFunc func(*mocks.S3Client)
		wantErr   string
	}{
		{
			name:     "success",
			snapshot: []byte("snapshot"),
			mocksFunc: func(s3Client *mocks.S3Client) {
				s3Client.
					EXPECT().
					PutObject(mock.Anything, mock.Anything).
					Run(func(_ context.Context, input *s3.PutObjectInput, _ ...func(*s3.Options)) {
						assert.Equal(t, "snapshots-bucket", *input.Bucket)
						assert.True(t, strings.HasPrefix(*input.Key, "snapshots/"))
						assert.True(t, strings.HasSuffix(*input.Key, ".snapshot"))
						assert.Equal(t, int64(8), *input.ContentLength)
						assert.Equal(t, "*", awssdk.ToString(input.IfNoneMatch))
						assert.Equal(t, s3types.ChecksumAlgorithmSha256, input.ChecksumAlgorithm)
						assert.Equal(t, "FqDusHkbbJJFH9KE3Z9Zngp9vn9uvqbi0tBsf3SuwRI=", *input.ChecksumSHA256)
					}).
					Return(&s3.PutObjectOutput{}, nil)
			},
		},
		{
			name:     "existing object",
			snapshot: []byte("snapshot"),
			mocksFunc: func(s3Client *mocks.S3Client) {
				s3Client.EXPECT().PutObject(mock.Anything, mock.Anything).
					Return(nil, &smithy.GenericAPIError{Code: "PreconditionFailed", Message: "snapshot already exists"})
			},
			wantErr: "put object: api error PreconditionFailed: snapshot already exists",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			s3Client := mocks.NewS3Client(t)
			tc.mocksFunc(s3Client)

			logger := slog.New(slog.DiscardHandler)

			snapshotClient := aws.NewSnapshotClient(
				s3Client,
				"snapshots-bucket",
				logger,
			)

			result, err := snapshotClient.PutSnapshot(t.Context(), bytes.NewReader(tc.snapshot))
			if tc.wantErr == "" {
				require.NoError(t, err)
				assert.Equal(t, int64(8), result.Bytes)
				assert.NotEmpty(t, result.URI)
			} else {
				require.EqualError(t, err, tc.wantErr)
			}
		})
	}
}

func TestGetSnapshot(t *testing.T) {
	uri := "s3://snapshots-bucket/snapshots/test.key"

	testCases := []struct {
		name      string
		mocksFunc func(*mocks.S3Client)
		wantErr   string
	}{
		{
			name: "success",
			mocksFunc: func(s3Client *mocks.S3Client) {
				s3Client.
					EXPECT().
					GetObject(mock.Anything, mock.Anything).
					Run(func(_ context.Context, input *s3.GetObjectInput, _ ...func(*s3.Options)) {
						assert.Equal(t, "snapshots-bucket", *input.Bucket)
						assert.Equal(t, "snapshots/test.key", *input.Key)
						assert.Equal(t, s3types.ChecksumModeEnabled, input.ChecksumMode)
					}).
					Return(&s3.GetObjectOutput{
						Body:           io.NopCloser(bytes.NewReader([]byte("snapshot"))),
						ChecksumSHA256: awssdk.String("FqDusHkbbJJFH9KE3Z9Zngp9vn9uvqbi0tBsf3SuwRI="),
					}, nil)
			},
		},
		{
			name: "bad checksum",
			mocksFunc: func(s3Client *mocks.S3Client) {
				s3Client.
					EXPECT().
					GetObject(mock.Anything, mock.Anything).
					Return(&s3.GetObjectOutput{
						Body:           io.NopCloser(bytes.NewReader([]byte("snapshot"))),
						ChecksumSHA256: awssdk.String("nope"),
					}, nil)
			},
			wantErr: "bad checksum",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			s3Client := mocks.NewS3Client(t)
			tc.mocksFunc(s3Client)

			logger := slog.New(slog.DiscardHandler)

			snapshotClient := aws.NewSnapshotClient(
				s3Client,
				"other-snapshots-bucket",
				logger,
			)

			snapshot, err := snapshotClient.GetSnapshot(t.Context(), uri)
			if tc.wantErr == "" {
				require.NoError(t, err)
				assert.Equal(t, []byte("snapshot"), snapshot)
			} else {
				require.EqualError(t, err, tc.wantErr)
			}
		})
	}
}
