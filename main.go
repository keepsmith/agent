package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/stackforger/agent/internal/agent"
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
		serverURL     = flag.String("server-url", envOrDefault("STACKFORGER_SERVER_URL", ""), "Server URL")
		stackID       = flag.String("stack-id", envOrDefault("STACKFORGER_STACK_ID", ""), "Stack ID")
		interval      = flag.Duration("interval", envDurationOrDefault("STACKFORGER_INTERVAL", agent.DefaultSendInterval), "Metrics send interval")
		cloudProvider = flag.String("cloud-provider", envOrDefault("STACKFORGER_CLOUD_PROVIDER", "aws"), "Cloud provider")
		cloudRegion   = flag.String("cloud-region", envOrDefault("STACKFORGER_CLOUD_REGION", ""), "Cloud region")
		debug         = flag.Bool("debug", envOrDefault("STACKFORGER_DEBUG", "") == "true", "Enable debug logging")
		dryRun        = flag.Bool("dry-run", envOrDefault("STACKFORGER_DRY_RUN", "") == "true", "Dry run mode (collect and log metrics without sending)")
	)

	registerProviderFlags()
	flag.Parse()

	if !*dryRun {
		if *serverURL == "" {
			return fmt.Errorf("server URL is required (--server-url or STACKFORGER_SERVER_URL)")
		}
		if *stackID == "" {
			return fmt.Errorf("stack ID is required (--stack-id or STACKFORGER_STACK_ID)")
		}
	}

	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM, os.Interrupt)
	defer stop()

	logLevel := slog.LevelInfo
	if *debug {
		logLevel = slog.LevelDebug
	}
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: logLevel}))

	actionReceiver, err := buildActionReceiver(ctx, logger)
	if err != nil {
		return fmt.Errorf("build action receiver: %w", err)
	}

	actionHandler, err := buildActionHandler(ctx, logger)
	if err != nil {
		return fmt.Errorf("build action handler: %w", err)
	}

	cfg := agent.Config{
		ServerURL:     *serverURL,
		StackID:       *stackID,
		SendInterval:  *interval,
		AgentVersion:  version,
		CloudProvider: *cloudProvider,
		CloudRegion:   *cloudRegion,
		DryRun:        *dryRun,
	}

	a := agent.New(actionReceiver, actionHandler, cfg, logger)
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
