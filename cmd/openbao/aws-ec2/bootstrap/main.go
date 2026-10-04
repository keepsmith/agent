//go:build aws && openbao

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"

	"github.com/keepsmith/agent/internal/buildinfo"
	cloudprovidersaws "github.com/keepsmith/agent/internal/cloudproviders/aws"
	env "github.com/keepsmith/agent/internal/envhelpers"
	"github.com/keepsmith/agent/internal/stackproviders/openbao/aws"
)

func main() {
	ctx := context.Background()

	if err := run(ctx); err != nil && err != context.Canceled {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	logger := slog.
		New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})).
		With("component", "keepsmith-bootstrap")

	var params aws.EC2BootstrapperParams
	if err := env.Load(&params); err != nil {
		return fmt.Errorf("load env: %w", err)
	}

	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithEC2IMDSRegion())
	if err != nil {
		return fmt.Errorf("load AWS config: %w", err)
	}

	runtimeBucketName := os.Getenv("RUNTIME_BUCKET_NAME")
	if runtimeBucketName == "" {
		return errors.New("missing RUNTIME_BUCKET_NAME")
	}

	secretsManagerClient := secretsmanager.NewFromConfig(awsCfg)

	logger.Info("Starting bootstrap", "stack_id", params.StackID, "version", buildinfo.String())

	bootstrapper := aws.NewEC2Bootstrapper(
		params,
		cloudprovidersaws.NewLeaser(runtimeBucketName, s3.NewFromConfig(awsCfg), logger),
		ec2.NewFromConfig(awsCfg),
		secretsManagerClient,
		logger,
	)
	if err := bootstrapper.Bootstrap(ctx); err != nil {
		return fmt.Errorf("bootstrap: %w", err)
	}

	return nil
}
