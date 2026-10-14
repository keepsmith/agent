//go:build openbao

// Package httpclient provides an HTTP client for interacting with the OpenBao
// server, and associated helpers.
package httpclient

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	openbaotypes "github.com/keepsmith/agent/internal/stackproviders/openbao/types"
)

// ErrTokenRejected is returned when the server rejects the provided token with
// a 401 or 403 response.
var ErrTokenRejected = errors.New("token rejected")

// timeout is a safe maximum value, and should be further tuned on a
// per-request basis.
const timeout = 10 * time.Second

// New returns a new *http.Client for communicating with the OpenBao
// server.
func New(caCertPath string) (*http.Client, error) {
	ca, err := os.ReadFile(caCertPath) //nolint:gosec // Allow configuring CA cert path.
	if err != nil {
		return nil, fmt.Errorf("read CA certificate: %w", err)
	}

	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return nil, errors.New("CA file contains no usable certificates")
	}

	return &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				RootCAs:    pool,
				MinVersion: tls.VersionTLS13,
			},
		},
		Timeout: timeout,
	}, nil
}

// HealthResponse is the response of the OpenBao /v1/sys/health endpoint.
type HealthResponse struct {
	Version                    string `json:"version"`
	Initialized                bool   `json:"initialized"`
	Sealed                     bool   `json:"sealed"`
	Standby                    bool   `json:"standby"`
	ClusterID                  string `json:"cluster_id"`
	ClusterName                string `json:"cluster_name"`
	ServerTimeUTC              int    `json:"server_time_utc"`
	PerformanceStandby         bool   `json:"performance_standby"`
	ReplicationDRMode          string `json:"replication_dr_mode"`
	ReplicationPerformanceMode string `json:"replication_performance_mode"`
}

// RaftStateServer holds server data for the [RaftStateResponse].
type RaftStateServer struct {
	Healthy    bool   `json:"healthy"`
	NodeStatus string `json:"node_status"`
}

// RaftStateResponseData holds data for the [RaftStateResponse].
type RaftStateResponseData struct {
	Healthy          bool                       `json:"healthy"`
	FailureTolerance int                        `json:"failure_tolerance"`
	Leader           string                     `json:"leader"`
	Servers          map[string]RaftStateServer `json:"servers"`
	Voters           []string                   `json:"voters"`
}

// RaftStateResponse is the response of the OpenBao
// /v1/sys/storage/raft/autopilot/state endpoint.
type RaftStateResponse struct {
	Data RaftStateResponseData `json:"data"`
}

// GetHealthBytes is a helper function to fetch the raw /v1/sys/health response
// from an OpenBao server.
func GetHealthBytes(ctx context.Context, serverAddr string, httpClient openbaotypes.OpenBaoHTTPClient) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", serverAddr+"/v1/sys/health", nil)
	if err != nil {
		return nil, fmt.Errorf("new request: %w", err)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch sys/health: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck

	// The health endpoint returns both 200 and 429 for successful requests, and
	// possibly others. Keeping the acceptable check intentionally loose.
	// https://openbao.org/api-docs/
	if resp.StatusCode >= 500 {
		return nil, fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}

	return body, nil
}

// GetHealthInitialized reports whether the OpenBao server at serverAddr is
// initialized, treating sealed and uninitialized nodes as reachable rather than
// as errors.
func GetHealthInitialized(ctx context.Context, serverAddr string, httpClient openbaotypes.OpenBaoHTTPClient) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", serverAddr+"/v1/sys/health?standbyok=true&sealedcode=200&uninitcode=200", nil)
	if err != nil {
		return false, fmt.Errorf("new request: %w", err)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return false, fmt.Errorf("fetch sys/health: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck

	if resp.StatusCode >= 500 {
		return false, fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return false, fmt.Errorf("read body: %w", err)
	}

	var health HealthResponse
	if err := json.Unmarshal(body, &health); err != nil {
		return false, fmt.Errorf("parse response: %w", err)
	}

	return health.Initialized, nil
}

// GetRaftStateBytes is a helper function that fetches the
// /v1/sys/storage/raft/autopilot/state endpoint.
func GetRaftStateBytes(ctx context.Context, serverAddr, token string, httpClient openbaotypes.OpenBaoHTTPClient) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", serverAddr+"/v1/sys/storage/raft/autopilot/state", nil)
	if err != nil {
		return nil, fmt.Errorf("new request: %w", err)
	}
	req.Header.Set("X-Vault-Token", token)

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch sys/storage/raft/autopilot/state bytes: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("%w: %d", ErrTokenRejected, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}

	return body, nil
}

// GetHealth is a helper function to fetch the /v1/sys/health response from an
// OpenBao server.
func GetHealth(ctx context.Context, serverAddr string, httpClient openbaotypes.OpenBaoHTTPClient) (HealthResponse, error) {
	healthBytes, err := GetHealthBytes(ctx, serverAddr, httpClient)
	if err != nil {
		return HealthResponse{}, fmt.Errorf("get health bytes: %w", err)
	}

	var healthResp HealthResponse
	if err = json.Unmarshal(healthBytes, &healthResp); err != nil {
		return HealthResponse{}, fmt.Errorf("parse response: %w", err)
	}

	return healthResp, nil
}

// GetRaftState is a helper function to fetch the
// /v1/sys/storage/raft/autopilot/state endpoint.
func GetRaftState(ctx context.Context, serverAddr, token string, httpClient openbaotypes.OpenBaoHTTPClient) (RaftStateResponse, error) {
	stateBytes, err := GetRaftStateBytes(ctx, serverAddr, token, httpClient)
	if err != nil {
		return RaftStateResponse{}, fmt.Errorf("get raft state: %w", err)
	}

	var stateResp RaftStateResponse
	if err = json.Unmarshal(stateBytes, &stateResp); err != nil {
		return RaftStateResponse{}, fmt.Errorf("parse response: %w", err)
	}

	return stateResp, nil
}
