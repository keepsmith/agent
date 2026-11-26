// SPDX-License-Identifier: MPL-2.0

//go:build openbao

// Package types holds OpenBao-specific types.
package types

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	agentv1 "github.com/keepsmith/agent/internal/generated/grpc/agent/v1"
	openbaov1 "github.com/keepsmith/agent/internal/generated/grpc/openbao/v1"
)

// OpenBaoCloudProvider provides cloud functionality for OpenBao deployments.
type OpenBaoCloudProvider interface {
	GetAuthenticator(OpenBaoHTTPClient, string) Authenticator
	GetSnapshotClient() SnapshotClient
	GetCredentialsManager() CredentialsManager
}

// CredentialsManager manages the cloud-stored OpenBao root credentials
// associated with the cluster.
type CredentialsManager interface {
	CurrentVersionID(ctx context.Context) (string, error)
	RestoreVersion(ctx context.Context, versionID string) error
}

// Config holds OpenBao configuration.
type Config struct {
	StackID                 string
	ClusterURL              string
	CACertParameterName     string
	NodectlPort             int
	NodectlServerCACertPath string
	NodectlServerName       string
	CollectMetricsInterval  time.Duration
	CollectMetricsTimeout   time.Duration
}

// Authenticator authenticates using ambient cloud credentials.
type Authenticator interface {
	Authenticate(ctx context.Context, role string, mount string) (string, error)
	Invalidate(role string, mount string)
}

// Authenticator constants matching the role and mount created for keepsmith
// usage during bootstrap.
const (
	AuthenticatorRoleClusterOperator  = "cluster-operator"
	AuthenticatorMountClusterOperator = "keepsmith-internal"
)

// SnapshotMetadata holds metadata about the current snapshot state.
type SnapshotMetadata struct {
	LastScheduledSnapshotCreatedAt time.Time `json:"last_scheduled_snapshot_created_at"`
}

// ErrSnapshotNotFound is returned if a snapshot is not found.
var ErrSnapshotNotFound = errors.New("snapshot not found")

// SnapshotClient provides snapshot functionality on a cloud-specific basis.
type SnapshotClient interface {
	PutMetadata(ctx context.Context, md SnapshotMetadata) error
	GetMetadata(ctx context.Context) (SnapshotMetadata, error)
	PutSnapshot(ctx context.Context, snapshot io.Reader) (PutSnapshotResult, error)
	GetSnapshot(ctx context.Context, uri string) ([]byte, error)
}

// PutSnapshotResult is the result of a PutSnapshot call.
type PutSnapshotResult struct {
	URI   string
	Bytes int64
}

// OpenBaoHTTPClient is an HTTP client configured to communicate with the
// OpenBao server.
type OpenBaoHTTPClient interface {
	Do(*http.Request) (*http.Response, error)
}

// APIClient is a gRPC client for the Keepsmith OpenBao API.
type APIClient interface {
	agentv1.MetricsServiceClient
	openbaov1.SnapshotsServiceClient
}
