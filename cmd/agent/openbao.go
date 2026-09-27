//go:build openbao

package main

import (
	"cmp"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"time"

	"google.golang.org/grpc"

	"github.com/keepsmith/agent/internal/stackproviders/openbao"
	openbaotypes "github.com/keepsmith/agent/internal/stackproviders/openbao/types"
	"github.com/keepsmith/agent/internal/types"
)

func buildStackProvider(
	stackID string,
	cloudProvider types.CloudProvider,
	apiConn *grpc.ClientConn,
	logger *slog.Logger,
) (types.StackProvider, error) {
	clusterURL := os.Getenv("KEEPSMITH_OPENBAO_CLUSTER_URL")
	if clusterURL == "" {
		return nil, fmt.Errorf("missing KEEPSMITH_OPENBAO_CLUSTER_URL")
	}

	caCertPath := os.Getenv("KEEPSMITH_OPENBAO_CACERT")
	if caCertPath == "" {
		return nil, fmt.Errorf("missing KEEPSMITH_OPENBAO_CACERT")
	}

	nodectlPortVal := os.Getenv("KEEPSMITH_OPENBAO_NODECTL_PORT")
	if nodectlPortVal == "" {
		return nil, fmt.Errorf("missing KEEPSMITH_OPENBAO_NODECTL_PORT")
	}
	nodectlPort, err := strconv.Atoi(nodectlPortVal)
	if err != nil {
		return nil, fmt.Errorf("parse KEEPSMITH_OPENBAO_NODECTL_PORT: %w", err)
	}

	collectMetricsInterval, err := time.ParseDuration(cmp.Or(os.Getenv("KEEPSMITH_OPENBAO_COLLECT_METRICS_INTERVAL"), "15s"))
	if err != nil {
		return nil, fmt.Errorf("unable to parse KEEPSMITH_OPENBAO_COLLECT_METRICS_INTERVAL: %w", err)
	}

	collectMetricsTimeout, err := time.ParseDuration(cmp.Or(os.Getenv("KEEPSMITH_OPENBAO_COLLECT_METRICS_TIMEOUT"), "5s"))
	if err != nil {
		return nil, fmt.Errorf("unable to parse KEEPSMITH_OPENBAO_COLLECT_METRICS_TIMEOUT: %w", err)
	}

	return openbao.NewProvider(
		openbaotypes.Config{
			StackID:                stackID,
			ClusterURL:             clusterURL,
			CACertPath:             caCertPath,
			NodectlPort:            nodectlPort,
			CollectMetricsInterval: collectMetricsInterval,
			CollectMetricsTimeout:  collectMetricsTimeout,
		},
		cloudProvider,
		apiConn,
		logger,
	)
}
