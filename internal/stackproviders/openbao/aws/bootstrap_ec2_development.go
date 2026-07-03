//go:build aws && openbao && development

package aws

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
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

	curlCmd := `curl --retry 24 --retry-delay 5 --retry-all-errors --fail --silent --show-error --location "https://tailscale.com/install.sh" -o tailscale-install.sh && sh tailscale-install.sh`

	if err := waitForCommand(
		ctx,
		func() *exec.Cmd {
			return b.buildCmd(ctx, "sh", "-c", curlCmd)
		},
		[]int{0},
		10*time.Second,
		b.logger,
	); err != nil {
		return fmt.Errorf("install tailscale: %w", err)
	}

	upCmd := b.buildCmd(ctx,
		"tailscale",
		"up",
		"--timeout", "5m",
		"--auth-key", b.params.TailscaleAuthKey,
	)
	if err := b.runCmd(upCmd); err != nil {
		return fmt.Errorf("tailscale up: %w", err)
	}

	return nil
}

func (b *EC2Bootstrapper) extraOpenBaoServerAltDNSNames(ctx context.Context) ([]string, error) {
	if !b.params.TailscaleInstall {
		return nil, nil
	}

	cmd := b.buildCmd(ctx,
		"sh",
		"-c",
		`tailscale status --self | head -n1 | awk '{print $2}'`,
	)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("tailscale status: %w", err)
	}

	return []string{strings.TrimSpace(string(output))}, nil
}
