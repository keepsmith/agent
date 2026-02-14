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

const (
	authenticatorRoleClusterOperator  = "cluster-operator"
	authenticatorMountClusterOperator = "stackforger-internal"
)

// ActionHandler is an OpenBao action handler.
type ActionHandler struct {
	stackID        uuid.UUID
	authenticator  openbaotypes.Authenticator
	snapshotClient openbaotypes.SnapshotClient
	apiClient      openbaotypes.APIClient
	httpClient     openbaotypes.OpenBaoHTTPClient
	cfg            openbaotypes.Config
	logger         *slog.Logger
}

// NewActionHandler returns a new OpenBao action handler.
func NewActionHandler(
	stackID uuid.UUID,
	authenticator openbaotypes.Authenticator,
	snapshotClient openbaotypes.SnapshotClient,
	apiClient openbaotypes.APIClient,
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
	case openbaotypes.ActionTypeSnapshotsCreate:
		return h.handleSnapshotsCreate(ctx, act, nodeCfg)
	case openbaotypes.ActionTypeSnapshotsRestore:
		return h.handleSnapshotsRestore(ctx, act)
	default:
		return nil, fmt.Errorf("unknown action type: %s", act.Type())
	}
}

func (h *ActionHandler) handleSnapshotsCreate(ctx context.Context, act types.Action, nodeCfg types.NodeConfig) (map[string]any, error) {
	var actBody openbaotypes.ActionSnapshotCreate
	if err := json.Unmarshal([]byte(act.Body()), &actBody); err != nil {
		return nil, fmt.Errorf("unmarshal action: %w", err)
	}

	if actBody.Scheduled {
		if recentSceheduledSnapshotExists, err := h.recentScheduledSnapshotExists(ctx, nodeCfg); err != nil {
			return nil, fmt.Errorf("check snapshot exists: %w", err)
		} else if recentSceheduledSnapshotExists {
			return nil, fmt.Errorf("snapshot already created within threshold period")
		}
	}

	token, err := h.authenticator(ctx, authenticatorRoleClusterOperator, authenticatorMountClusterOperator)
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

	if actBody.Scheduled {
		if err = h.snapshotClient.PutMetadata(ctx, openbaotypes.SnapshotMetadata{LastScheduledSnapshotCreatedAt: time.Now()}); err != nil {
			return nil, fmt.Errorf("put metadata: %w", err)
		}
	}

	if _, err = h.apiClient.RegisterSnapshot(ctx, &openbaov1.RegisterSnapshotRequest{
		Uri:   result.URI,
		Bytes: result.Bytes,
	}); err != nil {
		return nil, fmt.Errorf("register snapshot: %w", err)
	}

	return map[string]any{
		"uri":            result.URI,
		"snapshot_bytes": result.Bytes,
		"scheduled":      actBody.Scheduled,
	}, nil
}

func (h *ActionHandler) recentScheduledSnapshotExists(ctx context.Context, nodeCfg types.NodeConfig) (bool, error) {
	var mdExists bool
	md, err := h.snapshotClient.GetMetadata(ctx)
	if err != nil {
		if !errors.Is(err, openbaotypes.ErrSnapshotNotFound) {
			return false, fmt.Errorf("get metadata: %w", err)
		}
	} else {
		mdExists = true
	}

	stackCfg, ok := nodeCfg.StackConfig.(*openbaov1.Config)
	if !ok || stackCfg == nil {
		return false, fmt.Errorf("unexpected stack config type, want *openbaov1.Config got %T", nodeCfg.StackConfig)
	}

	periodicInterval := time.Second * time.Duration(stackCfg.GetSnapshotConfig().GetPeriodicIntervalSeconds())
	if periodicInterval == 0 {
		h.logger.Warn("Periodic snapshot disabled in node config, no-op action")
		return false, nil
	}

	if mdExists {
		threshold := periodicInterval - time.Minute
		if time.Since(md.LastScheduledSnapshotCreatedAt) < threshold {
			return true, nil
		}
	}

	return false, nil
}

func (h *ActionHandler) handleSnapshotsRestore(ctx context.Context, act types.Action) (_ map[string]any, err error) {
	var actBody openbaotypes.ActionSnapshotRestore
	if err = json.Unmarshal([]byte(act.Body()), &actBody); err != nil {
		return nil, fmt.Errorf("unmarshal action: %w", err)
	}
	if actBody.URI == "" {
		return nil, fmt.Errorf("missing URI")
	}

	restoreID, err := uuid.Parse(actBody.RestoreID)
	if err != nil {
		return nil, fmt.Errorf("parse restore ID: %w", err)
	}

	defer func() {
		var errString string
		if err != nil {
			errString = err.Error()
		}

		if _, notifyErr := h.apiClient.NotifyRestoreCompleted(ctx, &openbaov1.NotifyRestoreCompletedRequest{
			SnapshotRestoreId: restoreID.String(),
			Error:             errString,
		}); notifyErr != nil {
			h.logger.Error(
				"Error notifying API of completed restore",
				"err", notifyErr,
				"restore_err", err,
				"snapshot_restore_id", restoreID.String(),
			)
		}
	}()

	snapshot, err := h.snapshotClient.GetSnapshot(ctx, actBody.URI)
	if err != nil {
		return nil, fmt.Errorf("get snapshot: %w", err)
	}

	token, err := h.authenticator(ctx, authenticatorRoleClusterOperator, authenticatorMountClusterOperator)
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

	return map[string]any{"snapshot_id": actBody.SnapshotID, "uri": actBody.URI}, nil
}
