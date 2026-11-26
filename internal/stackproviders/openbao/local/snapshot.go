// SPDX-License-Identifier: MPL-2.0

//go:build local && openbao

package local

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	openbaotypes "github.com/keepsmith/agent/internal/stackproviders/openbao/types"
)

// SnapshotClient is a snapshot client that stores snapshots in a local temporary directory.
type SnapshotClient struct {
	snapshotsPath string
	logger        *slog.Logger
}

// NewSnapshotClient creates a new SnapshotClient.
func NewSnapshotClient(snapshotsPath string, logger *slog.Logger) *SnapshotClient {
	return &SnapshotClient{snapshotsPath: snapshotsPath, logger: logger}
}

// PutSnapshot implements [openbaotypes.SnapshotClient].
func (s *SnapshotClient) PutSnapshot(_ context.Context, snapshot io.Reader) (openbaotypes.PutSnapshotResult, error) {
	if err := os.MkdirAll(s.snapshotsPath, 0750); err != nil {
		return openbaotypes.PutSnapshotResult{}, fmt.Errorf("mkdir: %w", err)
	}

	fname := filepath.Join(
		s.snapshotsPath,
		fmt.Sprintf("%s.snapshot", time.Now().Format("2006-01-02_15:04:05.000")),
	)

	file, err := os.Create(fname) //nolint:gosec // Allow dynamic file creation
	if err != nil {
		return openbaotypes.PutSnapshotResult{}, fmt.Errorf("create file: %w", err)
	}
	defer file.Close() //nolint:errcheck

	n, err := io.Copy(file, snapshot)
	if err != nil {
		return openbaotypes.PutSnapshotResult{}, fmt.Errorf("write file: %w", err)
	}

	if err = file.Close(); err != nil {
		return openbaotypes.PutSnapshotResult{}, fmt.Errorf("close file: %w", err)
	}

	return openbaotypes.PutSnapshotResult{
		URI:   "file://" + fname,
		Bytes: n,
	}, nil
}

// GetSnapshot implements [openbaotypes.SnapshotClient].
func (s *SnapshotClient) GetSnapshot(_ context.Context, uri string) ([]byte, error) {
	return os.ReadFile(strings.TrimPrefix(uri, "file://"))
}

// GetMetadata implements [openbaotypes.SnapshotClient].
func (s *SnapshotClient) GetMetadata(context.Context) (openbaotypes.SnapshotMetadata, error) {
	metadataBytes, err := os.ReadFile(metadataPath(s.snapshotsPath))
	if err != nil {
		if os.IsNotExist(err) {
			return openbaotypes.SnapshotMetadata{}, openbaotypes.ErrSnapshotNotFound
		}
		return openbaotypes.SnapshotMetadata{}, fmt.Errorf("read metadata: %w", err)
	}

	var res openbaotypes.SnapshotMetadata
	if err = json.Unmarshal(metadataBytes, &res); err != nil {
		return openbaotypes.SnapshotMetadata{}, fmt.Errorf("unmarshal metadata: %w", err)
	}

	return res, nil
}

// PutMetadata implements [openbaotypes.SnapshotClient].
func (s *SnapshotClient) PutMetadata(_ context.Context, md openbaotypes.SnapshotMetadata) error {
	metadataBytes, err := json.Marshal(md)
	if err != nil {
		return fmt.Errorf("marshal metadata: %w", err)
	}

	if err = os.WriteFile(metadataPath(s.snapshotsPath), metadataBytes, 0600); err != nil {
		return fmt.Errorf("write metadata: %w", err)
	}

	return nil
}

func metadataPath(basePath string) string {
	return filepath.Join(basePath, "metadata.json")
}
