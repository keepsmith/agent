// Package agent implements a node agent for reporting metrics and application data, and managing deployed stacks.
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/stackforger/agent/internal/types"
)

// Agent is a node agent.
type Agent struct {
	actionReceiver types.ActionReceiver
	actionHandler  types.ActionHandler
	collector      MetricsCollector
	client         *Client
	config         Config
	logger         *slog.Logger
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
func New(actionReceiver types.ActionReceiver, actionHandler types.ActionHandler, cfg Config, logger *slog.Logger, opts ...Option) *Agent {
	a := &Agent{
		actionReceiver: actionReceiver,
		actionHandler:  actionHandler,
		config:         cfg,
		collector:      NewCollector(cfg.CloudProvider, cfg.CloudRegion),
		client:         NewClient(cfg.ServerURL),
		logger:         logger,
	}
	for _, opt := range opts {
		opt(a)
	}
	return a
}

// Run runs the agent until the context terminates.
func (a *Agent) Run(ctx context.Context) error {
	a.logger.Info("Starting agent", "server_url", a.config.ServerURL, "stack_id", a.config.StackID, "interval", a.config.SendInterval)

	// spawn actions handler
	go a.handleActions(ctx)

	nodeInfo, err := a.collector.CollectNodeInfo(ctx)
	if err != nil {
		return fmt.Errorf("collect node info: %w", err)
	}
	a.logger.Info("Collected node info", "hostname", nodeInfo.Hostname, "private_ipv4", nodeInfo.PrivateIPv4, "cloud_instance_id", nodeInfo.CloudInstanceID)

	a.sendMetrics(ctx, nodeInfo)

	timer := time.NewTimer(a.nextDelay())
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			a.logger.Info("Shutting down agent")
			return ctx.Err()
		case <-timer.C:
			a.sendMetrics(ctx, nodeInfo)
			timer.Reset(a.nextDelay())
		}
	}
}

func (a *Agent) nextDelay() time.Duration {
	if backoff := a.client.GetBackoffDelay(); backoff > 0 {
		return backoff
	}
	return a.config.SendInterval
}

func (a *Agent) sendMetrics(ctx context.Context, nodeInfo NodeInfo) {
	metrics, err := a.collector.CollectMetrics(ctx)
	if err != nil {
		a.logger.Error("Failed to collect metrics", "error", err)
		return
	}

	payload := MetricsPayload{
		StackID:      a.config.StackID,
		AgentVersion: a.config.AgentVersion,
		Node:         nodeInfo,
		Metrics:      []Metrics{metrics},
	}

	if a.config.DryRun {
		payloadJSON, _ := json.Marshal(payload)
		a.logger.Info("Dry-run: would send metrics",
			"url", a.client.MetricsURL(),
			"payload", string(payloadJSON),
		)
		return
	}

	if err := a.client.SendMetrics(ctx, payload); err != nil {
		a.logger.Warn("Failed to send metrics, will retry", "error", err, "backoff", a.client.GetBackoffDelay())
		return
	}

	a.logger.Debug("Metrics sent successfully", "cpu_percent", metrics.CPUPercent, "memory_used", metrics.MemoryUsedBytes)
}

func (a *Agent) handleActions(ctx context.Context) {
	defer a.logger.Info("Exiting actions handler")

	for action, err := range a.actionReceiver.Actions(ctx) {
		if err != nil {
			a.logger.Error("Error receiving action", "err", err)
			// TODO: error handling
			continue
		}

		a.logger.Info("Received action to process", "id", action.ID(), "type", action.Type())

		if err = a.actionHandler.Handle(ctx, action); err != nil {
			a.logger.Error("Error handling action", "err", err)
		}

		action.Done(ctx, true)
	}
}
