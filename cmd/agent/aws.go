//go:build aws

package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"

	"github.com/stackforger/agent/internal/cloudproviders/aws"
	"github.com/stackforger/agent/internal/types"
)

func buildCloudProvider(ctx context.Context, logger *slog.Logger) (types.CloudProvider, error) {
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("load AWS config: %w", err)
	}

	return aws.NewProvider(
		awsCfg.Credentials.Retrieve,
		s3.NewFromConfig(awsCfg),
		secretsmanager.NewFromConfig(awsCfg),
		logger,
		os.Getenv,
	)
}
