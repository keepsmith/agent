// SPDX-License-Identifier: MPL-2.0

// Package main is the main package.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/keepsmith/agent/internal/agent"
	"github.com/keepsmith/agent/internal/buildinfo"
	agentv1 "github.com/keepsmith/agent/internal/generated/grpc/agent/v1"
	"github.com/keepsmith/agent/internal/types"
)

func main() {
	ctx := context.Background()

	if err := run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

//go:generate mise run generate
func run(ctx context.Context) error {
	stackID := os.Getenv("KEEPSMITH_STACK_ID")
	apiEndpoint := os.Getenv("KEEPSMITH_API_ENDPOINT")
	apiCACertPEM := os.Getenv("KEEPSMITH_API_CA_CERT_PEM")
	mtlsClientCertPEM := os.Getenv("KEEPSMITH_MTLS_CLIENT_CERT_PEM")
	interval := envDurationOrDefault("KEEPSMITH_INTERVAL", agent.DefaultSendInterval)
	collectMetricsTimeout := envDurationOrDefault("KEEPSMITH_COLLECT_METRICS_TIMEOUT", agent.DefaultCollectMetricsTimeout)
	debug := envBool("KEEPSMITH_DEBUG")
	dryRun := envBool("KEEPSMITH_DRY_RUN")

	if stackID == "" {
		return fmt.Errorf("missing KEEPSMITH_STACK_ID")
	}

	if !dryRun {
		if apiEndpoint == "" {
			return fmt.Errorf("missing KEEPSMITH_API_ENDPOINT")
		}
	}

	mtlsClientKeyPEM, err := resolveMTLSClientKeyPEM(ctx)
	if err != nil {
		return fmt.Errorf("resolve mTLS client key: %w", err)
	}

	if mtlsClientCertPEM == "" || mtlsClientKeyPEM == "" {
		return fmt.Errorf("TLS enabled but missing mTLS client cert and/or key")
	}

	mtlsClientCert, err := tls.X509KeyPair([]byte(mtlsClientCertPEM), []byte(mtlsClientKeyPEM))
	if err != nil {
		return fmt.Errorf("load mTLS client cert: %w", err)
	}

	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM, os.Interrupt)
	defer stop()

	logLevel := slog.LevelInfo
	if debug {
		logLevel = slog.LevelDebug
	}
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: logLevel}))

	// Install additional development-only tooling. Only enabled for development
	// builds.
	if err := maybeInstallDevelopmentExtras(ctx); err != nil {
		return fmt.Errorf("install development extras: %w", err)
	}

	apiConn, err := agent.NewAPIConn(agent.NewAPIConnParams{
		APICACertPEM:   apiCACertPEM,
		APIEndpoint:    apiEndpoint,
		MTLSClientCert: mtlsClientCert,
	}, logger)
	if err != nil {
		return fmt.Errorf("build API connection: %w", err)
	}
	defer apiConn.Close() //nolint:errcheck

	apiClient := struct {
		agentv1.MetricsServiceClient
		agentv1.NodeServiceClient
		agentv1.TaskServiceClient
	}{
		MetricsServiceClient: agentv1.NewMetricsServiceClient(apiConn),
		NodeServiceClient:    agentv1.NewNodeServiceClient(apiConn),
		TaskServiceClient:    agentv1.NewTaskServiceClient(apiConn),
	}

	localNodeExporterHTTPClient := &http.Client{}

	cloudProvider, err := buildCloudProvider(ctx, logger)
	if err != nil {
		return fmt.Errorf("build cloud provider: %w", err)
	}

	stackProvider, err := buildStackProvider(ctx, stackID, cloudProvider, apiConn, mtlsClientCert, logger)
	if errors.Is(err, types.ErrParameterNotFound) {
		logger.Info("Required parameter not yet available. This may be recoverable in a subsequent attempt", "detail", err)
		return err
	}
	if err != nil {
		return fmt.Errorf("build stack provider: %w", err)
	}

	remoteNodeExporterHTTPClient, err := buildRemoteNodeExporterHTTPClient(mtlsClientCert)
	if err != nil {
		return fmt.Errorf("build remote node_exporter HTTP client: %w", err)
	}

	cfg := agent.Config{
		StackID:               stackID,
		SendInterval:          interval,
		AgentVersion:          buildinfo.String(),
		DryRun:                dryRun,
		CollectMetricsTimeout: collectMetricsTimeout,
	}

	logger.Info("Starting agent", "send_interval", cfg.SendInterval, "version", buildinfo.String())

	a := agent.New(
		apiClient,
		agent.NodeExporterHTTPClients{
			Local:  localNodeExporterHTTPClient,
			Remote: remoteNodeExporterHTTPClient,
		},
		cloudProvider,
		stackProvider,
		cfg,
		logger,
	)
	return a.Run(ctx)
}

func envDurationOrDefault(key string, defaultVal time.Duration) time.Duration {
	if val := os.Getenv(key); val != "" {
		if d, err := time.ParseDuration(val); err == nil {
			return d
		}
	}

	return defaultVal
}

func envBool(key string) bool {
	if val := os.Getenv(key); val == "true" || val == "1" {
		return true
	}

	return false
}
