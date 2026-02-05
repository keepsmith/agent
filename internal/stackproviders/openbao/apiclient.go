//go:build openbao

package openbao

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/google/uuid"

	openbaov1 "github.com/stackforger/agent/internal/generated/grpc/openbao/v1"
	openbaotypes "github.com/stackforger/agent/internal/stackproviders/openbao/types"
)

// APIClient is a wrapper around the gRPC client for the Stackforger OpenBao API.
type APIClient struct {
	grpcClient openbaotypes.GRPCClient
	logger     *slog.Logger
}

// NewAPIClient returns a new API client.
func NewAPIClient(grpcClient openbaotypes.GRPCClient, logger *slog.Logger) *APIClient {
	return &APIClient{grpcClient: grpcClient, logger: logger}
}

// RegisterSnapshot calls the API to register a newly-created snapshot.
func (c *APIClient) RegisterSnapshot(ctx context.Context, stackID uuid.UUID, uri string, bytes int64) error {
	if _, err := c.grpcClient.RegisterSnapshot(ctx, &openbaov1.RegisterSnapshotRequest{
		StackId: stackID.String(),
		Uri:     uri,
		Bytes:   bytes,
	}); err != nil {
		return fmt.Errorf("make request: %w", err)
	}

	return nil
}

// NotifyRestoreCompleted calls the API to register a completed restore.
func (c *APIClient) NotifyRestoreCompleted(ctx context.Context, restoreID uuid.UUID, restoreErr error) error {
	var restoreErrVal string
	if restoreErr != nil {
		restoreErrVal = restoreErr.Error()
	}

	if _, err := c.grpcClient.NotifyRestoreCompleted(ctx, &openbaov1.NotifyRestoreCompletedRequest{
		SnapshotRestoreId: restoreID.String(),
		Error:             restoreErrVal,
	}); err != nil {
		return fmt.Errorf("make request: %w", err)
	}

	return nil
}
