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
	cloudProvider  types.CloudProvider
	stackProvider  types.StackProvider
	commandHandler types.CommandHandler
	collector      MetricsCollector
	apiClient      types.APIClient
	commandFunc    types.CommandFunc
	cfg            Config
	logger         *slog.Logger

	// mutable state
	mu              sync.Mutex
	metricsBackoff  time.Duration
	metricsToSend   []Metrics
	nodeCfg         types.NodeConfig // requires mutex
	handlingCommand bool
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
		cloudProvider:  cloudProvider,
		stackProvider:  stackProvider,
		commandHandler: stackProvider.GetCommandHandler(),
		collector:      NewCollector(cloudProvider, stackProvider),
		apiClient:      apiClient,
		commandFunc:    commandFunc,
		cfg:            cfg,
		logger:         logger,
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
	a.logger.Info("Starting agent", "stack_id", a.cfg.StackID, "interval", a.cfg.SendInterval, "version", buildinfo.String())

	completeUpgradeIfPending(ctx, a.apiClient, a.logger)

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

	pollCommandTicker := time.NewTicker(cmp.Or(a.cfg.PollCommandInterval, DefaultPollCommandInterval))
	defer registerNodeTicker.Stop()

	var stackReady bool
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
				stackReady = true
				checkStackReadyTicker.Stop()

				go func() {
					if runErr := a.stackProvider.Run(ctx); runErr != nil && !errors.Is(runErr, context.Canceled) {
						a.logger.Error("StackProvider.Run returned an error", "err", err)
					}
				}()
			}
		case <-pollCommandTicker.C:
			if !stackReady {
				continue
			}

			if err := a.pollCommand(ctx); err != nil {
				a.logger.Error("Failed to poll command", "err", err)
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

func (a *Agent) pollCommand(ctx context.Context) error {
	// Commands run in a separate goroutine because they can be arbitarily long,
	// and we don't want to block the main for/select loop because that would
	// impact e.g. sending metrics. However, we also don't want to run two
	// commands concurrently, as this could also lead to unexpected results. This
	// is a bit messy, it might be worth separating command polling into its own
	// separate for/select loop.
	a.mu.Lock()
	if a.handlingCommand {
		a.mu.Unlock()
		return nil
	}
	a.mu.Unlock()

	resp, err := a.apiClient.PollCommand(ctx, &agentv1.PollCommandRequest{
		NodeIdentity: &sharedv1.NodeIdentity{
			CloudProvider:   buildCloudProvider(a.cloudProvider.Name()),
			CloudInstanceId: a.cloudProvider.GetInstanceID(),
		},
	})
	if err != nil {
		return fmt.Errorf("poll command: %w", err)
	}
	if resp.GetCommand() == nil {
		return nil
	}

	a.mu.Lock()
	a.handlingCommand = true
	a.mu.Unlock()

	go a.handleCommand(ctx, resp.GetCommand())

	return nil
}

const dispatchCommandTimeout = 10 * time.Minute

func (a *Agent) handleCommand(ctx context.Context, cmd *agentv1.Command) {
	defer func() {
		a.mu.Lock()
		a.handlingCommand = false
		a.mu.Unlock()
	}()

	cmdCtx, cancel := context.WithTimeout(ctx, dispatchCommandTimeout)
	defer cancel()

	done := make(chan struct{})
	defer close(done)

	// output of the command:
	var labels map[string]string
	var cmdErr error

	defer func() {
		var errPtr *string
		if cmdErr != nil {
			errPtr = new(cmdErr.Error())
		}

		if _, err := a.apiClient.CompleteCommand(context.WithoutCancel(ctx), &agentv1.CompleteCommandRequest{
			CommandId: cmd.GetId(),
			Labels:    labels,
			Error:     errPtr,
		}); err != nil {
			a.logger.Error("Error marking command as completed", "err", err)
		}
	}()

	go func() {
		ticker := time.NewTicker(10 * time.Second)
		for {
			select {
			case <-ticker.C:
				if _, err := a.apiClient.Heartbeat(ctx, &agentv1.HeartbeatRequest{CommandId: cmd.GetId()}); err != nil {
					a.logger.Error("Failed to update command heartbeat", "err", err)
				}
			case <-done:
				return
			case <-ctx.Done():
				return
			}
		}
	}()

	labels, cmdErr = a.dispatchCommand(cmdCtx, cmd)
}

// dispatchCommand dispatches a command for execution, either by a central
// handler or if that does not exist by the command handler provided by a stack
// provider.
func (a *Agent) dispatchCommand(ctx context.Context, cmd *agentv1.Command) (labels map[string]string, err error) {
	switch c := cmd.GetPayload().(type) {
	case *agentv1.Command_Nop:
		a.logger.Info("Received no-op command")
	case *agentv1.Command_UpgradeAgent:
		a.logger.Info("Received upgrade agent command")
		// NOTE: if the upgrade is successful, [syscall.Exec] replaces the current
		// binary which means the defer functions, and especially CompleteCommand,
		// will never be called. Instead, this will be handled in
		// [completeUpgradeIfPending].
		if err := upgradeAgent(ctx, c.UpgradeAgent.GetDownloadUrl(), cmd.GetId(), a.commandFunc, a.logger); err != nil {
			a.logger.Info("Error upgrading agent", "err", err)
			return nil, err
		}
	default:
		a.mu.Lock()
		var nodeCfg types.NodeConfig
		nodeCfg = a.nodeCfg
		a.mu.Unlock()

		if labels, err := a.commandHandler.Handle(ctx, cmd, nodeCfg); err != nil {
			a.logger.Info("Failed to process command", "err", err)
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
		StackID:      a.cfg.StackID.String(),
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
