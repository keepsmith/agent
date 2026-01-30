//go:build aws

package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sqs"

	"github.com/stackforger/agent/internal/aws"
	"github.com/stackforger/agent/internal/types"
)

var (
	awsActionsQueueURL     *string
	awsSnapshotsBucketName *string
)

func registerProviderFlags() {
	awsActionsQueueURL = flag.String("aws-actions-queue-url", envOrDefault("STACKFORGER_AWS_ACTIONS_QUEUE_URL", ""), "SQS queue URL for receiving actions")
	awsSnapshotsBucketName = flag.String("aws-snapshots-bucket-name", envOrDefault("STACKFORGER_AWS_SNAPSHOTS_BUCKET_NAME", ""), "S3 bucket for storing snapshots")
}

func buildActionReceiver(ctx context.Context, logger *slog.Logger) (types.ActionReceiver, error) {
	flagSet := flag.NewFlagSet("aws", flag.PanicOnError)
	if err := flagSet.Parse(os.Args); err != nil {
		return nil, fmt.Errorf("parse flag set: %w", err)
	}

	if *awsActionsQueueURL == "" {
		return nil, fmt.Errorf("queue URL is required (--aws-actions-queue-url or STACKFORGER_AWS_ACTIONS_QUEUE_URL)")
	}
	if *awsSnapshotsBucketName == "" {
		return nil, fmt.Errorf("snapshots bucket name is required (--aws-snapshots-bucket-name or STACKFORGER_AWS_SNAPSHOTS_BUCKET_NAME)")
	}

	awsCfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("load AWS config: %w", err)
	}
	sqsClient := sqs.NewFromConfig(awsCfg)

	return aws.NewActionReceiver(sqsClient, *awsActionsQueueURL, logger), nil
}
