//go:build openbao

// Package types holds OpenBao-specific types.
package types

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	openbaov1 "github.com/stackforger/agent/internal/generated/grpc/openbao/v1"
)

// OpenBaoCloudProvider provides cloud functionality for OpenBao deployments.
type OpenBaoCloudProvider interface {
	GetAuthenticator(OpenBaoHTTPClient, Config) Authenticator
	GetSnapshotClient() SnapshotClient
	GetUpgradeClient() UpgradeClient
	GetAuditLogsUploader() AuditLogsUploader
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
	ServerAddr string
	CACertPath string
	Upgrade    UpgradeConfig
}

// Authenticator authenticates using ambient cloud credentials.
type Authenticator interface {
	Authenticate(ctx context.Context, role string, mount string) (string, error)
	Invalidate(role string, mount string)
}

// Authenticator constants matching the role and mount created for stackforger
// usage during bootstrap.
const (
	AuthenticatorRoleClusterOperator  = "cluster-operator"
	AuthenticatorMountClusterOperator = "stackforger-internal"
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

// UpgradeConfig holds configuration for upgrading OpenBao.
type UpgradeConfig struct {
	NodeHealthInterval  time.Duration
	NodeHealthThreshold time.Duration
	NodeHealthTimeout   time.Duration
}

// UpgradeParams are the parameters to pass to an Upgrade call.
type UpgradeParams struct {
	TargetVersion      string
	GitHubDownloadPath string
}

// UpgradeClient is a client for performing an upgrade of the OpenBao
// installation.
type UpgradeClient interface {
	Upgrade(ctx context.Context, params UpgradeParams) error
}

// AuditLogsUploader uploads rotated audit log files to durable storage.
// Local retention of rotated files is managed by logrotate.
type AuditLogsUploader interface {
	UploadRotatedLogs(ctx context.Context) error
	ForceRotate(ctx context.Context) error
}

// OpenBaoHTTPClient is an HTTP client configured to communicate with the
// OpenBao server.
type OpenBaoHTTPClient interface {
	Do(*http.Request) (*http.Response, error)
}

// APIClient is a gRPC client for the Stackforger OpenBao API.
type APIClient interface {
	openbaov1.SnapshotsServiceClient
	openbaov1.UpgradesServiceClient
	openbaov1.AuditLogsServiceClient
}
