//go:build aws && openbao

package openbao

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
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
)

const metadataKey = "openbao/snapshots/metadata.json"

// S3Client is an S3 client.
type S3Client interface {
	GetObject(ctx context.Context, params *s3.GetObjectInput, optFns ...func(*s3.Options)) (*s3.GetObjectOutput, error)
	PutObject(ctx context.Context, params *s3.PutObjectInput, optFns ...func(*s3.Options)) (*s3.PutObjectOutput, error)
}

type awsSnapshotClient struct {
	s3Client            S3Client
	snapshotsBucketName string
	stateBucketName     string
	logger              *slog.Logger
}

func newAWSSnapshotClient(
	s3Client S3Client,
	snapshotsBucketName string,
	stateBucketName string,
	logger *slog.Logger,
) *awsSnapshotClient {
	return &awsSnapshotClient{
		s3Client:            s3Client,
		snapshotsBucketName: snapshotsBucketName,
		stateBucketName:     stateBucketName,
		logger:              logger,
	}
}

func (s *awsSnapshotClient) PutSnapshot(ctx context.Context, snapshot io.Reader) (map[string]any, error) {
	key := fmt.Sprintf("snapshots/%s.snapshot", time.Now().Format("2006-01-02_15:04:05.000"))

	snapshotBytes, err := io.ReadAll(snapshot)
	if err != nil {
		return nil, fmt.Errorf("read snapshot: %w", err)
	}

	// TODO: encryption
	// TODO: checksum
	// TODO: storage class
	_, err = s.s3Client.PutObject(
		ctx,
		&s3.PutObjectInput{
			Bucket:        aws.String(s.snapshotsBucketName),
			Key:           aws.String(key),
			Body:          bytes.NewReader(snapshotBytes),
			ContentLength: aws.Int64(int64(len(snapshotBytes))),
		},
	)
	if err != nil {
		return nil, fmt.Errorf("put object: %w", err)
	}

	return map[string]any{"key": key, "snapshot_bytes": len(snapshotBytes)}, nil
}

func (s *awsSnapshotClient) GetMetadata(ctx context.Context) (snapshotMetadata, error) {
	getObjectOutput, err := s.s3Client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.stateBucketName),
		Key:    aws.String(metadataKey),
	})
	if err != nil {
		var nskErr *s3types.NoSuchKey
		if errors.As(err, &nskErr) {
			return snapshotMetadata{}, errSnapshotNotFound
		}
		return snapshotMetadata{}, fmt.Errorf("get object: %w", err)
	}
	defer getObjectOutput.Body.Close() //nolint:errcheck

	bodyBytes, err := io.ReadAll(getObjectOutput.Body)
	if err != nil {
		return snapshotMetadata{}, fmt.Errorf("read object body: %w", err)
	}

	var md snapshotMetadata
	if err := json.Unmarshal(bodyBytes, &md); err != nil {
		return snapshotMetadata{}, fmt.Errorf("unmarshal body: %w", err)
	}

	return md, nil
}

func (s *awsSnapshotClient) PutMetadata(ctx context.Context, md snapshotMetadata) error {
	mdBytes, err := json.Marshal(md)
	if err != nil {
		return fmt.Errorf("marshal bytes: %w", err)
	}

	_, err = s.s3Client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        aws.String(s.stateBucketName),
		Key:           aws.String(metadataKey),
		Body:          bytes.NewReader(mdBytes),
		ContentLength: aws.Int64(int64(len(mdBytes))),
	})
	if err != nil {
		return fmt.Errorf("put object: %w", err)
	}

	return nil
}
