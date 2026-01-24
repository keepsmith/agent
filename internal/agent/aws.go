//go:build aws

package agent

import (
	"context"
	"iter"
	"log/slog"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/google/uuid"

	"github.com/stackforger/agent/internal/types"
)

// SQSClient wraps the AWS v2 SDK SQS client.
type SQSClient interface {
	ReceiveMessage(ctx context.Context, params *sqs.ReceiveMessageInput, optFns ...func(*sqs.Options)) (*sqs.ReceiveMessageOutput, error)
	DeleteMessage(ctx context.Context, params *sqs.DeleteMessageInput, optFns ...func(*sqs.Options)) (*sqs.DeleteMessageOutput, error)
}

// AWSActionReceiver receives actions from an Amazon SQS queue.
type AWSActionReceiver struct {
	sqsClient SQSClient
	queueURL  string
	logger    *slog.Logger
}

type awsAction struct {
	msg sqstypes.Message
}

// ID returns a unique ID for this action invocation.
func (a awsAction) ID() string {
	return *a.msg.MessageId
}

// Type returns the type of this action, which is typically stack-specific.
func (a awsAction) Type() string {
	return a.msg.Attributes[string(sqstypes.MessageSystemAttributeNameMessageGroupId)]
}

// NewAWSActionReceiver creates a new AWSActionReceiver.
func NewAWSActionReceiver(
	sqsClient SQSClient,
	queueURL string,
	logger *slog.Logger,
) *AWSActionReceiver {
	return &AWSActionReceiver{
		sqsClient: sqsClient,
		queueURL:  queueURL,
		logger:    logger,
	}
}

// Actions returns an iterator which returns received actions, and any error experienced receiving them.
func (r *AWSActionReceiver) Actions(ctx context.Context) iter.Seq2[types.ReceivedAction, error] {
	const backoff = time.Second

	return func(yield func(types.ReceivedAction, error) bool) {
		for {
			output, err := r.sqsClient.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{
				QueueUrl:                    aws.String(r.queueURL),
				MaxNumberOfMessages:         1,
				ReceiveRequestAttemptId:     aws.String(uuid.NewString()),
				MessageSystemAttributeNames: []sqstypes.MessageSystemAttributeName{sqstypes.MessageSystemAttributeNameMessageGroupId},
			})
			if err != nil {
				if !yield(types.ReceivedAction{}, err) {
					return
				}

				// SQS is configured to long poll but it doesn't hurt to back off here as
				// well.
				time.Sleep(backoff)
				continue
			}
			for _, msg := range output.Messages {
				action := awsAction{msg: msg}

				receivedAction := types.ReceivedAction{
					Action: action,
					Done: func(ctx context.Context, done bool) {
						r.handleDone(ctx, action, done)
					},
				}

				if !yield(receivedAction, nil) {
					return
				}
			}

			// SQS is configured to long poll but it doesn't hurt to back off here as
			// well.
			time.Sleep(backoff)
		}
	}
}

func (r *AWSActionReceiver) handleDone(ctx context.Context, action awsAction, done bool) {
	if done {
		if _, err := r.sqsClient.DeleteMessage(ctx, &sqs.DeleteMessageInput{
			QueueUrl:      aws.String(r.queueURL),
			ReceiptHandle: action.msg.ReceiptHandle,
		}); err != nil {
			r.logger.Info("Error deleting message", "action", action.ID)
		}
	} else {
		r.logger.Info("Message not handled, not deleting", "action", action.ID)
		return
	}
}
