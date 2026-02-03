//go:build aws

package aws

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"

	"github.com/stackforger/agent/internal/types"
)

// ActionEnqueuer processes incoming action triggers by enqueueing them
// in SQS.
type ActionEnqueuer struct {
	queueURL  string
	sqsClient SQSClient
	logger    *slog.Logger
}

// NewActionEnqueuer creates a new ActionTriggerProcessor.
func NewActionEnqueuer(queueURL string, sqsClient SQSClient, logger *slog.Logger) *ActionEnqueuer {
	return &ActionEnqueuer{
		queueURL:  queueURL,
		sqsClient: sqsClient,
		logger:    logger,
	}
}

// EnqueueAction enqueues an action in the SQS actions queue.
func (e *ActionEnqueuer) EnqueueAction(ctx context.Context, actionType types.ActionType, body []byte) error {
	sendMessageOutput, err := e.sqsClient.SendMessage(ctx, &sqs.SendMessageInput{
		MessageBody:    aws.String(string(body)),
		QueueUrl:       aws.String(e.queueURL),
		MessageGroupId: aws.String(string(actionType)),
	})
	if err != nil {
		return fmt.Errorf("send message: %w", err)
	}

	e.logger.Info("Enqueued action in SQS", "message_id", *sendMessageOutput.MessageId)

	return nil
}
