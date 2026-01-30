// Package main is the main package.
package main

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/stackforger/agent/internal/agent"
	agentv1 "github.com/stackforger/agent/internal/generated/grpc/agent/v1"
)

var version = "0.0.1-dev"

func main() {
	ctx := context.Background()

	if err := run(ctx); err != nil && err != context.Canceled {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

//go:generate buf generate
func run(ctx context.Context) error {
	var (
		apiEndpoint     = flag.String("endpoint", envOrDefault("STACKFORGER_API_ENDPOINT", ""), "API endpoint, e.g.localhost:9090")
		tlsNone         = flag.Bool("insecure-tls-none", envBool("STACKFORGER_API_INSECURE_TLS_NONE"), "Insecure: disable TLS")
		tlsSkipVerify   = flag.Bool("insecure-tls-skip-verify", envBool("STACKFORGER_API_INSECURE_TLS_SKIP_VERIFY"), "Insecure: skip TLS verification")
		stackID         = flag.String("stack-id", envOrDefault("STACKFORGER_STACK_ID", ""), "Stack ID")
		interval        = flag.Duration("interval", envDurationOrDefault("STACKFORGER_INTERVAL", agent.DefaultSendInterval), "Metrics send interval")
		stateBucketName = flag.String("state-bucket-name", os.Getenv("STACKFORGER_STATE_BUCKET_NAME"), "State bucket name")
		cloudProvider   = flag.String("cloud-provider", envOrDefault("STACKFORGER_CLOUD_PROVIDER", "aws"), "Cloud provider")
		cloudRegion     = flag.String("cloud-region", envOrDefault("STACKFORGER_CLOUD_REGION", ""), "Cloud region")
		cloudInstanceID = flag.String("cloud-instance-id", envOrDefault("STACKFORGER_CLOUD_INSTANCE_ID", ""), "Cloud instance ID")
		debug           = flag.Bool("debug", envOrDefault("STACKFORGER_DEBUG", "") == "true", "Enable debug logging")
		dryRun          = flag.Bool("dry-run", envOrDefault("STACKFORGER_DRY_RUN", "") == "true", "Dry run mode (collect and log metrics without sending)")
	)

	registerProviderFlags()
	flag.Parse()

	if !*dryRun {
		if *apiEndpoint == "" {
			return fmt.Errorf("API endpoint is required (--endpoint or STACKFORGER_API_ENDPOINT)")
		}
		if *stackID == "" {
			return fmt.Errorf("stack ID is required (--stack-id or STACKFORGER_STACK_ID)")
		}
		// TODO: AWS-specific
		if *stateBucketName == "" {
			return fmt.Errorf("state bucket name is required (--state-bucket-name or STACKFORGER_STATE_BUCKET_NAME)")
		}
		if *cloudInstanceID == "" {
			return fmt.Errorf("cloud instance ID is required (--cloud-instance-id or STACKFORGER_CLOUD_INSTANCE_ID)")
		}
	}

	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM, os.Interrupt)
	defer stop()

	logLevel := slog.LevelInfo
	if *debug {
		logLevel = slog.LevelDebug
	}
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: logLevel}))

	var dialOpts []grpc.DialOption
	if *tlsNone {
		logger.Warn("Configuring gRPC client with TLS disabled. Only for development environments.")
		dialOpts = append(dialOpts, grpc.WithTransportCredentials(insecure.NewCredentials()))
	} else {
		if *tlsSkipVerify {
			logger.Warn("Configuring gRPC client with TLS certificate verification disabled. Only for development environments.")
		}
		dialOpts = append(dialOpts, grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{InsecureSkipVerify: *tlsSkipVerify}))) //nolint:gosec // Allow tlsSkipVerify for development.
	}

	conn, err := grpc.NewClient(*apiEndpoint, dialOpts...)
	if err != nil {
		return fmt.Errorf("new gRPC client: %w", err)
	}
	defer conn.Close() //nolint:errcheck

	apiClient := struct {
		agentv1.MetricsServiceClient
		agentv1.NodeServiceClient
	}{
		MetricsServiceClient: agentv1.NewMetricsServiceClient(conn),
		NodeServiceClient:    agentv1.NewNodeServiceClient(conn),
	}

	actionReceiver, err := buildActionReceiver(ctx, logger)
	if err != nil {
		return fmt.Errorf("build action receiver: %w", err)
	}

	actionHandler, err := buildActionHandler(ctx, *stateBucketName, logger)
	if err != nil {
		return fmt.Errorf("build action handler: %w", err)
	}

	cfg := agent.Config{
		StackID:         *stackID,
		SendInterval:    *interval,
		AgentVersion:    version,
		CloudProvider:   *cloudProvider,
		CloudRegion:     *cloudRegion,
		CloudInstanceID: *cloudInstanceID,
		DryRun:          *dryRun,
	}

	a := agent.New(
		apiClient,
		actionReceiver,
		actionHandler,
		cfg,
		logger,
	)
	return a.Run(ctx)
}

func envOrDefault(key, defaultVal string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}

	return defaultVal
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
