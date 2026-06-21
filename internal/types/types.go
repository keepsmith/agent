// Package types holds shared types used across the module.
package types

import (
	"context"
	"errors"
	"net/http"
	"os/exec"

	"google.golang.org/protobuf/proto"

	agentv1 "github.com/stackforger/agent/internal/generated/grpc/agent/v1"
)

// HTTPClient is an HTTP client.
type HTTPClient interface {
	Do(*http.Request) (*http.Response, error)
}

// OpenBaoHTTPClient is an HTTP client configured to communicate with the
// OpenBao server.
type OpenBaoHTTPClient = HTTPClient

// APIClient is a client for interacting with the Stackforger gRPC API.
type APIClient interface {
	agentv1.NodeServiceClient
	agentv1.MetricsServiceClient
	agentv1.CommandServiceClient
}

// NodeConfig holds dynamic node configuration retrieved from the API.
type NodeConfig struct {
	StackConfig proto.Message
}

// CommandHandler handles commands.
type CommandHandler interface {
	Handle(ctx context.Context, cmd *agentv1.Command, nodeCfg NodeConfig) (map[string]string, error)
}

// CloudProvider is a cloud provider, such as AWS.
type CloudProvider interface {
	Name() string
	GetInstanceID() string
	GetInstanceType() string
	GetRegion() string
}

// StackProvider is a stack provider for a particular stack, such as OpenBao.
type StackProvider interface {
	GetMetrics(ctx context.Context) (map[string]any, error)
	GetCommandHandler() CommandHandler
	IsReady(ctx context.Context) (bool, error)
	Run(ctx context.Context) error
}

// Lease is a lease.
type Lease struct {
	ID  string // ID is a string which uniquely identifies the lock. It should not be relied upon for any particular purpose.
	Key string
}

// Leaser allows a caller to obtain an exclusive lease on a given key.
type Leaser interface {
	Lease(ctx context.Context, key string, owner string) (Lease, error)
	Release(ctx context.Context, lease Lease) error
	ForceReleaseIfOwner(ctx context.Context, key, staleOwner string) error
	IsHeld(ctx context.Context, key string) (string, bool, error)
}

// ErrLeaseUnavailable is returned when a lease is already held by another owner.
var ErrLeaseUnavailable = errors.New("lease unavailable")

// ErrLeaseRetriable is returned when a lease failed to be allocated due to a
// conflict, but may be retried.
var ErrLeaseRetriable = errors.New("lease retriable")

// CommandFunc is a function that returns an [*exec.Cmd], like
// [exec.CommandContext].
type CommandFunc func(context.Context, string, ...string) *exec.Cmd
