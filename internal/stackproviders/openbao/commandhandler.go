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
	"os/exec"
	"strconv"
	"time"

	"github.com/google/uuid"

	agentv1 "github.com/stackforger/agent/internal/generated/grpc/agent/v1"
	openbaov1 "github.com/stackforger/agent/internal/generated/grpc/openbao/v1"
	sharedv1 "github.com/stackforger/agent/internal/generated/grpc/shared/v1"
	openbaotypes "github.com/stackforger/agent/internal/stackproviders/openbao/types"
	"github.com/stackforger/agent/internal/types"
)

// CommandHandler is an OpenBao action handler.
type CommandHandler struct {
	stackID            uuid.UUID
	cloudProvider      types.CloudProvider
	authenticator      openbaotypes.Authenticator
	snapshotClient     openbaotypes.SnapshotClient
	upgradeClient      openbaotypes.UpgradeClient
	auditLogsUploader  openbaotypes.AuditLogsUploader
	credentialsManager openbaotypes.CredentialsManager
	apiClient          openbaotypes.APIClient
	httpClient         openbaotypes.OpenBaoHTTPClient
	commandFunc        types.CommandFunc
	cfg                openbaotypes.Config
	logger             *slog.Logger
}

// NewCommandHandler returns a new OpenBao action handler.
func NewCommandHandler(
	stackID uuid.UUID,
	cloudProvider types.CloudProvider,
	authenticator openbaotypes.Authenticator,
	snapshotClient openbaotypes.SnapshotClient,
	upgradeClient openbaotypes.UpgradeClient,
	auditLogsUploader openbaotypes.AuditLogsUploader,
	credentialsManager openbaotypes.CredentialsManager,
	apiClient openbaotypes.APIClient,
	httpClient openbaotypes.OpenBaoHTTPClient,
	commandFunc types.CommandFunc,
	cfg openbaotypes.Config,
	logger *slog.Logger,
) (*CommandHandler, error) {
	return &CommandHandler{
		stackID:            stackID,
		cloudProvider:      cloudProvider,
		authenticator:      authenticator,
		snapshotClient:     snapshotClient,
		upgradeClient:      upgradeClient,
		auditLogsUploader:  auditLogsUploader,
		credentialsManager: credentialsManager,
		apiClient:          apiClient,
		httpClient:         httpClient,
		commandFunc:        commandFunc,
		cfg:                cfg,
		logger:             logger,
	}, nil
}

const (
	snapshotPath   = "/v1/sys/storage/raft/snapshot"
	removePeerPath = "/v1/sys/storage/raft/remove-peer"
)

// Handle handles an incoming command.
func (h *CommandHandler) Handle(ctx context.Context, cmd *agentv1.Command, nodeCfg types.NodeConfig) (map[string]string, error) {
	h.logger.Info("Handling OpenBao command", "type", fmt.Sprintf("%T", cmd.GetPayload()))

	switch p := cmd.GetPayload().(type) {
	case *agentv1.Command_OpenbaoCreateSnapshot:
		return h.handleSnapshotsCreate(ctx, p.OpenbaoCreateSnapshot, nodeCfg)
	case *agentv1.Command_OpenbaoRestoreSnapshot:
		return h.handleSnapshotsRestore(ctx, p.OpenbaoRestoreSnapshot)
	case *agentv1.Command_OpenbaoRemovePeer:
		return h.handleRemovePeer(ctx, p.OpenbaoRemovePeer)
	case *agentv1.Command_OpenbaoPrepareForShutdown:
		return h.handlePrepareForShutdown(ctx, p.OpenbaoPrepareForShutdown)
	case *agentv1.Command_OpenbaoUpgradeNode:
		return h.handleUpgradeNode(ctx, p.OpenbaoUpgradeNode)
	case *agentv1.Command_OpenbaoUploadAuditLogs:
		return h.handleUploadAuditLogs(ctx, p.OpenbaoUploadAuditLogs)
	default:
		return nil, fmt.Errorf("unknown action type: %T", cmd.GetPayload())
	}
}

func (h *CommandHandler) handleSnapshotsCreate(ctx context.Context, cmd *openbaov1.CreateSnapshotCommand, nodeCfg types.NodeConfig) (map[string]string, error) {
	if cmd.GetScheduled() {
		if recentScheduledSnapshotExists, err := h.recentScheduledSnapshotExists(ctx, nodeCfg); err != nil {
			return nil, fmt.Errorf("check snapshot exists: %w", err)
		} else if recentScheduledSnapshotExists {
			return nil, fmt.Errorf("snapshot already created within threshold period")
		}
	}

	token, err := h.authenticator.Authenticate(ctx, openbaotypes.AuthenticatorRoleClusterOperator, openbaotypes.AuthenticatorMountClusterOperator)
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

	if cmd.GetScheduled() {
		if err = h.snapshotClient.PutMetadata(ctx, openbaotypes.SnapshotMetadata{LastScheduledSnapshotCreatedAt: time.Now()}); err != nil {
			return nil, fmt.Errorf("put metadata: %w", err)
		}
	}

	credentialsSecretVersionID, err := h.credentialsManager.CurrentVersionID(ctx)
	if err != nil {
		return nil, fmt.Errorf("current credentials version: %w", err)
	}

	registerReq := &openbaov1.RegisterSnapshotRequest{
		Uri:   result.URI,
		Bytes: result.Bytes,
	}
	if credentialsSecretVersionID != "" {
		registerReq.CredentialsSecretVersionId = &credentialsSecretVersionID
	}

	if _, err = h.apiClient.RegisterSnapshot(ctx, registerReq); err != nil {
		return nil, fmt.Errorf("register snapshot: %w", err)
	}

	return map[string]string{
		"uri":            result.URI,
		"snapshot_bytes": strconv.FormatInt(result.Bytes, 10),
		"scheduled":      strconv.FormatBool(cmd.GetScheduled()),
	}, nil
}

func (h *CommandHandler) recentScheduledSnapshotExists(ctx context.Context, nodeCfg types.NodeConfig) (bool, error) {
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

func (h *CommandHandler) handleSnapshotsRestore(ctx context.Context, cmd *openbaov1.RestoreSnapshotCommand) (_ map[string]string, err error) {
	if cmd.GetUri() == "" {
		return nil, fmt.Errorf("missing URI")
	}

	snapshot, err := h.snapshotClient.GetSnapshot(ctx, cmd.GetUri())
	if err != nil {
		return nil, fmt.Errorf("get snapshot: %w", err)
	}

	// TODO: move logic below to snapshot client

	token, err := h.authenticator.Authenticate(ctx, openbaotypes.AuthenticatorRoleClusterOperator, openbaotypes.AuthenticatorMountClusterOperator)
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

	h.logger.Info("Restored snapshot successfully", "key", cmd.GetUri())

	if versionID := cmd.GetCredentialsSecretVersionId(); versionID != "" {
		if err := h.credentialsManager.RestoreVersion(ctx, versionID); err != nil {
			return nil, fmt.Errorf("restore credentials secret version: %w", err)
		}
		h.logger.Info("Restored credentials secret version", "version_id", versionID)
	}

	h.authenticator.Invalidate(openbaotypes.AuthenticatorRoleClusterOperator, openbaotypes.AuthenticatorMountClusterOperator)

	return map[string]string{"snapshot_id": cmd.GetSnapshotId(), "uri": cmd.GetUri()}, nil
}

func (h *CommandHandler) handleRemovePeer(ctx context.Context, cmd *openbaov1.RemovePeerCommand) (map[string]string, error) {
	token, err := h.authenticator.Authenticate(ctx, openbaotypes.AuthenticatorRoleClusterOperator, openbaotypes.AuthenticatorMountClusterOperator)
	if err != nil {
		return nil, fmt.Errorf("authenticate: %w", err)
	}

	serverID := cmd.GetServerId()
	if serverID == "" {
		return nil, fmt.Errorf("missing server ID")
	}

	payload, err := json.Marshal(map[string]string{"server_id": serverID})
	if err != nil {
		return nil, fmt.Errorf("marshal payload: %w", err)
	}

	req, err := http.NewRequestWithContext(
		ctx,
		"POST",
		h.cfg.ServerAddr+removePeerPath,
		bytes.NewReader(payload),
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

	return nil, nil
}

func (h *CommandHandler) handlePrepareForShutdown(ctx context.Context, _ *openbaov1.PrepareForShutdownCommand) (map[string]string, error) {
	cmd := h.commandFunc(ctx, "sudo", "systemctl", "stop", "openbao")
	if err := h.runCmd(cmd); err != nil {
		return nil, fmt.Errorf("stop service: %w", err)
	}

	// TODO: delete openbao data directory

	return nil, nil
}

func (h *CommandHandler) handleUpgradeNode(ctx context.Context, cmd *openbaov1.UpgradeNodeCommand) (map[string]string, error) {
	if cmd.GetDownloadSource() != openbaov1.DownloadSource_DOWNLOAD_SOURCE_GITHUB {
		return nil, fmt.Errorf("unknown download source")
	}

	var upgradeErrPtr *string
	upgradeErr := h.upgradeClient.Upgrade(ctx, openbaotypes.UpgradeParams{
		TargetVersion:      cmd.GetTargetVersion(),
		GitHubDownloadPath: cmd.GetDownloadPath(),
	})
	if upgradeErr != nil {
		upgradeErrPtr = new(upgradeErr.Error())
	}

	_, err := h.apiClient.MarkUpgradeCompleted(context.WithoutCancel(ctx), &openbaov1.MarkUpgradeCompletedRequest{
		NodeIdentity: &sharedv1.NodeIdentity{
			CloudProvider:   buildCloudProviderPb(h.cloudProvider.Name()),
			CloudInstanceId: h.cloudProvider.GetInstanceID(),
		},
		Error: upgradeErrPtr,
	})
	if err != nil {
		return nil, fmt.Errorf("mark upgrade completed: %w", err)
	}

	return nil, upgradeErr
}

func (h *CommandHandler) handleUploadAuditLogs(ctx context.Context, _ *openbaov1.UploadAuditLogsCommand) (map[string]string, error) {
	h.logger.Info("Rotating and uploading audit logs")

	if err := h.auditLogsUploader.ForceRotate(ctx); err != nil {
		return nil, fmt.Errorf("force rotate: %w", err)
	}

	if err := h.auditLogsUploader.UploadRotatedLogs(ctx); err != nil {
		return nil, fmt.Errorf("upload rotated logs: %w", err)
	}

	return nil, nil
}

func (h *CommandHandler) runCmd(cmd *exec.Cmd) error {
	if output, err := cmd.CombinedOutput(); err != nil {
		var exitCode *int
		if cmd.ProcessState != nil {
			exitCodeVal := cmd.ProcessState.ExitCode()
			exitCode = &exitCodeVal
		}
		h.logger.Error("Command failed", "name", cmd.Path, "args", cmd.Args, "exit_code", exitCode, "output", string(output))
		return fmt.Errorf("run command: %w", err)
	}

	return nil
}
