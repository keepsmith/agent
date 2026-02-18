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

	"github.com/stackforger/agent/internal/buildinfo"
	agentv1 "github.com/stackforger/agent/internal/generated/grpc/agent/v1"
	"github.com/stackforger/agent/internal/types"
)

// Agent is a node agent.
type Agent struct {
	cloudProvider  types.CloudProvider
	stackProvider  types.StackProvider
	actionConsumer types.ActionConsumer
	actionHandler  types.ActionHandler
	actionEnqueuer types.ActionEnqueuer
	collector      MetricsCollector
	apiClient      types.APIClient
	cfg            Config
	logger         *slog.Logger

	// mutable state
	mu             sync.Mutex
	metricsBackoff time.Duration
	nodeCfg        types.NodeConfig // requires mutex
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
	cfg Config,
	logger *slog.Logger,
	opts ...Option,
) *Agent {
	a := &Agent{
		cloudProvider:  cloudProvider,
		stackProvider:  stackProvider,
		actionConsumer: cloudProvider.GetActionConsumer(),
		actionHandler:  stackProvider.GetActionHandler(),
		actionEnqueuer: cloudProvider.GetActionEnqueuer(),
		collector:      NewCollector(cloudProvider, stackProvider),
		apiClient:      apiClient,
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

	claimActionTriggerTicker := time.NewTicker(cmp.Or(a.cfg.PollActionTriggersInterval, DefaultPollActionTriggersInterval))
	defer registerNodeTicker.Stop()

	checkStackReadyTicker := time.NewTicker(cmp.Or(a.cfg.CheckStackReadyInterval, DefaultCheckStackReadyInterval))
	defer checkStackReadyTicker.Stop()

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
		case <-claimActionTriggerTicker.C:
			if err := a.claimActionTrigger(ctx); err != nil {
				a.logger.Error("Failed to claim action trigger", "err", err)
			}
		case <-checkStackReadyTicker.C:
			if ready, err := a.stackProvider.IsReady(ctx); err != nil {
				a.logger.Error("Failed to check stack ready", "err", err)
			} else if ready {
				a.logger.Info("Stack is ready. Starting actions consumer")
				checkStackReadyTicker.Stop()
				go a.handleActions(ctx)

				// TODO: should handleActions be refactored to be called from run?
				go func() {
					if runErr := a.stackProvider.Run(ctx); runErr != nil && !errors.Is(runErr, context.Canceled) {
						a.logger.Error("StackProvider.Run returned an error", "err", err)
					}
				}()
			}
		}
	}
}

func (a *Agent) registerNode(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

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

func (a *Agent) claimActionTrigger(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	resp, err := a.apiClient.ClaimActionTrigger(ctx, buildClaimActionTriggerRequest(a.cloudProvider))
	if err != nil {
		return fmt.Errorf("claim action trigger: %w", err)
	}
	if resp.GetActionTrigger() == nil {
		return nil
	}

	actionTrigger := resp.GetActionTrigger()
	actionType := types.ActionType(actionTrigger.GetActionType())

	if enqueueErr := a.actionEnqueuer.EnqueueAction(ctx, actionType, actionTrigger.GetBody()); enqueueErr != nil {
		if _, err = a.apiClient.UnclaimActionTrigger(ctx, buildUnclaimActionTriggerRequest(a.cloudProvider, actionTrigger.GetId(), enqueueErr)); err != nil {
			a.logger.Error("Failed to unclaim action trigger", "err", err)
		}
		return fmt.Errorf("enqueue action: %w", enqueueErr)
	}

	a.logger.Info("Enqueued action trigger", "type", actionTrigger.GetActionType())

	if _, err = a.apiClient.UnclaimActionTrigger(ctx, buildUnclaimActionTriggerRequest(a.cloudProvider, actionTrigger.GetId(), nil)); err != nil {
		return fmt.Errorf("unclaim action: %w", err)
	}

	return nil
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
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	metrics, err := a.collector.CollectMetrics(ctx)
	if err != nil {
		a.logger.Error("Failed to collect metrics", "error", err)
		return
	}

	payload := MetricsPayload{
		StackID:      a.cfg.StackID.String(),
		AgentVersion: a.cfg.AgentVersion,
		Metrics:      []Metrics{metrics},
	}

	if a.cfg.DryRun {
		payloadJSON, _ := json.Marshal(payload)
		a.logger.Info("Dry-run: would send metrics", "payload", string(payloadJSON))
		return
	}

	if err := a.sendPostMetricsRequest(ctx, payload); err != nil {
		if errors.Is(err, ErrRetriable) {
			a.increaseBackoff()
			a.logger.Warn("Failed to send metrics, will retry", "error", err, "backoff", a.nextBackoff())
		} else {
			a.logger.Error("Error sending metrics", "error", err)
		}
		return
	}

	a.resetBackoff()
	a.logger.Debug("Metrics sent successfully", "cpu_percent", metrics.CPUPercent, "memory_used", metrics.MemoryUsedBytes)
}

func (a *Agent) sendPostMetricsRequest(ctx context.Context, payload MetricsPayload) error {
	req, err := buildPostMetricsRequest(a.cloudProvider, payload)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}

	if _, err := a.apiClient.PostMetrics(ctx, req); err != nil {
		return fmt.Errorf("post metrics: %w", err)
	}

	return nil
}

func (a *Agent) handleActions(ctx context.Context) {
	defer a.logger.Info("Exiting actions handler")

	recordOutcome := func(act types.Action, labels map[string]any, actionErr error) {
		req, err := buildRecordActionOutcomeRequest(a.cloudProvider, act.ID(), act.Type(), labels, actionErr)
		if err != nil {
			a.logger.Error("Error marshalling record action outcome request", "err", err)
			return
		}
		if _, err := a.apiClient.RecordActionOutcome(ctx, req); err != nil {
			a.logger.Error("Error recording action outcome", "err", err)
		}
	}

	for act, err := range a.actionConsumer.Actions(ctx) {
		if err != nil {
			if errors.Is(err, context.Canceled) {
				break
			}
			a.logger.Error("Error consuming action", "err", err)
			continue
		}

		a.logger.Info("Consumed action to process", "id", act.ID(), "type", act.Type())

		var nodeCfg types.NodeConfig
		a.mu.Lock()
		nodeCfg = a.nodeCfg
		a.mu.Unlock()

		labels, err := a.actionHandler.Handle(ctx, nodeCfg, act)
		if err != nil {
			a.logger.Error("Error handling action", "err", err)
			recordOutcome(act, labels, err)
			act.Done(ctx, false)

			continue
		}

		recordOutcome(act, labels, nil)
		act.Done(ctx, true)
	}
}
