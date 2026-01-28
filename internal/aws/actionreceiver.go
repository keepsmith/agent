package aws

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

// ActionReceiver receives actions from an Amazon SQS queue.
type ActionReceiver struct {
	sqsClient SQSClient
	queueURL  string
	logger    *slog.Logger
}

type action struct {
	msg sqstypes.Message
}

// ID returns a unique ID for this action invocation.
func (a action) ID() string {
	return *a.msg.MessageId
}

// Type returns the type of this action, which is typically stack-specific.
func (a action) Type() string {
	return a.msg.Attributes[string(sqstypes.MessageSystemAttributeNameMessageGroupId)]
}

// NewActionReceiver creates a new AWSActionReceiver.
func NewActionReceiver(
	sqsClient SQSClient,
	queueURL string,
	logger *slog.Logger,
) *ActionReceiver {
	return &ActionReceiver{
		sqsClient: sqsClient,
		queueURL:  queueURL,
		logger:    logger,
	}
}

// Actions returns an iterator which returns received actions, and any error experienced receiving them.
func (r *ActionReceiver) Actions(ctx context.Context) iter.Seq2[types.ReceivedAction, error] {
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
				act := action{msg: msg}

				receivedAction := types.ReceivedAction{
					Action: act,
					Done: func(ctx context.Context, done bool) {
						r.handleDone(ctx, act, done)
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

func (r *ActionReceiver) handleDone(ctx context.Context, action action, done bool) {
	if done {
		if _, err := r.sqsClient.DeleteMessage(ctx, &sqs.DeleteMessageInput{
			QueueUrl:      aws.String(r.queueURL),
			ReceiptHandle: action.msg.ReceiptHandle,
		}); err != nil {
			r.logger.Info("Error deleting message", "action", action.ID())
		}
	} else {
		r.logger.Info("Message not handled, not deleting", "action", action.ID())
		return
	}
}
