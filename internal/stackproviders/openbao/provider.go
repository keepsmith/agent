package openbao

import (
	"context"
	"fmt"
	"log/slog"
	"os"

	"github.com/stackforger/agent/internal/cloudproviders/aws"
	openbaoaws "github.com/stackforger/agent/internal/stackproviders/openbao/aws"
	openbaotypes "github.com/stackforger/agent/internal/stackproviders/openbao/types"
	"github.com/stackforger/agent/internal/types"
)

// Authenticator authenticates using ambient cloud credentials.
type Authenticator func(ctx context.Context, role string, mount string) (string, error)

// Provider is an OpenBao provider.
type Provider struct {
	cloudProvider types.CloudProvider
	actionHandler types.ActionHandler
}

// NewProvider builds a new *Provider.
func NewProvider(cloudProvider types.CloudProvider, logger *slog.Logger) (*Provider, error) {
	serverAddr := os.Getenv("BAO_ADDR")
	if serverAddr == "" {
		return nil, fmt.Errorf("missing BAO_ADDR")
	}

	caCertPath := os.Getenv("BAO_CACERT")
	if caCertPath == "" {
		return nil, fmt.Errorf("missing BAO_CACERT")
	}

	cfg := openbaotypes.Config{
		ServerAddr: serverAddr,
		CACertPath: caCertPath,
	}

	httpClient := NewClient(caCertPath)

	var openBaoCloudProvider openbaotypes.OpenBaoCloudProvider
	switch cp := cloudProvider.(type) {
	case *aws.Provider:
		ocp, err := openbaoaws.NewAWSOpenBaoProvider(cp, logger)
		if err != nil {
			return nil, fmt.Errorf("build AWS OpenBao provider: %w", err)
		}
		openBaoCloudProvider = ocp
	default:
		return nil, fmt.Errorf("unsupported cloud provider: %s", cp.Name())
	}

	actionHandler, err := NewActionHandler(
		openBaoCloudProvider.GetAuthenticator(httpClient, cfg),
		openBaoCloudProvider.GetSnapshotClient(),
		httpClient,
		cfg,
		logger,
	)
	if err != nil {
		return nil, fmt.Errorf("new action handler: %w", err)
	}

	return &Provider{
		actionHandler: actionHandler,
		cloudProvider: cloudProvider,
	}, nil
}

// GetActionHandler returns an ActionHandler.
func (p *Provider) GetActionHandler() types.ActionHandler {
	return p.actionHandler
}
