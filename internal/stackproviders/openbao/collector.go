// SPDX-License-Identifier: MPL-2.0

package openbao

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/keepsmith/agent/internal/stackproviders/openbao/httpclient"
	openbaotypes "github.com/keepsmith/agent/internal/stackproviders/openbao/types"
	"github.com/keepsmith/agent/internal/types"
)

// Collector collects stack-specific metrics.
type Collector struct {
	cloudProvider types.CloudProvider
	httpClient    openbaotypes.OpenBaoHTTPClient
	authenticator openbaotypes.Authenticator
	cfg           openbaotypes.Config
	logger        *slog.Logger
}

// Metrics contain the raw data required to build OpenBao stack metrics.
type Metrics struct {
	RaftState       types.Result[httpclient.RaftStateResponse]
	HealthResponses map[string]types.Result[httpclient.HealthResponse]
}

// NewCollector builds a new [*Collector].
func NewCollector(
	cloudProvider types.CloudProvider,
	httpClient openbaotypes.OpenBaoHTTPClient,
	authenticator openbaotypes.Authenticator,
	cfg openbaotypes.Config,
	logger *slog.Logger,
) *Collector {
	return &Collector{
		cloudProvider: cloudProvider,
		httpClient:    httpClient,
		authenticator: authenticator,
		cfg:           cfg,
		logger:        logger,
	}
}

// CollectMetrics collects per-node OpenBao and cluster-wide stack metrics.
func (c *Collector) CollectMetrics(ctx context.Context) (Metrics, error) {
	type (
		healthResult    = types.Result[httpclient.HealthResponse]
		raftStateResult = types.Result[httpclient.RaftStateResponse]

		nodeHealth struct {
			CloudInstanceID string
			Health          healthResult
		}

		results struct {
			NodeHealth *nodeHealth
			RaftState  *raftStateResult
		}
	)

	nodes, err := c.cloudProvider.GetNodes(ctx, c.cfg.StackID)
	if err != nil {
		return Metrics{}, fmt.Errorf("get nodes: %w", err)
	}

	nodes = slices.DeleteFunc(nodes, func(n types.Node) bool {
		return n.Role != types.NodeRoleStack
	})

	ctx, cancel := context.WithTimeout(ctx, c.cfg.CollectMetricsTimeout+250*time.Millisecond)
	defer cancel()

	var wg sync.WaitGroup
	metrics := Metrics{HealthResponses: make(map[string]types.Result[httpclient.HealthResponse])}
	resultsC := make(chan results)

	for _, node := range nodes {
		wg.Go(func() {
			logErr := func(err error) {
				c.logger.Error("Error collecting stack metrics for node", "cloud_instance_id", node.CloudInstanceID, "err", err)
				resultsC <- results{NodeHealth: new(nodeHealth{CloudInstanceID: node.CloudInstanceID, Health: healthResult{Err: err}})}
			}

			reqCtx, reqCancel := context.WithTimeout(ctx, c.cfg.CollectMetricsTimeout)
			defer reqCancel()

			health, err := httpclient.GetHealth(
				reqCtx,
				fmt.Sprintf("https://%s:%d", node.Hostname, APIPort),
				c.httpClient,
			)
			if err != nil {
				logErr(err)
				return
			}

			resultsC <- results{NodeHealth: new(nodeHealth{CloudInstanceID: node.CloudInstanceID, Health: healthResult{V: health}})}
		})
	}

	wg.Go(func() {
		reqCtx, reqCancel := context.WithTimeout(ctx, c.cfg.CollectMetricsTimeout)
		defer reqCancel()

		token, err := c.authenticator.Authenticate(reqCtx, openbaotypes.AuthenticatorRoleClusterOperator, openbaotypes.AuthenticatorMountClusterOperator)
		if err != nil {
			c.logger.Error("Unable to authenticate with OpenBao server", "err", err)
			resultsC <- results{RaftState: new(raftStateResult{Err: err})}
			return
		}

		raftState, err := httpclient.GetRaftState(
			reqCtx,
			c.cfg.ClusterURL,
			token,
			c.httpClient,
		)
		if err != nil {
			c.logger.Error("Error getting OpenBao raft state", "err", err)
			resultsC <- results{RaftState: new(raftStateResult{Err: err})}
			return
		}

		resultsC <- results{RaftState: new(raftStateResult{V: raftState})}
	})

	go func() {
		wg.Wait()
		close(resultsC)
	}()

	for result := range resultsC {
		switch {
		case result.NodeHealth != nil:
			nodeHealth := *result.NodeHealth
			metrics.HealthResponses[nodeHealth.CloudInstanceID] = nodeHealth.Health
		case result.RaftState != nil:
			metrics.RaftState = *result.RaftState
		}
	}

	return metrics, nil
}
