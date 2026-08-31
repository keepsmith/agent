//go:build aws && openbao

package aws

import (
	"fmt"
	"log/slog"
	"os"
	"os/exec"

	"github.com/keepsmith/agent/internal/cloudproviders/aws"
	openbaotypes "github.com/keepsmith/agent/internal/stackproviders/openbao/types"
)

// Provider implements [openbaotypes.OpenBaoCloudProvider].
type Provider struct {
	awsProvider               *aws.Provider
	httpClient                openbaotypes.OpenBaoHTTPClient
	apiClient                 openbaotypes.APIClient
	snapshotsBucketName       string
	auditLogsBucketName       string
	rootCredentialsSecretName string
	cfg                       openbaotypes.Config
	logger                    *slog.Logger
}

// NewProvider returns a new *Provider.
func NewProvider(
	awsProvider *aws.Provider,
	httpClient openbaotypes.OpenBaoHTTPClient,
	apiClient openbaotypes.APIClient,
	cfg openbaotypes.Config,
	logger *slog.Logger,
) (*Provider, error) {
	snapshotsBucketName := os.Getenv("KEEPSMITH_AWS_SNAPSHOTS_BUCKET_NAME")
	if snapshotsBucketName == "" {
		return nil, fmt.Errorf("missing KEEPSMITH_AWS_SNAPSHOTS_BUCKET_NAME")
	}

	auditLogsBucketName := os.Getenv("KEEPSMITH_AWS_AUDIT_LOGS_BUCKET_NAME")
	if auditLogsBucketName == "" {
		return nil, fmt.Errorf("missing KEEPSMITH_AWS_AUDIT_LOGS_BUCKET_NAME")
	}

	rootCredentialsSecretName := os.Getenv("KEEPSMITH_AWS_ROOT_CREDENTIALS_SECRET_NAME")
	if rootCredentialsSecretName == "" {
		return nil, fmt.Errorf("missing KEEPSMITH_AWS_ROOT_CREDENTIALS_SECRET_NAME")
	}

	return &Provider{
		awsProvider:               awsProvider,
		httpClient:                httpClient,
		apiClient:                 apiClient,
		snapshotsBucketName:       snapshotsBucketName,
		auditLogsBucketName:       auditLogsBucketName,
		rootCredentialsSecretName: rootCredentialsSecretName,
		cfg:                       cfg,
		logger:                    logger,
	}, nil
}

// GetAuthenticator implements [openbaotypes.OpenBaoCloudProvider].
func (p *Provider) GetAuthenticator(httpClient openbaotypes.OpenBaoHTTPClient, cfg openbaotypes.Config) openbaotypes.Authenticator {
	return NewSTSAuthenticator(
		p.awsProvider.GetCredentialsRetriever(),
		cfg.ServerAddr,
		p.awsProvider.GetRegion(),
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

// GetUpgradeClient implements [openbaotypes.OpenBaoCloudProvider].
func (p *Provider) GetUpgradeClient() openbaotypes.UpgradeClient {
	return NewUpgradeClient(
		p.httpClient,
		p.GetAuthenticator(p.httpClient, p.cfg),
		p.cfg,
		exec.CommandContext,
		p.logger,
	)
}

// GetAuditLogsUploader implements [openbaotypes.OpenBaoCloudProvider].
func (p *Provider) GetAuditLogsUploader() openbaotypes.AuditLogsUploader {
	return NewAuditLogsUploader(
		p.awsProvider.GetS3Client(),
		p.apiClient,
		exec.CommandContext,
		p.auditLogsBucketName,
		p.awsProvider.GetInstanceID(),
		p.logger,
	)
}

// GetCredentialsManager implements [openbaotypes.OpenBaoCloudProvider].
func (p *Provider) GetCredentialsManager() openbaotypes.CredentialsManager {
	return NewCredentialsManager(p.awsProvider.GetSecretsManagerClient(), p.rootCredentialsSecretName)
}
