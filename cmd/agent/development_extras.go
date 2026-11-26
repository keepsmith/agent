// SPDX-License-Identifier: MPL-2.0

//go:build development

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
)

// maybeInstallDevelopmentExtras installs extra software for development builds
// only. This function is only called if build tags include `development`, which
// is not the case for public releases.
func maybeInstallDevelopmentExtras(ctx context.Context) error {
	if os.Getenv("TAILSCALE_INSTALL") != "true" {
		return nil
	}

	curlCmd := `curl --retry 24 --retry-delay 5 --retry-all-errors --fail --silent --show-error --location "https://tailscale.com/install.sh" -o tailscale-install.sh && sh tailscale-install.sh`
	if err := exec.CommandContext(ctx, "sh", "-c", curlCmd).Run(); err != nil {
		return fmt.Errorf("install tailscale: %w", err)
	}

	upCmd := exec.CommandContext(ctx, "tailscale", "up", "--timeout", "5m", "--auth-key", os.Getenv("TAILSCALE_AUTH_KEY")) //nolint:gosec // Intentionally passing TAILSCALE_AUTH_KEY
	if err := upCmd.Run(); err != nil {
		return fmt.Errorf("tailscale up: %w", err)
	}

	return nil
}
