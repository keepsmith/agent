//go:build aws && openbao

package aws

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"strings"
	"time"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/stackforger/agent/internal/cloudproviders/aws"
	openbaotypes "github.com/stackforger/agent/internal/stackproviders/openbao/types"
)

const metadataKey = "openbao/snapshots/metadata.json"

// SnapshotClient provides OpenBao snapshot functionality for AWS.
type SnapshotClient struct {
	s3Client            aws.S3Client
	snapshotsBucketName string
	stateBucketName     string
	logger              *slog.Logger
}

// NewSnapshotClient returns a new *SnapshotClient.
func NewSnapshotClient(
	s3Client aws.S3Client,
	snapshotsBucketName string,
	stateBucketName string,
	logger *slog.Logger,
) *SnapshotClient {
	return &SnapshotClient{
		s3Client:            s3Client,
		snapshotsBucketName: snapshotsBucketName,
		stateBucketName:     stateBucketName,
		logger:              logger,
	}
}

// PutSnapshot puts a new snapshot into S3.
func (s *SnapshotClient) PutSnapshot(ctx context.Context, snapshot io.Reader) (openbaotypes.PutSnapshotResult, error) {
	key := fmt.Sprintf("snapshots/%s.snapshot", time.Now().Format("2006-01-02_15:04:05.000"))

	snapshotBytes, err := io.ReadAll(snapshot)
	if err != nil {
		return openbaotypes.PutSnapshotResult{}, fmt.Errorf("read snapshot: %w", err)
	}
	snapshotSHA := sha256.Sum256(snapshotBytes)

	_, err = s.s3Client.PutObject(
		ctx,
		&s3.PutObjectInput{
			Bucket:            awssdk.String(s.snapshotsBucketName),
			Key:               awssdk.String(key),
			Body:              bytes.NewReader(snapshotBytes),
			ContentLength:     awssdk.Int64(int64(len(snapshotBytes))),
			ChecksumAlgorithm: s3types.ChecksumAlgorithmSha256,
			ChecksumSHA256:    awssdk.String(base64.StdEncoding.EncodeToString(snapshotSHA[:])),
		},
	)
	if err != nil {
		return openbaotypes.PutSnapshotResult{}, fmt.Errorf("put object: %w", err)
	}

	return openbaotypes.PutSnapshotResult{
		URI:   fmt.Sprintf("s3://%s/%s", s.snapshotsBucketName, key),
		Bytes: int64(len(snapshotBytes)),
	}, nil
}

// GetSnapshot retrieves a snapshot from S3.
func (s *SnapshotClient) GetSnapshot(ctx context.Context, key string) ([]byte, error) {
	parsedURI, err := url.Parse(key)
	if err != nil {
		return nil, fmt.Errorf("parse URI: %w", err)
	}

	getObjectOutput, err := s.s3Client.GetObject(ctx, &s3.GetObjectInput{
		Bucket:       awssdk.String(parsedURI.Hostname()),
		Key:          awssdk.String(strings.TrimPrefix(parsedURI.Path, "/")),
		ChecksumMode: s3types.ChecksumModeEnabled,
	})
	if err != nil {
		return nil, fmt.Errorf("get object: %w", err)
	}

	snapshotBytes, err := io.ReadAll(getObjectOutput.Body)
	if err != nil {
		return nil, fmt.Errorf("read snapshot: %w", err)
	}

	snapshotSHA := sha256.Sum256(snapshotBytes)
	checksum := base64.StdEncoding.EncodeToString(snapshotSHA[:])

	if getObjectOutput.ChecksumSHA256 == nil || *getObjectOutput.ChecksumSHA256 != checksum {
		return nil, fmt.Errorf("bad checksum")
	}

	return snapshotBytes, nil
}

// GetMetadata fetches snapshot metadata from S3.
//
// If the metadata does not exist (for example: first run) then
// [openbaotypes.ErrSnapshotNotFound] will be returned.
func (s *SnapshotClient) GetMetadata(ctx context.Context) (openbaotypes.SnapshotMetadata, error) {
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

// PutMetadata puts snapshot metadata in S3.
func (s *SnapshotClient) PutMetadata(ctx context.Context, md openbaotypes.SnapshotMetadata) error {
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
