// SPDX-License-Identifier: MPL-2.0

//go:build aws && openbao

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/aws/aws-sdk-go-v2/service/ssm"

	"github.com/keepsmith/agent/internal/buildinfo"
	cloudprovidersaws "github.com/keepsmith/agent/internal/cloudproviders/aws"
	env "github.com/keepsmith/agent/internal/envhelpers"
	"github.com/keepsmith/agent/internal/stackproviders/openbao/aws"
)

const (
	componentOpenBao        = "openbao"
	componentOpenBaoNodectl = "openbao-nodectl"
	componentNodeExporter   = "node-exporter"
)

func main() {
	ctx := context.Background()

	if err := run(ctx); err != nil && err != context.Canceled {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	component, err := parseComponent(os.Args[1:])
	if err != nil {
		return err
	}

	logger := slog.
		New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})).
		With("command", "keepsmith-bootstrap", "component", component, "version", buildinfo.String())

	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithEC2IMDSRegion())
	if err != nil {
		return fmt.Errorf("load AWS config: %w", err)
	}

	logger.Info("Starting bootstrap")

	switch component {
	case componentOpenBao:
		return runOpenBaoBootstrap(ctx, awsCfg, logger)
	case componentOpenBaoNodectl, componentNodeExporter:
		return bootstrapTLS(ctx, component, ssm.NewFromConfig(awsCfg), logger)
	default:
		return fmt.Errorf("unsupported component %q", component)
	}
}

func parseComponent(args []string) (string, error) {
	if len(args) != 1 {
		return "", errors.New("expected exactly one component: openbao, openbao-nodectl, or node-exporter")
	}

	switch args[0] {
	case componentOpenBao, componentOpenBaoNodectl, componentNodeExporter:
		return args[0], nil
	default:
		return "", fmt.Errorf("unknown component %q: expected openbao, openbao-nodectl, or node-exporter", args[0])
	}
}

func runOpenBaoBootstrap(ctx context.Context, awsCfg awssdk.Config, logger *slog.Logger) error {
	var params aws.EC2BootstrapperParams
	if err := env.Load(&params); err != nil {
		return fmt.Errorf("load bootstrap env: %w", err)
	}

	runtimeBucketName := os.Getenv("RUNTIME_BUCKET_NAME")
	if runtimeBucketName == "" {
		return errors.New("missing RUNTIME_BUCKET_NAME")
	}

	bootstrapper := aws.NewEC2Bootstrapper(
		params,
		cloudprovidersaws.NewLeaser(runtimeBucketName, s3.NewFromConfig(awsCfg), logger),
		ec2.NewFromConfig(awsCfg),
		secretsmanager.NewFromConfig(awsCfg),
		ssm.NewFromConfig(awsCfg),
		logger,
	)
	if err := bootstrapper.Bootstrap(ctx); err != nil {
		return fmt.Errorf("bootstrap: %w", err)
	}
	return nil
}

func bootstrapTLS(ctx context.Context, component string, ssmClient aws.SSMClient, logger *slog.Logger) error {
	var params aws.TLSBootstrapperParams
	if err := env.Load(&params); err != nil {
		return fmt.Errorf("load TLS bootstrap env: %w", err)
	}

	var bootstrapper *aws.TLSBootstrapper
	switch component {
	case componentOpenBaoNodectl:
		bootstrapper = aws.NewOpenBaoNodectlTLSBootstrapper(params, ssmClient, logger)
	case componentNodeExporter:
		bootstrapper = aws.NewNodeExporterTLSBootstrapper(params, ssmClient, logger)
	default:
		return fmt.Errorf("unsupported TLS bootstrap component %q", component)
	}

	if err := bootstrapper.Bootstrap(ctx); err != nil {
		return fmt.Errorf("bootstrap %s TLS: %w", component, err)
	}
	return nil
}
