package agent_test

import (
	"log/slog"
	"os"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/stretchr/testify/mock"

	"github.com/stackforger/agent/internal/agent"
	"github.com/stackforger/agent/internal/generated/mocks"
)

func TestAWSActionReceiver(t *testing.T) {
	queueURL := "https://s3.example.com/queue"
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelDebug}))

	messages := []sqstypes.Message{
		{
			MessageId:     aws.String("message-id"),
			ReceiptHandle: aws.String("receipt-handle"),
		},
	}

	sqsClient := mocks.NewSQSClient(t)
	sqsClient.EXPECT().
		ReceiveMessage(
			mock.Anything,
			mock.MatchedBy(func(input *sqs.ReceiveMessageInput) bool {
				return *input.QueueUrl == queueURL
			}),
		).Once().Return(&sqs.ReceiveMessageOutput{Messages: messages}, nil)

	receiver := agent.NewAWSActionReceiver(sqsClient, queueURL, logger)

	for range receiver.Actions(t.Context()) {
		// Just wait for one message
		// TODO: add handler assertions later
		break
	}
}
