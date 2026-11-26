// SPDX-License-Identifier: MPL-2.0

//go:build openbao

package main

import (
	"cmp"
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"time"

	"google.golang.org/grpc"

	"github.com/keepsmith/agent/internal/mtlsclient"
	"github.com/keepsmith/agent/internal/stackproviders/openbao"
	openbaotypes "github.com/keepsmith/agent/internal/stackproviders/openbao/types"
	"github.com/keepsmith/agent/internal/types"
)

func buildStackProvider(
	ctx context.Context,
	stackID string,
	cloudProvider types.CloudProvider,
	apiConn *grpc.ClientConn,
	mtlsClientCert tls.Certificate,
	logger *slog.Logger,
) (types.StackProvider, error) {
	clusterURL := os.Getenv("KEEPSMITH_OPENBAO_CLUSTER_URL")
	if clusterURL == "" {
		return nil, fmt.Errorf("missing KEEPSMITH_OPENBAO_CLUSTER_URL")
	}

	caCertParameterName := os.Getenv("KEEPSMITH_OPENBAO_CA_CERT_PARAMETER_NAME")
	if caCertParameterName == "" {
		return nil, fmt.Errorf("missing KEEPSMITH_OPENBAO_CA_CERT_PARAMETER_NAME")
	}

	nodectlPortVal := os.Getenv("KEEPSMITH_OPENBAO_NODECTL_PORT")
	if nodectlPortVal == "" {
		return nil, fmt.Errorf("missing KEEPSMITH_OPENBAO_NODECTL_PORT")
	}
	nodectlPort, err := strconv.Atoi(nodectlPortVal)
	if err != nil {
		return nil, fmt.Errorf("parse KEEPSMITH_OPENBAO_NODECTL_PORT: %w", err)
	}

	nodectlServerCACertPath := os.Getenv("KEEPSMITH_OPENBAO_NODECTL_SERVER_CA_CERT_PATH")
	if nodectlServerCACertPath == "" {
		return nil, fmt.Errorf("missing KEEPSMITH_OPENBAO_NODECTL_SERVER_CA_CERT_PATH")
	}

	nodectlServerName := os.Getenv("KEEPSMITH_OPENBAO_NODECTL_SERVER_NAME")
	if nodectlServerName == "" {
		return nil, fmt.Errorf("missing KEEPSMITH_OPENBAO_NODECTL_SERVER_NAME")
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
		ctx,
		openbaotypes.Config{
			StackID:                 stackID,
			ClusterURL:              clusterURL,
			CACertParameterName:     caCertParameterName,
			NodectlPort:             nodectlPort,
			NodectlServerCACertPath: nodectlServerCACertPath,
			NodectlServerName:       nodectlServerName,
			CollectMetricsInterval:  collectMetricsInterval,
			CollectMetricsTimeout:   collectMetricsTimeout,
		},
		cloudProvider,
		apiConn,
		mtlsClientCert,
		logger,
	)
}

func buildRemoteNodeExporterHTTPClient(mtlsClientCert tls.Certificate) (types.HTTPClient, error) {
	caCertPath := os.Getenv("KEEPSMITH_OPENBAO_NODE_EXPORTER_SERVER_CA_CERT_PATH")
	if caCertPath == "" {
		return nil, fmt.Errorf("missing KEEPSMITH_OPENBAO_NODE_EXPORTER_SERVER_CA_CERT_PATH")
	}

	serverName := os.Getenv("KEEPSMITH_OPENBAO_NODE_EXPORTER_SERVER_NAME")
	if serverName == "" {
		return nil, fmt.Errorf("missing KEEPSMITH_OPENBAO_NODE_EXPORTER_SERVER_NAME")
	}

	return mtlsclient.NewHTTPClient(mtlsclient.HTTPClientParams{
		CACertPath:     caCertPath,
		ServerName:     serverName,
		MTLSClientCert: mtlsClientCert,
	})
}
