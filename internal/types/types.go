// Package types holds shared types used across the module.
package types

import (
	"context"
	"errors"
	"iter"
	"net/http"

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
}

// NodeConfig holds dynamic node configuration retrieved from the API.
type NodeConfig struct {
	StackConfig proto.Message
}

// ActionType is the type of an action.
type ActionType string

// ActionTrigger is the trigger for an intended action.
type ActionTrigger struct {
	ID   string // ID is the ID of the ActionTrigger, not the action itself.
	Type ActionType
	Body []byte
}

// Action is an action which the agent is expected to run.
type Action interface {
	ID() string
	Type() ActionType
	Body() string
}

// ConsumedAction is an action that has been consumed and is pending running.
type ConsumedAction struct {
	Action

	// Done provides an interface for the consumer to commit message processing,
	// and must be called after the consumer has processed the message.
	Done func(ctx context.Context, done bool)
}

// ActionConsumer consumes actions for handling.
type ActionConsumer interface {
	Actions(ctx context.Context) iter.Seq2[ConsumedAction, error]
}

// ActionHandler handles actions.
type ActionHandler interface {
	Handle(ctx context.Context, nodeCfg NodeConfig, action Action) (map[string]any, error)
}

// ActionEnqueuer enqueues actions for later processing.
type ActionEnqueuer interface {
	EnqueueAction(ctx context.Context, actionType ActionType, body []byte) error
}

// CloudProvider is a cloud provider, such as AWS.
type CloudProvider interface {
	Name() string
	GetInstanceID() string
	GetRegion() string
	GetActionConsumer() ActionConsumer
	GetActionEnqueuer() ActionEnqueuer
}

// StackProvider is a stack provider for a particular stack, such as OpenBao.
type StackProvider interface {
	GetMetrics(ctx context.Context) (map[string]any, error)
	GetActionHandler() ActionHandler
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
	ForceRelease(ctx context.Context, key string) error
	IsHeld(ctx context.Context, key string) (string, bool, error)
}

// ErrLeaseUnavailable is returned when a lease is already held by another owner.
var ErrLeaseUnavailable = errors.New("lease unavailable")

// ErrLeaseRetriable is returned when a lease failed to be allocated due to a
// conflict, but may be retried.
var ErrLeaseRetriable = errors.New("lease retriable")
