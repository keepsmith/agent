//go:build openbao

package openbao

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	openbaov1 "github.com/stackforger/agent/internal/generated/grpc/openbao/v1"
	"github.com/stackforger/agent/internal/types"
)

// ActionHandler is an OpenBao action handler.
type ActionHandler struct {
	authenticator       Authenticator
	s3Client            S3Client
	httpClient          types.HTTPClient
	stateBucketName     string
	snapshotsBucketName string
	logger              *slog.Logger
}

// NewActionHandler returns a new OpenBao action handler.
func NewActionHandler(
	authenticator Authenticator,
	s3Client S3Client,
	httpClient types.HTTPClient,
	stateBucketName string,
	snapshotsbucketName string,
	logger *slog.Logger,
) (*ActionHandler, error) {
	return &ActionHandler{
		authenticator:       authenticator,
		s3Client:            s3Client,
		httpClient:          httpClient,
		stateBucketName:     stateBucketName,
		snapshotsBucketName: snapshotsbucketName,
		logger:              logger,
	}, nil
}

const actionTypeSnapshotsCreateScheduled = "snapshots-create-scheduled"

type snapshotMetadata struct {
	LastSnapshotCreatedAt time.Time `json:"last_snapshot_created_at"`
}

var errSnapshotNotFound = errors.New("snapshot not found")

// Handle handles an incoming action.
func (h *ActionHandler) Handle(ctx context.Context, nodeCfg types.NodeConfig, act types.Action) (map[string]any, error) {
	h.logger.Info("OpenBao action handler: handle action", "action", act.ID(), "type", act.Type())

	switch act.Type() {
	case actionTypeSnapshotsCreateScheduled:
		return h.handleSnapshotsCreatedScheduled(ctx, nodeCfg)
	default:
		return nil, fmt.Errorf("unknown action type: %s", act.Type())
	}
}

func (h *ActionHandler) handleSnapshotsCreatedScheduled(ctx context.Context, nodeCfg types.NodeConfig) (map[string]any, error) {
	// TODO: AWS-specific
	// TODO: parameter types
	snapshotClient := newAWSSnapshotClient(h.s3Client, h.snapshotsBucketName, h.stateBucketName, h.logger)
	var mdExists bool
	md, err := snapshotClient.GetMetadata(ctx)
	if err != nil {
		if !errors.Is(err, errSnapshotNotFound) {
			return nil, fmt.Errorf("get metadata: %w", err)
		}
	} else {
		mdExists = true
	}

	stackCfg, ok := nodeCfg.StackConfig.(*openbaov1.Config)
	if !ok || stackCfg == nil {
		return nil, fmt.Errorf("unexpected stack config type, want *openbaov1.Config got %T", nodeCfg.StackConfig)
	}

	periodicInterval := time.Second * time.Duration(stackCfg.GetSnapshotConfig().GetPeriodicIntervalSeconds())
	if periodicInterval == 0 {
		h.logger.Warn("Periodic snapshot disabled in node config, no-op action")
		return nil, nil
	}

	if mdExists {
		threshold := periodicInterval - time.Minute
		if time.Since(md.LastSnapshotCreatedAt) < threshold {
			return nil, fmt.Errorf("snapshot already created within threshold period")
		}
	}

	token, err := h.authenticator(ctx, "cluster-operator", "stackforger-internal")
	if err != nil {
		return nil, fmt.Errorf("authenticate: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, "GET", os.Getenv("BAO_ADDR")+"/v1/sys/storage/raft/snapshot", nil)
	if err != nil {
		return nil, fmt.Errorf("new request: %w", err)
	}
	req.Header.Add("X-Vault-Token", token)

	resp, err := h.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("do request: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status code, want %d got %d", http.StatusOK, resp.StatusCode)
	}

	labels, err := snapshotClient.PutSnapshot(ctx, resp.Body)
	if err != nil {
		return nil, fmt.Errorf("put snapshot: %w", err)
	}

	if err = snapshotClient.PutMetadata(ctx, snapshotMetadata{LastSnapshotCreatedAt: time.Now()}); err != nil {
		return nil, fmt.Errorf("put metadata: %w", err)
	}

	return labels, nil
}
