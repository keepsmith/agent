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

	"github.com/stackforger/agent/internal/types"
)

// Agent is a node agent.
type Agent struct {
	actionReceiver types.ActionReceiver
	actionHandler  types.ActionHandler
	collector      MetricsCollector
	client         *APIClient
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
	grpcClient types.GRPCClient,
	cloudProvider types.CloudProvider,
	stackProvider types.StackProvider,
	cfg Config,
	logger *slog.Logger,
	opts ...Option,
) *Agent {
	a := &Agent{
		actionReceiver: cloudProvider.GetActionReceiver(),
		actionHandler:  stackProvider.GetActionHandler(),
		collector:      NewCollector(cloudProvider),
		client:         NewAPIClient(grpcClient, cloudProvider, cfg),
		cfg:            cfg,
		logger:         logger,
	}
	for _, opt := range opts {
		opt(a)
	}
	return a
}

// Run runs the agent until the context terminates.
func (a *Agent) Run(ctx context.Context) error {
	a.logger.Info("Starting agent", "stack_id", a.cfg.StackID, "interval", a.cfg.SendInterval)

	// Register the node with the collected node info.
	// If this fails, it is intentionally a fatal error.
	if err := a.registerNode(ctx); err != nil {
		return fmt.Errorf("get node config: %w", err)
	}

	// spawn actions handler
	go a.handleActions(ctx)

	// try to send metrics immediately
	a.sendMetrics(ctx)

	metricsTimer := time.NewTimer(a.nextBackoff())
	defer metricsTimer.Stop()

	registerNodeTimer := time.NewTimer(cmp.Or(a.cfg.UpdateNodeConfigInterval, DefaultUpdateNodeConfigInterval))
	defer registerNodeTimer.Stop()

	for {
		select {
		case <-ctx.Done():
			a.logger.Info("Shutting down agent")
			return ctx.Err()
		case <-metricsTimer.C:
			a.sendMetrics(ctx)
			metricsTimer.Reset(a.nextBackoff())
		case <-registerNodeTimer.C:
			if err := a.registerNode(ctx); err != nil {
				a.logger.Error("Failed to register node", "err", err)
			}
		}
	}
}

func (a *Agent) registerNode(ctx context.Context) error {
	nodeInfo, err := a.collector.CollectNodeInfo(ctx)
	if err != nil {
		return fmt.Errorf("collect node info: %w", err)
	}

	nodeCfg, err := a.client.RegisterNode(ctx, nodeInfo)
	if err != nil {
		return fmt.Errorf("get node config: %w", err)
	}

	a.nodeCfg = nodeCfg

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

	if err := a.client.PostMetrics(ctx, payload); err != nil {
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

func (a *Agent) handleActions(ctx context.Context) {
	defer a.logger.Info("Exiting actions handler")

	recordOutcome := func(act types.Action, labels map[string]any, actionErr error) {
		if err := a.client.RecordActionOutcome(ctx, act.ID(), act.Type(), labels, actionErr); err != nil {
			a.logger.Error("Error recording action outcome", "err", err)
		}
	}

	for act, err := range a.actionReceiver.Actions(ctx) {
		if err != nil {
			a.logger.Error("Error receiving action", "err", err)
			continue
		}

		a.logger.Info("Received action to process", "id", act.ID(), "type", act.Type())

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
