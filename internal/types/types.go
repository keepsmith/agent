// SPDX-License-Identifier: MPL-2.0

// Package types holds shared types used across the module.
package types

import (
	"context"
	"errors"
	"net/http"
	"os/exec"

	agentv1 "github.com/keepsmith/agent/internal/generated/grpc/agent/v1"
)

// HTTPClient is an HTTP client.
type HTTPClient interface {
	Do(*http.Request) (*http.Response, error)
}

// OpenBaoHTTPClient is an HTTP client configured to communicate with the
// OpenBao server.
type OpenBaoHTTPClient = HTTPClient

// APIClient is a client for interacting with the Keepsmith gRPC API.
type APIClient interface {
	agentv1.NodeServiceClient
	agentv1.MetricsServiceClient
	agentv1.TaskServiceClient
}

// NodeRole is the role of a node.
type NodeRole string

// Node roles.
const (
	NodeRoleUnknown NodeRole = "unknown"
	NodeRoleAgent   NodeRole = "agent" // NodeRoleAgent is a Keepsmith agent.
	NodeRoleStack   NodeRole = "stack" // NodeRoleStack is a stack-specific node.
)

// Node represents a single node, independent of any stack.
type Node struct {
	CloudInstanceID string
	CloudProvider   string
	CloudRegion     string
	Hostname        string
	InstanceType    string
	PrivateIPV4     string
	Role            NodeRole
}

// RegisteredNode is a registered node.
type RegisteredNode struct {
	Node

	ShouldReregister bool // ShouldReregister is true if the node should be reregistered at the next opportunity.
}

// TaskHandler handles tasks.
type TaskHandler interface {
	Handle(ctx context.Context, task *agentv1.Task, stackConfig *agentv1.StackConfig) (map[string]string, error)
}

// CloudProvider is a cloud provider, such as AWS.
type CloudProvider interface {
	Name() string
	GetInstanceID() string
	GetInstanceType() string
	GetRegion() string
	GetNodes(ctx context.Context, stackID string) ([]Node, error)
	GetParameter(ctx context.Context, name string) (string, error)
}

// ErrParameterNotFound indicates that a requested cloud parameter does not exist.
var ErrParameterNotFound = errors.New("parameter not found")

// StackProvider is a stack provider for a particular stack, such as OpenBao.
type StackProvider interface {
	GetTaskHandler() TaskHandler
	IsReady(ctx context.Context) (bool, error)
	Run(ctx context.Context) error
}

// Lease is a lease.
type Lease struct {
	ID  string // ID is a string which uniquely identifies the lease. It should not be relied upon for any particular purpose.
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

// Result holds the result of some action, or an error if that action was
// unsuccessful.
type Result[T any] struct {
	V   T
	Err error
}

// IsErr returns true if the result was not successful, that is if error is
// non-nil.
func (r Result[T]) IsErr() bool {
	return r.Err != nil
}

// Explode returns the Result's value and error.
func (r Result[T]) Explode() (T, error) {
	if r.Err != nil {
		var v T
		return v, r.Err
	}

	return r.V, nil
}
