// SPDX-License-Identifier: MPL-2.0

//go:build aws && openbao

package aws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	secretsmanagertypes "github.com/aws/aws-sdk-go-v2/service/secretsmanager/types"

	"github.com/keepsmith/agent/internal/types"
)

// OpenBaoCAStore is a store for the OpenBao cluster certificate authority.
type OpenBaoCAStore struct {
	secretsManagerClient SecretsManagerClient
	secretName           string
	buildCmd             types.CommandFunc
	workDir              string
	logger               *slog.Logger
}

// NewOpenBaoCAStore returns a new [*OpenBaoCAStore] backed by AWS
// SecretsManager and using the provided secretName.
func NewOpenBaoCAStore(
	secretsManagerClient SecretsManagerClient,
	secretName string,
	buildCmd types.CommandFunc,
	workDir string,
	logger *slog.Logger,
) *OpenBaoCAStore {
	return &OpenBaoCAStore{
		secretsManagerClient: secretsManagerClient,
		secretName:           secretName,
		buildCmd:             buildCmd,
		workDir:              workDir,
		logger:               logger,
	}
}

// OpenBaoCASecret is the JSON payload stored in Secrets Manager.
type OpenBaoCASecret struct {
	CACertPEM string `json:"ca_cert_pem"`
	CAKeyPEM  string `json:"ca_key_pem"`
}

// Get returns true with the stored CA, or false if the secret does not exist.
func (s *OpenBaoCAStore) Get(ctx context.Context) (*OpenBaoCASecret, bool, error) {
	out, err := s.secretsManagerClient.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{
		SecretId: aws.String(s.secretName),
	})
	if err != nil {
		if _, ok := errors.AsType[*secretsmanagertypes.ResourceNotFoundException](err); ok {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("get secret value: %w", err)
	}

	var ca OpenBaoCASecret
	if err := json.Unmarshal([]byte(aws.ToString(out.SecretString)), &ca); err != nil {
		return nil, false, fmt.Errorf("unmarshal CA secret: %w", err)
	}

	return &ca, true, nil
}

// Store persists an OpenBao CA. If there is a pre-existing CA, it may return
// that instead of the provided certpair.
func (s *OpenBaoCAStore) Store(ctx context.Context, caCertPEM, caKeyPEM string) (*OpenBaoCASecret, error) {
	candidate := OpenBaoCASecret{CACertPEM: caCertPEM, CAKeyPEM: caKeyPEM}
	candidateBytes, err := json.Marshal(candidate)
	if err != nil {
		return nil, fmt.Errorf("marshal CA secret: %w", err)
	}

	_, err = s.secretsManagerClient.CreateSecret(ctx, &secretsmanager.CreateSecretInput{
		Name:         aws.String(s.secretName),
		SecretString: aws.String(string(candidateBytes)),
	})
	if err != nil {
		if _, ok := errors.AsType[*secretsmanagertypes.ResourceExistsException](err); ok {
			s.logger.Info("Found existing OpenBao CA")
			ca, ok, err := s.Get(ctx)
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, errors.New("unexpected failure to fetch secret that exists")
			}
			return ca, nil
		}

		if _, ok := errors.AsType[*secretsmanagertypes.InvalidRequestException](err); ok {
			s.logger.Warn("OpenBao CA secret scheduled for deletion, restoring", "secret_name", s.secretName)

			if _, err := s.secretsManagerClient.RestoreSecret(ctx, &secretsmanager.RestoreSecretInput{
				SecretId: aws.String(s.secretName),
			}); err != nil {
				return nil, fmt.Errorf("restore CA secret: %w", err)
			}
			ca, ok, err := s.Get(ctx)
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, errors.New("unexpected failure to fetch secret that has been restored")
			}
			return ca, nil
		}

		return nil, fmt.Errorf("create CA secret: %w", err)
	}

	return &candidate, nil
}

// Generate generates a self-signed cluster certificate authority. Returns the
// certificate and key, or an error. The caller should attempt to persist the
// certpair using [*OpenBaoCAStore.Store].
func (s *OpenBaoCAStore) Generate(ctx context.Context) (string, string, error) {
	cmd := s.buildCmd(ctx, "openssl", "genrsa", "-out", "ca.key", "4096")
	if err := s.runCmd(cmd); err != nil {
		return "", "", fmt.Errorf("generate ca.key: %w", err)
	}

	cmd = s.buildCmd(ctx,
		"openssl",
		"req",
		"-x509",
		"-new",
		"-nodes",
		"-key", "ca.key",
		"-sha256",
		"-days", "3650",
		"-subj", "/CN=openbao-cluster-ca",
		"-addext", "basicConstraints=critical,CA:TRUE",
		"-addext", "keyUsage=critical,keyCertSign,cRLSign",
		"-out", "ca.crt",
	)
	if err := s.runCmd(cmd); err != nil {
		return "", "", fmt.Errorf("generate ca.crt: %w", err)
	}

	caCertPEM, err := os.ReadFile(filepath.Join(s.workDir, "ca.crt"))
	if err != nil {
		return "", "", fmt.Errorf("read ca.crt: %w", err)
	}

	caKeyPEM, err := os.ReadFile(filepath.Join(s.workDir, "ca.key"))
	if err != nil {
		return "", "", fmt.Errorf("read ca.key: %w", err)
	}

	return string(caCertPEM), string(caKeyPEM), nil
}

// WriteFiles writes the CA cert and key into the work directory for consumption
// by server-cert generation.
func (s *OpenBaoCAStore) WriteFiles(caCertPEM, caKeyPEM string) error {
	if err := os.WriteFile(filepath.Join(s.workDir, "ca.crt"), []byte(caCertPEM), 0600); err != nil {
		return fmt.Errorf("write ca.crt: %w", err)
	}
	if err := os.WriteFile(filepath.Join(s.workDir, "ca.key"), []byte(caKeyPEM), 0600); err != nil {
		return fmt.Errorf("write ca.key: %w", err)
	}

	return nil
}

func (s *OpenBaoCAStore) runCmd(cmd *exec.Cmd) error {
	if output, err := cmd.CombinedOutput(); err != nil {
		var exitCode *int
		if cmd.ProcessState != nil {
			exitCodeVal := cmd.ProcessState.ExitCode()
			exitCode = &exitCodeVal
		}
		s.logger.Error("Command failed", "name", cmd.Path, "args", cmd.Args, "exit_code", exitCode, "output", string(output))
		return fmt.Errorf("run command: %w", err)
	}

	return nil
}
