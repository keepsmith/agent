//go:build aws

package aws

import (
	"context"
	"errors"
	"log/slog"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

// Provider is an AWS cloud provider.
type Provider struct {
	credentialsRetriever CredentialsRetriever
	s3Client             S3Client
	secretsManagerClient SecretsManagerClient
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

// SecretsManagerClient is a Secrets Manager client.
type SecretsManagerClient interface {
	DescribeSecret(ctx context.Context, params *secretsmanager.DescribeSecretInput, optFns ...func(*secretsmanager.Options)) (*secretsmanager.DescribeSecretOutput, error)
	UpdateSecretVersionStage(ctx context.Context, params *secretsmanager.UpdateSecretVersionStageInput, optFns ...func(*secretsmanager.Options)) (*secretsmanager.UpdateSecretVersionStageOutput, error)
}

// Dependencies holds dependencies.
type Dependencies struct {
	CredentialsRetriever CredentialsRetriever
	S3Client             S3Client
	SecretsManagerClient SecretsManagerClient
	Logger               *slog.Logger
}

// Config holds AWS-specific configuration.
type Config struct {
	Region          string
	InstanceID      string
	InstanceType    string
	StateBucketName string
}

// CredentialsRetriever retrieves credentials.
type CredentialsRetriever func(context.Context) (aws.Credentials, error)

// NewProvider builds a new AWS provider, parsing command line arguments and/or
// environment variables as required.
func NewProvider(
	credentialsRetriever CredentialsRetriever,
	s3Client S3Client,
	secretsManagerClient SecretsManagerClient,
	logger *slog.Logger,
	getEnv func(string) string,
) (*Provider, error) {
	region := getEnv("AWS_REGION")
	if region == "" {
		return nil, errors.New("missing AWS_REGION")
	}

	instanceID := getEnv("STACKFORGER_AWS_EC2_INSTANCE_ID")
	if instanceID == "" {
		return nil, errors.New("missing STACKFORGER_AWS_EC2_INSTANCE_ID")
	}

	instanceType := getEnv("STACKFORGER_AWS_EC2_INSTANCE_TYPE")
	if instanceType == "" {
		return nil, errors.New("missing STACKFORGER_AWS_EC2_INSTANCE_TYPE")
	}

	stateBucketName := getEnv("STACKFORGER_AGENT_STATE_BUCKET_NAME")
	if stateBucketName == "" {
		return nil, errors.New("missing STACKFORGER_AGENT_STATE_BUCKET_NAME")
	}

	return &Provider{
		cfg: Config{
			Region:          region,
			InstanceID:      instanceID,
			InstanceType:    instanceType,
			StateBucketName: stateBucketName,
		},
		credentialsRetriever: credentialsRetriever,
		s3Client:             s3Client,
		secretsManagerClient: secretsManagerClient,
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
