// SPDX-License-Identifier: MPL-2.0

//go:build aws && openbao

package openbao

import (
	"fmt"
	"log/slog"

	"github.com/keepsmith/agent/internal/cloudproviders/aws"
	openbaoaws "github.com/keepsmith/agent/internal/stackproviders/openbao/aws"
	openbaotypes "github.com/keepsmith/agent/internal/stackproviders/openbao/types"
	"github.com/keepsmith/agent/internal/types"
)

func buildOpenBaoCloudProvider(
	cp types.CloudProvider,
	httpClient openbaotypes.OpenBaoHTTPClient,
	apiClient openbaotypes.APIClient,
	cfg openbaotypes.Config,
	logger *slog.Logger,
) (openbaotypes.OpenBaoCloudProvider, error) {
	awsProvider, ok := cp.(*aws.Provider)
	if !ok {
		return nil, fmt.Errorf("build OpenBao cloud provider: expected *aws.Provider, got %T", cp)
	}
	ocp, err := openbaoaws.NewProvider(awsProvider, httpClient, apiClient, cfg, logger)
	if err != nil {
		return nil, fmt.Errorf("new provider: %w", err)
	}

	return ocp, nil
}
