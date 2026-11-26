// SPDX-License-Identifier: MPL-2.0

//go:build openbao && local

package openbao

import (
	"fmt"
	"log/slog"

	"github.com/keepsmith/agent/internal/cloudproviders/local"
	openbaolocal "github.com/keepsmith/agent/internal/stackproviders/openbao/local"
	openbaotypes "github.com/keepsmith/agent/internal/stackproviders/openbao/types"
	"github.com/keepsmith/agent/internal/types"
)

func buildOpenBaoCloudProvider(
	cp types.CloudProvider,
	_ openbaotypes.OpenBaoHTTPClient,
	_ openbaotypes.APIClient,
	_ openbaotypes.Config,
	logger *slog.Logger,
) (openbaotypes.OpenBaoCloudProvider, error) {
	localProvider, ok := cp.(*local.Provider)
	if !ok {
		return nil, fmt.Errorf("build OpenBao cloud provider: expected *local.Provider, got %T", cp)
	}

	ocp, err := openbaolocal.NewProvider(localProvider, logger)
	if err != nil {
		return nil, fmt.Errorf("new provider: %w", err)
	}

	return ocp, nil
}
