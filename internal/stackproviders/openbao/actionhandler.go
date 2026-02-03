//go:build openbao

package openbao

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	openbaov1 "github.com/stackforger/agent/internal/generated/grpc/openbao/v1"
	openbaotypes "github.com/stackforger/agent/internal/stackproviders/openbao/types"
	"github.com/stackforger/agent/internal/types"
)

// ActionHandler is an OpenBao action handler.
type ActionHandler struct {
	stackID        uuid.UUID
	authenticator  openbaotypes.Authenticator
	snapshotClient openbaotypes.SnapshotClient
	apiClient      *APIClient
	httpClient     openbaotypes.OpenBaoHTTPClient
	cfg            openbaotypes.Config
	logger         *slog.Logger
}

// NewActionHandler returns a new OpenBao action handler.
func NewActionHandler(
	stackID uuid.UUID,
	authenticator openbaotypes.Authenticator,
	snapshotClient openbaotypes.SnapshotClient,
	apiClient *APIClient,
	httpClient openbaotypes.OpenBaoHTTPClient,
	cfg openbaotypes.Config,
	logger *slog.Logger,
) (*ActionHandler, error) {
	return &ActionHandler{
		stackID:        stackID,
		authenticator:  authenticator,
		snapshotClient: snapshotClient,
		apiClient:      apiClient,
		httpClient:     httpClient,
		cfg:            cfg,
		logger:         logger,
	}, nil
}

const snapshotPath = "/v1/sys/storage/raft/snapshot"

// Handle handles an incoming action.
func (h *ActionHandler) Handle(ctx context.Context, nodeCfg types.NodeConfig, act types.Action) (map[string]any, error) {
	h.logger.Info("OpenBao action handler: handle action", "action", act.ID(), "type", act.Type())

	switch act.Type() {
	case openbaotypes.ActionTypeSnapshotsCreatedScheduled:
		return h.handleSnapshotsCreateScheduled(ctx, nodeCfg)
	case openbaotypes.ActionTypeSnapshotsRestore:
		return h.handleSnapshotsRestore(ctx, act)
	default:
		return nil, fmt.Errorf("unknown action type: %s", act.Type())
	}
}

func (h *ActionHandler) handleSnapshotsCreateScheduled(ctx context.Context, nodeCfg types.NodeConfig) (map[string]any, error) {
	var mdExists bool
	md, err := h.snapshotClient.GetMetadata(ctx)
	if err != nil {
		if !errors.Is(err, openbaotypes.ErrSnapshotNotFound) {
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

	req, err := http.NewRequestWithContext(ctx, "GET", h.cfg.ServerAddr+snapshotPath, nil)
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

	result, err := h.snapshotClient.PutSnapshot(ctx, resp.Body)
	if err != nil {
		return nil, fmt.Errorf("put snapshot: %w", err)
	}

	if err = h.snapshotClient.PutMetadata(ctx, openbaotypes.SnapshotMetadata{LastSnapshotCreatedAt: time.Now()}); err != nil {
		return nil, fmt.Errorf("put metadata: %w", err)
	}

	if err = h.apiClient.RegisterSnapshot(
		ctx,
		h.stackID,
		result.URI,
		result.Bytes,
	); err != nil {
		return nil, fmt.Errorf("register snapshot: %w", err)
	}

	return map[string]any{
		"uri":            result.URI,
		"snapshot_bytes": result.Bytes,
	}, nil
}

func (h *ActionHandler) handleSnapshotsRestore(ctx context.Context, act types.Action) (map[string]any, error) {
	var actBody openbaotypes.ActionSnapshotRestore
	if err := json.Unmarshal([]byte(act.Body()), &actBody); err != nil {
		return nil, fmt.Errorf("unmarshal action: %w", err)
	}
	if actBody.URI == "" {
		return nil, fmt.Errorf("missing URI")
	}

	snapshot, err := h.snapshotClient.GetSnapshot(ctx, actBody.URI)
	if err != nil {
		return nil, fmt.Errorf("get snapshot: %w", err)
	}

	token, err := h.authenticator(ctx, "cluster-operator", "stackforger-internal")
	if err != nil {
		return nil, fmt.Errorf("authenticate: %w", err)
	}

	req, err := http.NewRequestWithContext(
		ctx,
		"POST",
		h.cfg.ServerAddr+snapshotPath,
		bytes.NewReader(snapshot),
	)
	if err != nil {
		return nil, fmt.Errorf("new request: %w", err)
	}
	req.Header.Add("X-Vault-Token", token)

	resp, err := h.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("do request: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck

	if resp.StatusCode != http.StatusNoContent {
		return nil, fmt.Errorf("unexpected status code, want %d got %d", http.StatusNoContent, resp.StatusCode)
	}

	h.logger.Info("Restored snapshot successfully", "key", actBody.URI)

	return map[string]any{"uri": actBody.URI}, nil
}
