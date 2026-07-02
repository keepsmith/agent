// Package main is the main package.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/stackforger/agent/internal/agent"
	"github.com/stackforger/agent/internal/buildinfo"
	agentv1 "github.com/stackforger/agent/internal/generated/grpc/agent/v1"
)

func main() {
	ctx := context.Background()

	if err := run(ctx); err != nil && err != context.Canceled {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

//go:generate mise run generate
func run(ctx context.Context) error {
	apiEndpoint := os.Getenv("STACKFORGER_API_ENDPOINT")
	apiCACertPEM := os.Getenv("STACKFORGER_API_CA_CERT_PEM")
	apiMTLSClientCertPEM := os.Getenv("STACKFORGER_API_MTLS_CLIENT_CERT_PEM")
	interval := envDurationOrDefault("STACKFORGER_INTERVAL", agent.DefaultSendInterval)
	debug := envBool("STACKFORGER_DEBUG")
	dryRun := envBool("STACKFORGER_DRY_RUN")

	if !dryRun {
		if apiEndpoint == "" {
			return fmt.Errorf("missing STACKFORGER_API_ENDPOINT")
		}
	}

	apiMTLSClientKeyPEM, err := resolveMTLSClientKeyPEM(ctx)
	if err != nil {
		return fmt.Errorf("resolve mTLS client key: %w", err)
	}

	if apiMTLSClientCertPEM == "" || apiMTLSClientKeyPEM == "" {
		return fmt.Errorf("TLS enabled but missing mTLS client cert and/or key")
	}

	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM, os.Interrupt)
	defer stop()

	logLevel := slog.LevelInfo
	if debug {
		logLevel = slog.LevelDebug
	}
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: logLevel}))

	apiConn, err := agent.NewAPIConn(agent.NewAPIConnParams{
		APICACertPEM:         apiCACertPEM,
		APIEndpoint:          apiEndpoint,
		APIMTLSClientCertPEM: apiMTLSClientCertPEM,
		APIMTLSClientKeyPEM:  apiMTLSClientKeyPEM,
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

	provider, err := buildCloudProvider(ctx, logger)
	if err != nil {
		return fmt.Errorf("build cloud provider: %w", err)
	}

	stackProvider, err := buildStackProvider(provider, apiConn, logger)
	if err != nil {
		return fmt.Errorf("build stack provider: %w", err)
	}

	cfg := agent.Config{
		SendInterval: interval,
		AgentVersion: buildinfo.String(),
		DryRun:       dryRun,
	}

	a := agent.New(
		apiClient,
		provider,
		stackProvider,
		exec.CommandContext,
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
