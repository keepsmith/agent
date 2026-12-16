// SPDX-License-Identifier: MPL-2.0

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
	"strconv"
	"time"

	agentv1 "github.com/keepsmith/agent/internal/generated/grpc/agent/v1"
	openbaov1 "github.com/keepsmith/agent/internal/generated/grpc/openbao/v1"
	"github.com/keepsmith/agent/internal/stackproviders/openbao/httpclient"
	openbaotypes "github.com/keepsmith/agent/internal/stackproviders/openbao/types"
	"github.com/keepsmith/agent/internal/types"
)

// TaskHandler is an OpenBao action handler.
type TaskHandler struct {
	cloudProvider      types.CloudProvider
	openBaoProvider    openbaotypes.OpenBaoCloudProvider
	authenticator      openbaotypes.Authenticator
	snapshotClient     openbaotypes.SnapshotClient
	credentialsManager openbaotypes.CredentialsManager
	apiClient          openbaotypes.APIClient
	httpClient         *http.Client
	nodectlHTTPClient  types.HTTPClient
	cfg                openbaotypes.Config
	logger             *slog.Logger
}

// NewTaskHandler returns a new OpenBao action handler.
func NewTaskHandler(
	cloudProvider types.CloudProvider,
	openBaoProvider openbaotypes.OpenBaoCloudProvider,
	authenticator openbaotypes.Authenticator,
	snapshotClient openbaotypes.SnapshotClient,
	credentialsManager openbaotypes.CredentialsManager,
	apiClient openbaotypes.APIClient,
	httpClient *http.Client,
	nodectlHTTPClient types.HTTPClient,
	cfg openbaotypes.Config,
	logger *slog.Logger,
) (*TaskHandler, error) {
	return &TaskHandler{
		cloudProvider:      cloudProvider,
		openBaoProvider:    openBaoProvider,
		authenticator:      authenticator,
		snapshotClient:     snapshotClient,
		credentialsManager: credentialsManager,
		apiClient:          apiClient,
		httpClient:         httpClient,
		nodectlHTTPClient:  nodectlHTTPClient,
		cfg:                cfg,
		logger:             logger,
	}, nil
}

const (
	snapshotPath          = "/v1/sys/storage/raft/snapshot"
	removePeerPath        = "/v1/sys/storage/raft/remove-peer"
	nodectlRequestTimeout = 20 * time.Minute
)

// Handle handles an incoming task.
func (h *TaskHandler) Handle(ctx context.Context, task *agentv1.Task, stackCfg *agentv1.StackConfig) (map[string]string, error) {
	h.logger.Info("Handling OpenBao task", "type", fmt.Sprintf("%T", task.GetPayload()))

	switch p := task.GetPayload().(type) {
	case *agentv1.Task_OpenbaoCreateSnapshot:
		return h.handleSnapshotsCreate(ctx, task.GetId(), p.OpenbaoCreateSnapshot, stackCfg)
	case *agentv1.Task_OpenbaoRestoreSnapshot:
		return h.handleSnapshotsRestore(ctx, p.OpenbaoRestoreSnapshot)
	case *agentv1.Task_OpenbaoRemovePeer:
		return h.handleRemovePeer(ctx, p.OpenbaoRemovePeer)
	case *agentv1.Task_OpenbaoPrepareForShutdown:
		return h.handlePrepareForShutdown(ctx, p.OpenbaoPrepareForShutdown)
	default:
		return nil, fmt.Errorf("unknown action type: %T", task.GetPayload())
	}
}

func (h *TaskHandler) handleSnapshotsCreate(ctx context.Context, taskID string, task *openbaov1.CreateSnapshotTask, stackCfg *agentv1.StackConfig) (map[string]string, error) {
	if task.GetScheduled() {
		if recentScheduledSnapshotExists, err := h.recentScheduledSnapshotExists(ctx, stackCfg); err != nil {
			return nil, fmt.Errorf("check snapshot exists: %w", err)
		} else if recentScheduledSnapshotExists {
			h.logger.Info("Skipping scheduled snapshot, one already exists within the threshold period")

			return map[string]string{
				"skipped":   "true",
				"scheduled": "true",
			}, nil
		}
	}

	client := *h.httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	endpoint, clusterID, err := h.getLeaderEndpointAndClusterIDForSnapshot(ctx, &client)
	if err != nil {
		return nil, fmt.Errorf("get leader endpoint and cluster ID: %w", err)
	}

	authenticator := h.openBaoProvider.GetAuthenticator(&client, endpoint)
	token, err := authenticator.Authenticate(ctx, openbaotypes.AuthenticatorRoleClusterOperator, openbaotypes.AuthenticatorMountClusterOperator)
	if err != nil {
		return nil, fmt.Errorf("authenticate: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, "GET", endpoint+snapshotPath, nil)
	if err != nil {
		return nil, fmt.Errorf("new request: %w", err)
	}
	req.Header.Add("X-Vault-Token", token)

	resp, err := client.Do(req)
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

	if task.GetScheduled() {
		if err = h.snapshotClient.PutMetadata(ctx, openbaotypes.SnapshotMetadata{LastScheduledSnapshotCreatedAt: time.Now()}); err != nil {
			return nil, fmt.Errorf("put metadata: %w", err)
		}
	}

	credentialsSecretVersionID, err := h.credentialsManager.CurrentVersionID(ctx)
	if err != nil {
		return nil, fmt.Errorf("current credentials version: %w", err)
	}

	registerReq := &openbaov1.RegisterSnapshotRequest{
		Uri:       result.URI,
		Bytes:     result.Bytes,
		TaskId:    taskID,
		ClusterId: clusterID,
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
		"scheduled":      strconv.FormatBool(task.GetScheduled()),
	}, nil
}

// getLeaderEndpointAndClusterIDForSnapshot finds the current leader and returns its direct
// API endpoint and cluster ID.
//
// This is an inefficient method of fetching the current leader, and is intended
// for use only when the primary method of communicating with the OpenBao API
// (i.e. via the ELB) is unavailable, e.g. taking a snapshot after the ELB has
// been drained.
func (h *TaskHandler) getLeaderEndpointAndClusterIDForSnapshot(ctx context.Context, client *http.Client) (string, string, error) {
	nodes, err := h.cloudProvider.GetNodes(ctx, h.cfg.StackID)
	if err != nil {
		return "", "", fmt.Errorf("get nodes: %w", err)
	}

	for _, node := range nodes {
		if node.Role != types.NodeRoleStack {
			continue
		}
		endpoint := fmt.Sprintf("https://%s:%d", node.Hostname, APIPort)
		health, err := httpclient.GetHealth(ctx, endpoint, client)
		if err != nil {
			h.logger.Warn("Unable to probe OpenBao node for snapshot", "hostname", node.Hostname, "err", err)
			continue
		}
		if health.Initialized && !health.Sealed && !health.Standby && !health.PerformanceStandby && health.ClusterID != "" {
			return endpoint, health.ClusterID, nil
		}
	}

	return "", "", errors.New("no healthy active OpenBao node with a cluster ID found")
}

func (h *TaskHandler) recentScheduledSnapshotExists(ctx context.Context, stackCfg *agentv1.StackConfig) (bool, error) {
	var mdExists bool
	md, err := h.snapshotClient.GetMetadata(ctx)
	if err != nil {
		if !errors.Is(err, openbaotypes.ErrSnapshotNotFound) {
			return false, fmt.Errorf("get metadata: %w", err)
		}
	} else {
		mdExists = true
	}

	openBaoCfg := stackCfg.GetOpenbao()
	if openBaoCfg == nil {
		return false, fmt.Errorf("unexpected stack config type, want *openbaov1.Config got %T", stackCfg.GetConfig())
	}

	periodicInterval := time.Second * time.Duration(openBaoCfg.GetSnapshotConfig().GetPeriodicIntervalSeconds())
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

func (h *TaskHandler) handleSnapshotsRestore(ctx context.Context, task *openbaov1.RestoreSnapshotTask) (_ map[string]string, err error) {
	if task.GetUri() == "" {
		return nil, fmt.Errorf("missing URI")
	}

	snapshot, err := h.snapshotClient.GetSnapshot(ctx, task.GetUri())
	if err != nil {
		return nil, fmt.Errorf("get snapshot: %w", err)
	}

	// During deployment, task handler does not currently wait for a healthy
	// cluster, so we do it explicitly here.
	if err := h.waitForCluster(ctx, h.httpClient, 5*time.Minute); err != nil {
		return nil, fmt.Errorf("wait for cluster: %w", err)
	}

	// TODO: move logic below to snapshot client

	token, err := h.authenticator.Authenticate(ctx, openbaotypes.AuthenticatorRoleClusterOperator, openbaotypes.AuthenticatorMountClusterOperator)
	if err != nil {
		return nil, fmt.Errorf("authenticate: %w", err)
	}

	req, err := http.NewRequestWithContext(
		ctx,
		"POST",
		h.cfg.ClusterURL+snapshotPath,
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

	h.logger.Info("Restored snapshot successfully", "key", task.GetUri())

	if versionID := task.GetCredentialsSecretVersionId(); versionID != "" {
		if err := h.credentialsManager.RestoreVersion(ctx, versionID); err != nil {
			return nil, fmt.Errorf("restore credentials secret version: %w", err)
		}
		h.logger.Info("Restored credentials secret version", "version_id", versionID)
	}

	h.authenticator.Invalidate(openbaotypes.AuthenticatorRoleClusterOperator, openbaotypes.AuthenticatorMountClusterOperator)

	return map[string]string{"snapshot_id": task.GetSnapshotId(), "uri": task.GetUri()}, nil
}

func (h *TaskHandler) handleRemovePeer(ctx context.Context, task *openbaov1.RemovePeerTask) (map[string]string, error) {
	token, err := h.authenticator.Authenticate(ctx, openbaotypes.AuthenticatorRoleClusterOperator, openbaotypes.AuthenticatorMountClusterOperator)
	if err != nil {
		return nil, fmt.Errorf("authenticate: %w", err)
	}

	serverID := task.GetServerId()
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
		h.cfg.ClusterURL+removePeerPath,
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

func (h *TaskHandler) handlePrepareForShutdown(ctx context.Context, task *openbaov1.PrepareForShutdownTask) (map[string]string, error) {
	nodes, err := h.cloudProvider.GetNodes(ctx, h.cfg.StackID)
	if err != nil {
		return nil, fmt.Errorf("get nodes: %w", err)
	}

	var node types.Node
	var found bool
	for _, candidate := range nodes {
		if candidate.CloudInstanceID == task.GetCloudInstanceId() {
			node = candidate
			found = true
		}
	}
	if !found {
		h.logger.Info("Unable to find instance in handlePrepareForShutdown. The instance is probably already terminated.", "cloud_instance_id", task.GetCloudInstanceId())
		return nil, nil
	}

	url := fmt.Sprintf("https://%s:%d/shutdown", node.Hostname, h.cfg.NodectlPort)

	requestCtx, cancel := context.WithTimeout(ctx, nodectlRequestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(requestCtx, http.MethodPost, url, nil)
	if err != nil {
		return nil, fmt.Errorf("new request: %w", err)
	}

	resp, err := h.nodectlHTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("do request: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected HTTP status code (want 200, got %d)", resp.StatusCode)
	}

	type shutdownResponse struct {
		Success bool `json:"success"`
	}

	var respBody shutdownResponse
	if err := json.NewDecoder(resp.Body).Decode(&respBody); err != nil {
		return nil, fmt.Errorf("decode response body: %w", err)
	}

	if !respBody.Success {
		return nil, errors.New("shutdown endpoint did not report success")
	}

	h.logger.Info("Shut down OpenBao node successfully", "cloud_instance_id", task.GetCloudInstanceId())

	return nil, nil
}

func (h *TaskHandler) waitForCluster(ctx context.Context, httpClient *http.Client, timeout time.Duration) error {
	logger := h.logger.With("cluster_url", h.cfg.ClusterURL, "timeout", timeout)

	ctx, cancel := context.WithTimeoutCause(ctx, timeout, fmt.Errorf("timed out after %v waiting for healthy cluster: %s", timeout, h.cfg.ClusterURL))
	defer cancel()

	const interval = 10 * time.Second
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}

		health, err := httpclient.GetHealth(ctx, h.cfg.ClusterURL, httpClient)
		switch {
		case err == nil && health.Initialized && !health.Sealed:
			logger.Info("Cluster reporting healthy, will continue")
			return nil
		case err != nil:
			logger.Info("Cluster not reporting healthy, will retry", "err", err)
		default:
			logger.Info("Cluster not reporting healthy, will retry", "initialized", health.Initialized, "sealed", health.Sealed)
		}

		select {
		case <-ticker.C:
		case <-ctx.Done():
			return context.Cause(ctx)
		}
	}
}
