// Package main is the main package.
package main

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/google/uuid"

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
	tlsNone := envBool("STACKFORGER_API_INSECURE_TLS_NONE")
	tlsSkipVerify := envBool("STACKFORGER_API_INSECURE_TLS_SKIP_VERIFY")
	stackIDArg := os.Getenv("STACKFORGER_STACK_ID")
	interval := envDurationOrDefault("STACKFORGER_INTERVAL", agent.DefaultSendInterval)
	debug := envBool("STACKFORGER_DEBUG")
	dryRun := envBool("STACKFORGER_DRY_RUN")

	if stackIDArg == "" {
		return fmt.Errorf("missing STACKFORGER_STACK_ID")
	}

	stackID, err := uuid.Parse(stackIDArg)
	if err != nil {
		return fmt.Errorf("parse stack ID: %w", err)
	}

	if !dryRun {
		if apiEndpoint == "" {
			return fmt.Errorf("missing STACKFORGER_API_ENDPOINT")
		}
	}

	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM, os.Interrupt)
	defer stop()

	logLevel := slog.LevelInfo
	if debug {
		logLevel = slog.LevelDebug
	}
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: logLevel}))

	var dialOpts []grpc.DialOption
	if tlsNone {
		logger.Warn("Configuring gRPC client with TLS disabled. Only for development environments.")
		dialOpts = append(dialOpts, grpc.WithTransportCredentials(insecure.NewCredentials()))
	} else {
		if tlsSkipVerify {
			logger.Warn("Configuring gRPC client with TLS certificate verification disabled. Only for development environments.")
		}
		dialOpts = append(dialOpts, grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{InsecureSkipVerify: tlsSkipVerify}))) //nolint:gosec // Allow tlsSkipVerify for development.
	}

	apiConn, err := grpc.NewClient(apiEndpoint, dialOpts...)
	if err != nil {
		return fmt.Errorf("new gRPC client: %w", err)
	}
	defer apiConn.Close() //nolint:errcheck

	apiClient := struct {
		agentv1.MetricsServiceClient
		agentv1.NodeServiceClient
	}{
		MetricsServiceClient: agentv1.NewMetricsServiceClient(apiConn),
		NodeServiceClient:    agentv1.NewNodeServiceClient(apiConn),
	}

	provider, err := buildCloudProvider(ctx, logger)
	if err != nil {
		return fmt.Errorf("build cloud provider: %w", err)
	}

	stackProvider, err := buildStackProvider(stackID, provider, apiConn, logger)
	if err != nil {
		return fmt.Errorf("build stack provider: %w", err)
	}

	cfg := agent.Config{
		StackID:      stackID,
		SendInterval: interval,
		AgentVersion: buildinfo.String(),
		DryRun:       dryRun,
	}

	a := agent.New(
		apiClient,
		provider,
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
