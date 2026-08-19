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

	"github.com/stackforger/agent/internal/buildinfo"
	agentv1 "github.com/stackforger/agent/internal/generated/grpc/agent/v1"
	sharedv1 "github.com/stackforger/agent/internal/generated/grpc/shared/v1"
	"github.com/stackforger/agent/internal/types"
)

// Agent is a node agent.
type Agent struct {
	cloudProvider types.CloudProvider
	stackProvider types.StackProvider
	taskHandler   types.TaskHandler
	collector     MetricsCollector
	apiClient     types.APIClient
	commandFunc   types.CommandFunc
	cfg           Config
	logger        *slog.Logger

	// mutable state
	mu             sync.Mutex
	metricsBackoff time.Duration
	metricsToSend  []Metrics
	nodeCfg        types.NodeConfig // requires mutex
	handlingTask   bool
}

// Option configures an Agent.
type Option func(*Agent)

// WithCollector sets a custom MetricsCollector (for testing).
func WithCollector(c MetricsCollector) Option {
	return func(a *Agent) {
		a.collector = c
	}
}

// New creates a new agent.
func New(
	apiClient types.APIClient,
	cloudProvider types.CloudProvider,
	stackProvider types.StackProvider,
	commandFunc types.CommandFunc,
	cfg Config,
	logger *slog.Logger,
	opts ...Option,
) *Agent {
	a := &Agent{
		cloudProvider: cloudProvider,
		stackProvider: stackProvider,
		taskHandler:   stackProvider.GetTaskHandler(),
		collector:     NewCollector(cloudProvider, stackProvider),
		apiClient:     apiClient,
		commandFunc:   commandFunc,
		cfg:           cfg,
		logger:        logger,
	}
	for _, opt := range opts {
		opt(a)
	}
	return a
}

// ErrRetriable is an error that can (and should) be retried.
var ErrRetriable = errors.New("retriable")

// Run runs the agent until the context terminates.
func (a *Agent) Run(ctx context.Context) error {
	a.logger.Info("Starting agent", "send_interval", a.cfg.SendInterval, "version", buildinfo.String())

	// Register the node with the collected node info.
	// If this fails, it is intentionally a fatal error.
	if err := a.registerNode(ctx); err != nil {
		return fmt.Errorf("register node: %w", err)
	}

	// try to send metrics immediately
	a.sendMetrics(ctx)

	metricsTimer := time.NewTimer(a.nextBackoff())
	defer metricsTimer.Stop()

	registerNodeTicker := time.NewTimer(cmp.Or(a.cfg.UpdateNodeConfigInterval, DefaultUpdateNodeConfigInterval))
	defer registerNodeTicker.Stop()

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
		case <-registerNodeTicker.C:
			if err := a.registerNode(ctx); err != nil {
				a.logger.Error("Failed to register node", "err", err)
			}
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

func (a *Agent) registerNode(ctx context.Context) error {
	nodeInfo, err := a.collector.CollectNodeInfo(ctx)
	if err != nil {
		return fmt.Errorf("collect node info: %w", err)
	}

	resp, err := a.apiClient.RegisterNode(ctx, buildRegisterNodeRequest(a.cloudProvider, nodeInfo))
	if err != nil {
		return fmt.Errorf("register node: %w", err)
	}

	var nodeCfg types.NodeConfig
	switch stackCfg := resp.GetNodeConfig().GetStackConfig().(type) {
	case *agentv1.NodeConfig_Openbao:
		nodeCfg = types.NodeConfig{StackConfig: stackCfg.Openbao}
	default:
		return fmt.Errorf("unknown stack config type")
	}

	a.mu.Lock()
	a.nodeCfg = nodeCfg
	a.mu.Unlock()

	return nil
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
		NodeIdentity: &sharedv1.NodeIdentity{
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
func (a *Agent) dispatchTask(ctx context.Context, cmd *agentv1.Task) (labels map[string]string, err error) {
	switch cmd.GetPayload().(type) {
	case *agentv1.Task_Nop:
		a.logger.Info("Received no-op task")
	default:
		a.mu.Lock()
		var nodeCfg types.NodeConfig
		nodeCfg = a.nodeCfg
		a.mu.Unlock()

		if labels, err := a.taskHandler.Handle(ctx, cmd, nodeCfg); err != nil {
			a.logger.Info("Failed to process task", "err", err)
			return labels, err
		}
	}

	return nil, nil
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

// sendMetrics attempts to send metrics, and updates internal state holding the
// next retry interval if it fails for a retriable reason.
func (a *Agent) sendMetrics(ctx context.Context) {
	metrics, err := a.collector.CollectMetrics(ctx)
	if err != nil {
		a.logger.Error("Failed to collect metrics", "error", err)
		return
	}

	a.metricsToSend = append(a.metricsToSend, metrics)

	const maxBufferedMetricsToSend = 240 // 240 * 15 seconds = 1 hour
	if len(a.metricsToSend) > maxBufferedMetricsToSend {
		a.metricsToSend = a.metricsToSend[len(a.metricsToSend)-maxBufferedMetricsToSend:]
	}

	payload := MetricsPayload{
		AgentVersion: a.cfg.AgentVersion,
		Metrics:      a.metricsToSend,
	}

	if a.cfg.DryRun {
		payloadJSON, _ := json.Marshal(payload)
		a.logger.Info("Dry-run: would send metrics", "payload", string(payloadJSON))
		a.metricsToSend = nil
		return
	}

	if err := a.sendPostMetricsRequest(ctx, payload); err != nil {
		if errors.Is(err, ErrRetriable) {
			// Do not clear metrics to send, we will try again next iteration.
			a.increaseBackoff()
			a.logger.Warn("Failed to send metrics, will retry", "error", err, "backoff", a.nextBackoff())
		} else {
			// The error is not retriable. Clear metrics.
			a.logger.Error("Error sending metrics", "error", err)
			a.metricsToSend = nil
		}

		return
	}

	a.metricsToSend = nil
	a.resetBackoff()
	a.logger.Debug("Metrics sent successfully", "cpu_percent", metrics.CPUPercent, "memory_used", metrics.MemoryUsedBytes)
}

func (a *Agent) sendPostMetricsRequest(ctx context.Context, payload MetricsPayload) error {
	req, err := buildPostMetricsRequest(a.cloudProvider, payload)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}

	if _, err := a.apiClient.PostMetrics(ctx, req); err != nil {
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
