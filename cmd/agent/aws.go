// SPDX-License-Identifier: MPL-2.0

//go:build aws

package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/aws/aws-sdk-go-v2/service/ssm"

	"github.com/keepsmith/agent/internal/cloudproviders/aws"
	"github.com/keepsmith/agent/internal/types"
)

func resolveMTLSClientKeyPEM(ctx context.Context) (string, error) {
	secretARN := os.Getenv("KEEPSMITH_MTLS_CLIENT_KEY_SECRET_ARN")
	if secretARN == "" {
		return "", fmt.Errorf("missing KEEPSMITH_MTLS_CLIENT_KEY_SECRET_ARN")
	}

	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithEC2IMDSRegion())
	if err != nil {
		return "", fmt.Errorf("load AWS config: %w", err)
	}

	secret, err := secretsmanager.NewFromConfig(awsCfg).GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{
		SecretId: awssdk.String(secretARN),
	})
	if err != nil {
		return "", fmt.Errorf("get mTLS client key secret: %w", err)
	}

	return awssdk.ToString(secret.SecretString), nil
}

func buildCloudProvider(ctx context.Context, logger *slog.Logger) (types.CloudProvider, error) {
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithEC2IMDSRegion())
	if err != nil {
		return nil, fmt.Errorf("load AWS config: %w", err)
	}

	return aws.NewProvider(
		awsCfg.Credentials.Retrieve,
		s3.NewFromConfig(awsCfg),
		ec2.NewFromConfig(awsCfg),
		secretsmanager.NewFromConfig(awsCfg),
		ssm.NewFromConfig(awsCfg),
		logger,
		os.Getenv,
	)
}
