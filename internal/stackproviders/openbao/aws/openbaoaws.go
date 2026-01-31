package aws

import (
	"fmt"
	"log/slog"
	"os"

	"github.com/stackforger/agent/internal/cloudproviders/aws"
	openbaotypes "github.com/stackforger/agent/internal/stackproviders/openbao/types"
)

// Provider implements [openbaotypes.OpenBaoCloudProvider].
type Provider struct {
	awsProvider         *aws.Provider
	snapshotsBucketName string
	logger              *slog.Logger
}

// NewAWSOpenBaoProvider returns a new *AWSOpenBaoProvider.
func NewAWSOpenBaoProvider(awsProvider *aws.Provider, logger *slog.Logger) (*Provider, error) {
	snapshotsBucketName := os.Getenv("STACKFORGER_AWS_SNAPSHOTS_BUCKET_NAME")
	if snapshotsBucketName == "" {
		return nil, fmt.Errorf("missing STACKFORGER_AWS_SNAPSHOTS_BUCKET_NAME")
	}

	return &Provider{
		awsProvider:         awsProvider,
		snapshotsBucketName: snapshotsBucketName,
		logger:              logger,
	}, nil
}

// GetAuthenticator implements [openbaotypes.OpenBaoCloudProvider].
func (p *Provider) GetAuthenticator(httpClient openbaotypes.OpenBaoHTTPClient, cfg openbaotypes.Config) openbaotypes.Authenticator {
	return NewSTSAuthenticator(
		p.awsProvider.GetCredentialsRetriever(),
		p.awsProvider.GetConfig().Region,
		cfg.ServerAddr,
		httpClient,
	)
}

// GetSnapshotClient implements [openbaotypes.OpenBaoCloudProvider].
func (p *Provider) GetSnapshotClient() openbaotypes.SnapshotClient {
	return NewSnapshotClient(
		p.awsProvider.GetS3Client(),
		p.snapshotsBucketName,
		p.awsProvider.GetConfig().StateBucketName,
		p.logger,
	)
}
