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

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/stackforger/agent/internal/cloudproviders/aws"
	openbaotypes "github.com/stackforger/agent/internal/stackproviders/openbao/types"
)

const metadataKey = "openbao/snapshots/metadata.json"

type snapshotClient struct {
	s3Client            aws.S3Client
	snapshotsBucketName string
	stateBucketName     string
	logger              *slog.Logger
}

func newSnapshotClient(
	s3Client aws.S3Client,
	snapshotsBucketName string,
	stateBucketName string,
	logger *slog.Logger,
) *snapshotClient {
	return &snapshotClient{
		s3Client:            s3Client,
		snapshotsBucketName: snapshotsBucketName,
		stateBucketName:     stateBucketName,
		logger:              logger,
	}
}

func (s *snapshotClient) PutSnapshot(ctx context.Context, snapshot io.Reader) (map[string]any, error) {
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
			Bucket:        awssdk.String(s.snapshotsBucketName),
			Key:           awssdk.String(key),
			Body:          bytes.NewReader(snapshotBytes),
			ContentLength: awssdk.Int64(int64(len(snapshotBytes))),
		},
	)
	if err != nil {
		return nil, fmt.Errorf("put object: %w", err)
	}

	return map[string]any{"key": key, "snapshot_bytes": len(snapshotBytes)}, nil
}

func (s *snapshotClient) GetMetadata(ctx context.Context) (openbaotypes.SnapshotMetadata, error) {
	getObjectOutput, err := s.s3Client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: awssdk.String(s.stateBucketName),
		Key:    awssdk.String(metadataKey),
	})
	if err != nil {
		var nskErr *s3types.NoSuchKey
		if errors.As(err, &nskErr) {
			return openbaotypes.SnapshotMetadata{}, openbaotypes.ErrSnapshotNotFound
		}
		return openbaotypes.SnapshotMetadata{}, fmt.Errorf("get object: %w", err)
	}
	defer getObjectOutput.Body.Close() //nolint:errcheck

	bodyBytes, err := io.ReadAll(getObjectOutput.Body)
	if err != nil {
		return openbaotypes.SnapshotMetadata{}, fmt.Errorf("read object body: %w", err)
	}

	var md openbaotypes.SnapshotMetadata
	if err := json.Unmarshal(bodyBytes, &md); err != nil {
		return openbaotypes.SnapshotMetadata{}, fmt.Errorf("unmarshal body: %w", err)
	}

	return md, nil
}

func (s *snapshotClient) PutMetadata(ctx context.Context, md openbaotypes.SnapshotMetadata) error {
	mdBytes, err := json.Marshal(md)
	if err != nil {
		return fmt.Errorf("marshal bytes: %w", err)
	}

	_, err = s.s3Client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        awssdk.String(s.stateBucketName),
		Key:           awssdk.String(metadataKey),
		Body:          bytes.NewReader(mdBytes),
		ContentLength: awssdk.Int64(int64(len(mdBytes))),
	})
	if err != nil {
		return fmt.Errorf("put object: %w", err)
	}

	return nil
}
