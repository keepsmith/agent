package aws_test

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/stackforger/agent/internal/generated/mocks"
	"github.com/stackforger/agent/internal/stackproviders/openbao/aws"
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
						assert.Equal(t, s3types.ChecksumAlgorithmSha256, input.ChecksumAlgorithm)
						assert.Equal(t, "FqDusHkbbJJFH9KE3Z9Zngp9vn9uvqbi0tBsf3SuwRI=", *input.ChecksumSHA256)
					}).
					Return(&s3.PutObjectOutput{}, nil)
			},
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
				"state-bucket",
				logger,
			)

			labels, err := snapshotClient.PutSnapshot(t.Context(), bytes.NewReader(tc.snapshot))
			if tc.wantErr == "" {
				require.NoError(t, err)
				assert.Equal(t, 8, labels["snapshot_bytes"].(int))
				assert.NotEmpty(t, labels["key"].(string))
			} else {
				require.EqualError(t, err, tc.wantErr)
			}
		})
	}
}
