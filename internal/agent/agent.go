// Package agent implements a node agent for reporting metrics and application data, and managing deployed stacks.
package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/keepsmith/agent/internal/buildinfo"
	agentv1 "github.com/keepsmith/agent/internal/generated/grpc/agent/v1"
	sharedv1 "github.com/keepsmith/agent/internal/generated/grpc/shared/v1"
	"github.com/keepsmith/agent/internal/types"
)

// Agent is a node agent.
type Agent struct {
	cloudProvider types.CloudProvider
	stackProvider types.StackProvider
	taskHandler   types.TaskHandler
	collector     MetricsCollector
	apiClient     types.APIClient
	cfg           Config
	logger        *slog.Logger

	// mutable state
	mu              sync.Mutex
	registeredNodes map[string]types.RegisteredNode
	metricsBackoff  time.Duration
	stackCfg        *agentv1.StackConfig
	handlingTask    bool
}

// Option configures an Agent.
type Option func(*Agent)

// WithCollector sets a custom MetricsCollector (for testing).
func WithCollector(c MetricsCollector) Option {
	return func(a *Agent) { a.collector = c }
}

// New creates a new agent.
func New(
	apiClient types.APIClient,
	httpClient types.HTTPClient,
	cloudProvider types.CloudProvider,
	stackProvider types.StackProvider,
	cfg Config,
	logger *slog.Logger,
	opts ...Option,
) *Agent {
	agent := &Agent{
		cloudProvider:   cloudProvider,
		stackProvider:   stackProvider,
		taskHandler:     stackProvider.GetTaskHandler(),
		collector:       NewCollector(cloudProvider, httpClient, cfg, logger),
		apiClient:       apiClient,
		cfg:             cfg,
		logger:          logger,
		registeredNodes: make(map[string]types.RegisteredNode),
	}

	for _, opt := range opts {
		opt(agent)
	}

	return agent
}

// ErrRetriable is an error that can (and should) be retried.
var ErrRetriable = errors.New("retriable")

// Run runs the agent until the context terminates.
func (a *Agent) Run(ctx context.Context) error {
	a.logger.Info("Starting agent", "send_interval", a.cfg.SendInterval, "version", buildinfo.String())

	// try to collect and send metrics immediately
	a.sendMetrics(ctx)

	metricsTimer := time.NewTimer(a.nextBackoff())
	defer metricsTimer.Stop()

	updateStackConfigTicker := time.NewTicker(cmp.Or(a.cfg.UpdateStackConfigInterval, DefaultUpdateStackConfigInterval))
	defer updateStackConfigTicker.Stop()

	checkStackReadyTicker := time.NewTicker(cmp.Or(a.cfg.CheckStackReadyInterval, DefaultCheckStackReadyInterval))
	defer checkStackReadyTicker.Stop()

	pollTaskTicker := time.NewTicker(cmp.Or(a.cfg.PollTaskInterval, DefaultPollTaskInterval))
	defer pollTaskTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			a.logger.Info("Shutting down agent")
			return ctx.Err()
		case <-metricsTimer.C:
			a.sendMetrics(ctx)
			metricsTimer.Reset(a.nextBackoff())
		case <-updateStackConfigTicker.C:
			a.invalidateNodeRegistrations()
		case <-checkStackReadyTicker.C:
			if ready, err := a.stackProvider.IsReady(ctx); err != nil {
				a.logger.Error("Failed to check stack ready", "err", err)
			} else if ready {
				a.logger.Info("Stack is ready")
				checkStackReadyTicker.Stop()

				go func() {
					if runErr := a.stackProvider.Run(ctx); runErr != nil && !errors.Is(runErr, context.Canceled) {
						a.logger.Error("StackProvider.Run returned an error", "err", runErr)
					}
				}()
			}
		case <-pollTaskTicker.C:
			if err := a.pollTask(ctx); err != nil {
				a.logger.Error("Failed to poll task", "err", err)
			}
		}
	}
}

func (a *Agent) pollTask(ctx context.Context) error {
	// Tasks run in a separate goroutine because they can be arbitarily long,
	// and we don't want to block the main for/select loop because that would
	// impact e.g. sending metrics. However, we also don't want to run two
	// tasks concurrently, as this could also lead to unexpected results. This
	// is a bit messy, it might be worth separating task polling into its own
	// separate for/select loop.
	a.mu.Lock()
	if a.handlingTask {
		a.mu.Unlock()
		return nil
	}
	a.mu.Unlock()

	resp, err := a.apiClient.PollTask(ctx, &agentv1.PollTaskRequest{
		AgentIdentity: &sharedv1.NodeIdentity{
			CloudProvider:   buildCloudProvider(a.cloudProvider.Name()),
			CloudInstanceId: a.cloudProvider.GetInstanceID(),
		},
	})
	if err != nil {
		return fmt.Errorf("poll task: %w", err)
	}
	if resp.GetTask() == nil {
		return nil
	}

	a.mu.Lock()
	a.handlingTask = true
	a.mu.Unlock()

	go a.handleTask(ctx, resp.GetTask())

	return nil
}

const (
	// dispatchTaskTimeout bounds the execution of a single task. It must stay
	// below the control plane's own wait timeout, otherwise a caller gives up
	// at the same moment the agent does and the reported error is arbitrary.
	dispatchTaskTimeout = 8 * time.Minute

	heartbeatInterval = 10 * time.Second
)

func (a *Agent) handleTask(ctx context.Context, task *agentv1.Task) {
	defer func() {
		a.mu.Lock()
		a.handlingTask = false
		a.mu.Unlock()
	}()

	taskCtx, cancel := context.WithTimeout(ctx, dispatchTaskTimeout)
	defer cancel()

	done := make(chan struct{})
	defer close(done)

	// output of the task:
	var labels map[string]string
	var taskErr error

	// revoked is set when the control plane reports the task expired and this
	// agent therefore no longer holds the claim:
	var revoked atomic.Bool

	defer func() {
		if revoked.Load() {
			a.logger.Info("Not reporting completion of revoked task", "task_id", task.GetId(), "task_err", taskErr)
			return
		}

		var taskErrPtr *string
		if taskErr != nil {
			taskErrPtr = new(taskErr.Error())
		}

		if _, err := a.apiClient.CompleteTask(context.WithoutCancel(ctx), &agentv1.CompleteTaskRequest{
			TaskId: task.GetId(),
			Labels: labels,
			Error:  taskErrPtr,
		}); err != nil {
			if status.Code(err) == codes.FailedPrecondition {
				a.logger.Info("Completion of revoked task was rejected", "task_id", task.GetId(), "task_err", taskErr)
				return
			}

			a.logger.Error("Error marking task as completed", "err", err)
		}
	}()

	go func() {
		ticker := time.NewTicker(heartbeatInterval)
		defer ticker.Stop()

		for {
			select {
			case <-ticker.C:
				if _, err := a.apiClient.Heartbeat(ctx, &agentv1.HeartbeatRequest{TaskId: task.GetId()}); err != nil {
					if status.Code(err) == codes.FailedPrecondition {
						a.logger.Warn("Task is no longer in progress, stopping work on it", "task_id", task.GetId())
						revoked.Store(true)
						cancel()
						return
					}

					a.logger.Error("Failed to update task heartbeat", "err", err)
				}
			case <-done:
				return
			case <-ctx.Done():
				return
			}
		}
	}()

	labels, taskErr = a.dispatchTask(taskCtx, task)
}

// dispatchTask dispatches a task for execution, either by a central
// handler or if that does not exist by the task handler provided by a stack
// provider.
func (a *Agent) dispatchTask(ctx context.Context, cmd *agentv1.Task) (map[string]string, error) {
	switch cmd.GetPayload().(type) {
	case *agentv1.Task_Nop:
		a.logger.Info("Received no-op task")
		return nil, nil
	default:
		a.mu.Lock()
		var stackCfg *agentv1.StackConfig
		stackCfg = a.stackCfg
		a.mu.Unlock()

		labels, err := a.taskHandler.Handle(ctx, cmd, stackCfg)
		if err != nil {
			a.logger.Info("Failed to process task", "err", err)
		}

		return labels, err
	}
}

func (a *Agent) nextBackoff() time.Duration {
	return cmp.Or(a.metricsBackoff, a.cfg.SendInterval)
}

func (a *Agent) resetBackoff() {
	a.metricsBackoff = 0
}

func (a *Agent) increaseBackoff() {
	if a.metricsBackoff == 0 {
		a.metricsBackoff = MinBackoff
	} else {
		a.metricsBackoff = time.Duration(math.Min(float64(a.metricsBackoff*2), float64(MaxBackoff)))
	}

	// Add jitter: +/- 10%
	jitter := float64(a.metricsBackoff) * 0.1 * (rand.Float64()*2 - 1) //nolint:gosec // Cryptographically secure random number not required here.
	a.metricsBackoff += time.Duration(jitter)
}

// registerNodes iterates through the metrics and attempts to register,
// concurrently, any unregistered node based on the incoming metrics. If any
// node registration fails, its metrics are not present in the returned slice.
func (a *Agent) registerNodes(ctx context.Context, inMetrics []Metrics) []Metrics {
	var wg sync.WaitGroup

	resultsC := make(chan Metrics)

	for _, metrics := range inMetrics {
		wg.Go(func() {
			a.mu.Lock()
			registeredNode, exists := a.registeredNodes[metrics.Node.CloudInstanceID]
			a.mu.Unlock()

			reregistering := registeredNode.ShouldReregister
			if !exists || reregistering {
				registeredNode, err := a.registerNode(ctx, metrics.Node)
				if err != nil {
					a.logger.Error("Error registering node", "cloud_instance_id", metrics.Node.CloudInstanceID, "err", err, "registering", reregistering)
					return
				}

				a.mu.Lock()
				// registeredNodes is not yet pruned of old entries.
				a.registeredNodes[metrics.Node.CloudInstanceID] = registeredNode
				a.mu.Unlock()
			}

			resultsC <- metrics
		})
	}

	go func() {
		wg.Wait()
		close(resultsC)
	}()

	outMetrics := make([]Metrics, 0, len(inMetrics))
	for metrics := range resultsC {
		outMetrics = append(outMetrics, metrics)
	}

	return outMetrics
}

func (a *Agent) registerNode(ctx context.Context, node types.Node) (types.RegisteredNode, error) {
	req, err := buildRegisterNodeRequest(a.cloudProvider, node)
	if err != nil {
		return types.RegisteredNode{}, fmt.Errorf("build register node request: %w", err)
	}

	const timeout = 3 * time.Second
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	resp, err := a.apiClient.RegisterNode(ctx, req)
	if err != nil {
		return types.RegisteredNode{}, fmt.Errorf("register node: %w", err)
	}

	if node.Role == types.NodeRoleAgent {
		if stackCfg := resp.GetStackConfig(); stackCfg != nil {
			a.mu.Lock()
			a.stackCfg = stackCfg
			a.mu.Unlock()
		} else {
			a.logger.Warn("No stack config received in agent registration response")
		}
	}

	return types.RegisteredNode{Node: node}, nil
}

func (a *Agent) invalidateNodeRegistrations() {
	a.mu.Lock()
	defer a.mu.Unlock()

	for k, v := range a.registeredNodes {
		v.ShouldReregister = true
		a.registeredNodes[k] = v
	}
}

// sendMetrics attempts to collect and send metrics for each node in the stack.
//
// TODO: buffer and retry on failure.
// TODO: consider if we should require metrics to register the node. We would
// have enough information from the GetNodes call to perform a minimal registration.
func (a *Agent) sendMetrics(ctx context.Context) {
	metrics, err := a.collector.CollectMetrics(ctx)
	if err != nil {
		a.logger.Error("Failed to collect metrics", "error", err)
		return
	}

	if len(metrics) == 0 {
		a.logger.Warn("CollectMetrics returned no metrics, skipping node registration")
		return
	}

	metrics = a.registerNodes(ctx, metrics)

	payload := MetricsPayload{
		AgentVersion: a.cfg.AgentVersion,
		Metrics:      metrics,
	}

	if a.cfg.DryRun {
		payloadJSON, _ := json.Marshal(payload)
		a.logger.Info("Dry-run: would send metrics", "payload", string(payloadJSON))
		return
	}

	if err := a.sendPostMetricsRequest(ctx, payload); err != nil {
		if errors.Is(err, ErrRetriable) {
			// We will try again next iteration.
			a.increaseBackoff()
			a.logger.Warn("Failed to send metrics, will retry", "error", err, "backoff", a.nextBackoff())
		} else {
			a.logger.Error("Error sending metrics", "error", err)
		}

		return
	}

	a.resetBackoff()
	a.logger.Debug("Metrics sent successfully")
}

func (a *Agent) sendPostMetricsRequest(ctx context.Context, payload MetricsPayload) error {
	req, err := buildPostMetricsRequest(a.cloudProvider, payload)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}

	const timeout = 3 * time.Second
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if _, err := a.apiClient.PostNodeMetrics(ctx, req); err != nil {
		if s, ok := status.FromError(err); ok && isRetriableError(s) {
			return fmt.Errorf("post metrics: %w: %w", ErrRetriable, err)
		}

		return fmt.Errorf("post metrics: %w", err)
	}

	return nil
}

func isRetriableError(s *status.Status) bool {
	return s.Code() == codes.Unavailable || s.Code() == codes.DeadlineExceeded
}
