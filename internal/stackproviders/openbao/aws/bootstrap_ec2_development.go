//go:build aws && openbao && development

package aws

import (
	"context"
	"fmt"
)

// developmentBuildParams holds parameters only present in development builds.
//
//   - Tailscale enables communication between Stackforger nodes and a
//     locally-hosted control plane. It is not included in non-development builds.
type developmentBuildParams struct {
	TailscaleInstall bool   `env:"TAILSCALE_INSTALL" optional:"true"`
	TailscaleAuthKey string `env:"TAILSCALE_AUTH_KEY" optional:"true"`
}

func (b *EC2Bootstrapper) maybeInstallDevelopmentExtras(ctx context.Context) error {
	if !b.params.TailscaleInstall {
		return nil
	}

	cmd := b.buildCmd(ctx,
		"sh",
		"-c",
		`curl --retry 24 --retry-delay 5 --retry-all-errors --fail --silent --show-error --location "https://tailscale.com/install.sh" | sh`,
	)
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("install tailscale: %w", err)
	}

	cmd = b.buildCmd(ctx,
		"tailscale",
		"up",
		"--timeout", "5m",
		"--auth-key", b.params.TailscaleAuthKey,
	)
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("tailscale up: %w", err)
	}

	return nil
}
