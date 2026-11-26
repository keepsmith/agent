// SPDX-License-Identifier: MPL-2.0

//go:build aws

package aws

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	ssmtypes "github.com/aws/aws-sdk-go-v2/service/ssm/types"

	"github.com/keepsmith/agent/internal/types"
)

// Provider is an AWS cloud provider.
type Provider struct {
	credentialsRetriever CredentialsRetriever
	s3Client             S3Client
	ec2Client            EC2Client
	secretsManagerClient SecretsManagerClient
	ssmClient            SSMClient
	cfg                  Config
	logger               *slog.Logger
}

// S3Client is an S3 client.
type S3Client interface {
	GetObject(ctx context.Context, params *s3.GetObjectInput, optFns ...func(*s3.Options)) (*s3.GetObjectOutput, error)
	PutObject(ctx context.Context, params *s3.PutObjectInput, optFns ...func(*s3.Options)) (*s3.PutObjectOutput, error)
	ListObjectsV2(ctx context.Context, params *s3.ListObjectsV2Input, optFns ...func(*s3.Options)) (*s3.ListObjectsV2Output, error)
	DeleteObject(ctx context.Context, params *s3.DeleteObjectInput, optFns ...func(*s3.Options)) (*s3.DeleteObjectOutput, error)
}

// EC2Client is an EC2 client.
type EC2Client interface {
	DescribeInstances(ctx context.Context, params *ec2.DescribeInstancesInput, optFns ...func(*ec2.Options)) (*ec2.DescribeInstancesOutput, error)
}

// SecretsManagerClient is a Secrets Manager client.
type SecretsManagerClient interface {
	DescribeSecret(ctx context.Context, params *secretsmanager.DescribeSecretInput, optFns ...func(*secretsmanager.Options)) (*secretsmanager.DescribeSecretOutput, error)
	UpdateSecretVersionStage(ctx context.Context, params *secretsmanager.UpdateSecretVersionStageInput, optFns ...func(*secretsmanager.Options)) (*secretsmanager.UpdateSecretVersionStageOutput, error)
}

// SSMClient retrieves parameters from Parameter Store.
type SSMClient interface {
	GetParameter(ctx context.Context, params *ssm.GetParameterInput, optFns ...func(*ssm.Options)) (*ssm.GetParameterOutput, error)
}

// Config holds AWS-specific configuration.
type Config struct {
	Region       string
	InstanceID   string
	InstanceType string
}

// CredentialsRetriever retrieves credentials.
type CredentialsRetriever func(context.Context) (aws.Credentials, error)

// NewProvider builds a new AWS provider, parsing command line arguments and/or
// environment variables as required.
func NewProvider(
	credentialsRetriever CredentialsRetriever,
	s3Client S3Client,
	ec2Client EC2Client,
	secretsManagerClient SecretsManagerClient,
	ssmClient SSMClient,
	logger *slog.Logger,
	getEnv func(string) string,
) (*Provider, error) {
	region := getEnv("AWS_REGION")
	if region == "" {
		return nil, errors.New("missing AWS_REGION")
	}

	instanceID := getEnv("KEEPSMITH_AWS_EC2_INSTANCE_ID")
	if instanceID == "" {
		return nil, errors.New("missing KEEPSMITH_AWS_EC2_INSTANCE_ID")
	}

	instanceType := getEnv("KEEPSMITH_AWS_EC2_INSTANCE_TYPE")
	if instanceType == "" {
		return nil, errors.New("missing KEEPSMITH_AWS_EC2_INSTANCE_TYPE")
	}

	return &Provider{
		cfg: Config{
			Region:       region,
			InstanceID:   instanceID,
			InstanceType: instanceType,
		},
		credentialsRetriever: credentialsRetriever,
		s3Client:             s3Client,
		ec2Client:            ec2Client,
		secretsManagerClient: secretsManagerClient,
		ssmClient:            ssmClient,
		logger:               logger,
	}, nil
}

// Name implements [types.CloudProvider].
func (p *Provider) Name() string {
	return "aws"
}

// GetInstanceID implements [types.CloudProvider].
func (p *Provider) GetInstanceID() string {
	return p.cfg.InstanceID
}

// GetInstanceType implements [types.CloudProvider].
func (p *Provider) GetInstanceType() string {
	return p.cfg.InstanceType
}

// GetRegion implements [types.CloudProvider].
func (p *Provider) GetRegion() string {
	return p.cfg.Region
}

// GetConfig returns the AWS configuration.
func (p *Provider) GetConfig() Config {
	return p.cfg
}

// GetCredentialsRetriever returns a function that retrieves some AWS credentials.
func (p *Provider) GetCredentialsRetriever() CredentialsRetriever {
	return p.credentialsRetriever
}

// GetS3Client returns the S3 client.
func (p *Provider) GetS3Client() S3Client {
	return p.s3Client
}

// GetSecretsManagerClient returns the Secrets Manager client.
func (p *Provider) GetSecretsManagerClient() SecretsManagerClient {
	return p.secretsManagerClient
}

// GetParameter implements [types.CloudProvider].
func (p *Provider) GetParameter(ctx context.Context, name string) (string, error) {
	output, err := p.ssmClient.GetParameter(ctx, &ssm.GetParameterInput{
		Name: aws.String(name),
	})
	if err != nil {
		if _, ok := errors.AsType[*ssmtypes.ParameterNotFound](err); ok {
			return "", fmt.Errorf("%w: %s", types.ErrParameterNotFound, name)
		}
		return "", fmt.Errorf("get parameter %q: %w", name, err)
	}
	if output.Parameter == nil || output.Parameter.Value == nil {
		return "", fmt.Errorf("parameter %q has no value", name)
	}

	return aws.ToString(output.Parameter.Value), nil
}

// GetNodes gets the nodes in this stack, including any agent node(s).
func (p *Provider) GetNodes(ctx context.Context, stackID string) ([]types.Node, error) {
	nodes := make([]types.Node, 0, 7)
	var nextToken *string

	for {
		resp, err := p.ec2Client.DescribeInstances(ctx, &ec2.DescribeInstancesInput{
			Filters: []ec2types.Filter{
				{Name: new("instance-state-name"), Values: []string{"pending", "running", "shutting-down", "stopping"}},
				{Name: new("tag:ManagedBy"), Values: []string{"keepsmith"}},
				{Name: new("tag:keepsmith:stack"), Values: []string{stackID}},
			},
			NextToken: nextToken,
		})
		if err != nil {
			return nil, fmt.Errorf("describe instances: %w", err)
		}

		for _, reservation := range resp.Reservations {
			for _, instance := range reservation.Instances {
				role := types.NodeRoleUnknown
				for _, tag := range instance.Tags {
					if aws.ToString(tag.Key) == "keepsmith:role" && aws.ToString(tag.Value) != "" {
						role = types.NodeRole(aws.ToString(tag.Value))
					}
				}

				nodes = append(nodes, types.Node{
					CloudInstanceID: aws.ToString(instance.InstanceId),
					CloudProvider:   "aws",
					CloudRegion:     p.GetRegion(),
					InstanceType:    string(instance.InstanceType),
					Hostname:        aws.ToString(instance.PrivateDnsName),
					PrivateIPV4:     aws.ToString(instance.PrivateIpAddress),
					Role:            role,
				})
			}
		}

		if resp.NextToken == nil {
			break
		}

		nextToken = resp.NextToken
	}

	return nodes, nil
}
