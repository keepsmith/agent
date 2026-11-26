// SPDX-License-Identifier: MPL-2.0

//go:build aws

package aws_test

import (
	"log/slog"
	"os"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/keepsmith/agent/internal/cloudproviders/aws"
	"github.com/keepsmith/agent/internal/generated/mocks"
	"github.com/keepsmith/agent/internal/types"
)

func TestProviderGetNodes(t *testing.T) {
	const stackID = "abcdef"

	t.Setenv("AWS_REGION", "local")
	t.Setenv("KEEPSMITH_AWS_EC2_INSTANCE_ID", "i-123")
	t.Setenv("KEEPSMITH_AWS_EC2_INSTANCE_TYPE", "t3.small")

	logger := slog.New(slog.NewTextHandler(t.Output(), nil))

	wantFilters := []ec2types.Filter{
		{Name: new("instance-state-name"), Values: []string{"pending", "running", "shutting-down", "stopping"}},
		{Name: new("tag:ManagedBy"), Values: []string{"keepsmith"}},
		{Name: new("tag:keepsmith:stack"), Values: []string{stackID}},
	}

	ec2Client := mocks.NewEC2Client(t)
	ec2Client.EXPECT().
		DescribeInstances(mock.Anything, &ec2.DescribeInstancesInput{
			Filters:   wantFilters,
			NextToken: nil,
		}).
		Return(&ec2.DescribeInstancesOutput{
			Reservations: []ec2types.Reservation{
				{
					Instances: []ec2types.Instance{
						{InstanceId: new("i-123"), Tags: []ec2types.Tag{{Key: new("keepsmith:role"), Value: new("stack")}}},
					},
				},
			},
			NextToken: new("token"),
		}, nil).
		Once()
	ec2Client.EXPECT().
		DescribeInstances(mock.Anything, &ec2.DescribeInstancesInput{
			Filters:   wantFilters,
			NextToken: new("token"),
		}).
		Return(&ec2.DescribeInstancesOutput{
			Reservations: []ec2types.Reservation{
				{
					Instances: []ec2types.Instance{
						{InstanceId: new("i-456"), Tags: []ec2types.Tag{{Key: new("keepsmith:role"), Value: new("agent")}}},
					},
				},
			},
			NextToken: nil,
		}, nil).
		Once()

	provider, err := aws.NewProvider(nil, nil, ec2Client, nil, nil, logger, os.Getenv)
	require.NoError(t, err)

	nodes, err := provider.GetNodes(t.Context(), stackID)
	require.NoError(t, err)

	require.Len(t, nodes, 2)
	assert.Equal(t, "i-123", nodes[0].CloudInstanceID)
	assert.Equal(t, types.NodeRoleStack, nodes[0].Role)
	assert.Equal(t, "i-456", nodes[1].CloudInstanceID)
	assert.Equal(t, types.NodeRoleAgent, nodes[1].Role)
}
