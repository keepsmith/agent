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

	"github.com/stackforger/agent/internal/agent"
	cloudprovidersaws "github.com/stackforger/agent/internal/cloudproviders/aws"
	env "github.com/stackforger/agent/internal/envhelpers"
	agentv1 "github.com/stackforger/agent/internal/generated/grpc/agent/v1"
	"github.com/stackforger/agent/internal/stackproviders/openbao/aws"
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
		New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug})).
		With("component", "stackforger-bootstrap")

	var params aws.EC2BootstrapperParams
	if err := env.Load(&params); err != nil {
		return fmt.Errorf("load env: %w", err)
	}

	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithEC2IMDSRegion())
	if err != nil {
		return fmt.Errorf("load AWS config: %w", err)
	}

	agentStateBucketName := os.Getenv("AGENT_STATE_BUCKET_NAME")
	if agentStateBucketName == "" {
		return errors.New("missing AGENT_STATE_BUCKET_NAME")
	}

	secretsManagerClient := secretsmanager.NewFromConfig(awsCfg)

	mtlsClientKeyPEM, err := secretsManagerClient.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{
		SecretId: awssdk.String(params.APIMTLSClientKeySecretARN),
	})
	if err != nil {
		return fmt.Errorf("get mTLS client key secret: %w", err)
	}

	apiConn, err := agent.NewAPIConn(agent.NewAPIConnParams{
		APICACertPEM:         params.APICACertPEM,
		APIEndpoint:          params.APIEndpoint,
		APIMTLSClientCertPEM: params.APIMTLSClientCertPEM,
		APIMTLSClientKeyPEM:  awssdk.ToString(mtlsClientKeyPEM.SecretString),
	}, logger)
	if err != nil {
		return fmt.Errorf("build API connection: %w", err)
	}
	defer apiConn.Close() //nolint:errcheck

	bootstrapper := aws.NewEC2Bootstrapper(
		params,
		cloudprovidersaws.NewLeaser(agentStateBucketName, s3.NewFromConfig(awsCfg), logger),
		ec2.NewFromConfig(awsCfg),
		secretsManagerClient,
		agentv1.NewNodeServiceClient(apiConn),
		logger,
	)
	if err := bootstrapper.Bootstrap(ctx); err != nil {
		return fmt.Errorf("bootstrap: %w", err)
	}

	return nil
}
