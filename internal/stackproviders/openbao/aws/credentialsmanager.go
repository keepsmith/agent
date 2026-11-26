// SPDX-License-Identifier: MPL-2.0

//go:build aws && openbao

package aws

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"

	openbaotypes "github.com/keepsmith/agent/internal/stackproviders/openbao/types"
)

// CredentialsManagerSecretsManagerClient is the subset of the AWS Secrets
// Manager API used by [CredentialsManager].
type CredentialsManagerSecretsManagerClient interface {
	DescribeSecret(ctx context.Context, params *secretsmanager.DescribeSecretInput, optFns ...func(*secretsmanager.Options)) (*secretsmanager.DescribeSecretOutput, error)
	UpdateSecretVersionStage(ctx context.Context, params *secretsmanager.UpdateSecretVersionStageInput, optFns ...func(*secretsmanager.Options)) (*secretsmanager.UpdateSecretVersionStageOutput, error)
}

// CredentialsManager implements [openbaotypes.CredentialsManager] using AWS
// Secrets Manager.
type CredentialsManager struct {
	client     CredentialsManagerSecretsManagerClient
	secretName string
}

// NewCredentialsManager returns a new CredentialsManager backed by AWS Secrets
// Manager.
func NewCredentialsManager(client CredentialsManagerSecretsManagerClient, secretName string) openbaotypes.CredentialsManager {
	return &CredentialsManager{client: client, secretName: secretName}
}

// CurrentVersionID returns the AWSCURRENT version ID of the configured secret.
func (m *CredentialsManager) CurrentVersionID(ctx context.Context) (string, error) {
	out, err := m.client.DescribeSecret(ctx, &secretsmanager.DescribeSecretInput{
		SecretId: aws.String(m.secretName),
	})
	if err != nil {
		return "", fmt.Errorf("describe secret: %w", err)
	}

	for versionID, stages := range out.VersionIdsToStages {
		for _, stage := range stages {
			if stage == "AWSCURRENT" {
				return versionID, nil
			}
		}
	}

	return "", fmt.Errorf("no AWSCURRENT version found for secret %q", m.secretName)
}

// RestoreVersion moves the AWSCURRENT staging label to the given version,
// shifting the previous AWSCURRENT to AWSPREVIOUS automatically.
func (m *CredentialsManager) RestoreVersion(ctx context.Context, versionID string) error {
	current, err := m.CurrentVersionID(ctx)
	if err != nil {
		return fmt.Errorf("current version: %w", err)
	}

	if current == versionID {
		return nil
	}

	if _, err := m.client.UpdateSecretVersionStage(ctx, &secretsmanager.UpdateSecretVersionStageInput{
		SecretId:            aws.String(m.secretName),
		VersionStage:        aws.String("AWSCURRENT"),
		MoveToVersionId:     aws.String(versionID),
		RemoveFromVersionId: aws.String(current),
	}); err != nil {
		return fmt.Errorf("update secret version stage: %w", err)
	}

	return nil
}
