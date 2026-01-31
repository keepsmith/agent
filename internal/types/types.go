// Package types holds shared types used across the module.
package types //nolint:revive

import (
	"context"
	"iter"
	"net/http"

	"google.golang.org/grpc"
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

// APIClient is a client for interacting with the Stackforger API.
type APIClient interface {
	RegisterNode(ctx context.Context, in *agentv1.RegisterNodeRequest, opts ...grpc.CallOption) (*agentv1.RegisterNodeResponse, error)
	RecordActionOutcome(ctx context.Context, in *agentv1.RecordActionOutcomeRequest, opts ...grpc.CallOption) (*agentv1.RecordActionOutcomeResponse, error)
	PostMetrics(ctx context.Context, in *agentv1.PostMetricsRequest, opts ...grpc.CallOption) (*agentv1.PostMetricsResponse, error)
}

// NodeConfig holds dynamic node configuration retrieved from the API.
type NodeConfig struct {
	StackConfig proto.Message
}

// Action is an action which the agent is expected to run.
type Action interface {
	ID() string
	Type() string
}

// ReceivedAction is an action that has been received and is pending running.
type ReceivedAction struct {
	Action

	// Done provides an interface for the receiver to commit message processing,
	// and must be called after the consumer has processed the message.
	Done func(ctx context.Context, done bool)
}

// ActionReceiver receives actions for handling.
type ActionReceiver interface {
	Actions(ctx context.Context) iter.Seq2[ReceivedAction, error]
}

// ActionHandler handles actions.
type ActionHandler interface {
	Handle(ctx context.Context, nodeCfg NodeConfig, action Action) (map[string]any, error)
}

// CloudProvider is a cloud provider, such as AWS.
type CloudProvider interface {
	Name() string
	GetInstanceID() string
	GetRegion() string
	GetActionReceiver() ActionReceiver
}

// StackProvider is a stack provider for a particular stack, such as OpenBao.
type StackProvider interface {
	GetActionHandler() ActionHandler
}
