//go:build aws && openbao

package aws

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"os/exec"
	"time"

	"github.com/stackforger/agent/internal/curlargs"
	"github.com/stackforger/agent/internal/stackproviders/openbao/httpclient"
	openbaosigning "github.com/stackforger/agent/internal/stackproviders/openbao/signing"
	openbaotypes "github.com/stackforger/agent/internal/stackproviders/openbao/types"
	"github.com/stackforger/agent/internal/types"
)

const (
	defaultUpgradeNodeHealthInterval  = 10 * time.Second
	defaultUpgradeNodeHealthThreshold = time.Minute
	defaultUpgradeNodeHealthTimeout   = 5 * time.Minute
)

// UpgradeClient is a client that upgrades OpenBao on EC2.
type UpgradeClient struct {
	httpClient    openbaotypes.OpenBaoHTTPClient
	authenticator openbaotypes.Authenticator
	cfg           openbaotypes.Config
	commandFunc   types.CommandFunc
	logger        *slog.Logger
}

// NewUpgradeClient returns a new UpgradeClient.
func NewUpgradeClient(
	httpClient openbaotypes.OpenBaoHTTPClient,
	authenticator openbaotypes.Authenticator,
	cfg openbaotypes.Config,
	buildCmd types.CommandFunc,
	logger *slog.Logger,
) *UpgradeClient {
	return &UpgradeClient{
		httpClient:    httpClient,
		authenticator: authenticator,
		cfg:           cfg,
		commandFunc:   workDirCommandFunc(buildCmd),
		logger:        logger,
	}
}

// Upgrade upgrades the current node.
func (c *UpgradeClient) Upgrade(ctx context.Context, params openbaotypes.UpgradeParams) error {
	logger := c.logger.With("process", "upgrade", "target_version", params.TargetVersion)

	if err := os.MkdirAll(workDir, 0740); err != nil {
		return fmt.Errorf("make work dir: %w", err)
	}
	defer func() {
		os.RemoveAll(workDir) //nolint:errcheck
	}()

	if err := c.stopOpenBao(ctx, logger); err != nil {
		return fmt.Errorf("stop OpenBao service: %w", err)
	}

	if err := c.upgradeOpenBao(ctx, params, logger); err != nil {
		return fmt.Errorf("upgrade OpenBao: %w", err)
	}

	if err := c.startOpenBao(ctx, logger); err != nil {
		return fmt.Errorf("stop OpenBao service: %w", err)
	}

	if err := c.waitForHealthyNode(ctx, logger); err != nil {
		return fmt.Errorf("wait for healthy node: %w", err)
	}

	logger.Info("Upgrade completed")

	return nil
}

func (c *UpgradeClient) stopOpenBao(ctx context.Context, logger *slog.Logger) error {
	uri, err := url.Parse(c.cfg.ServerAddr)
	if err != nil {
		return fmt.Errorf("parse URI: %w", err)
	}

	logger.Info("Stopping OpenBao service", "port", uri.Port())

	cmd := c.commandFunc(ctx, "sudo", "systemctl", "stop", "openbao")
	if err := c.runCmd(cmd); err != nil {
		return fmt.Errorf("stop service: %w", err)
	}

	checkOpenBaoUnavailable := func() error {
		ln, err := net.Listen("tcp", fmt.Sprintf(":%s", uri.Port()))
		if err != nil {
			return err
		}
		defer ln.Close() //nolint:errcheck

		return nil
	}
	if err := waitFor(
		ctx,
		checkOpenBaoUnavailable,
		5*time.Second,
		12,
		logger,
	); err != nil {
		return fmt.Errorf("check service stopped: %w", err)
	}

	return nil
}

func (c *UpgradeClient) startOpenBao(ctx context.Context, logger *slog.Logger) error {
	logger.Info("Starting OpenBao service")

	cmd := c.commandFunc(ctx, "sudo", "systemctl", "start", "openbao")
	if err := c.runCmd(cmd); err != nil {
		return fmt.Errorf("start service: %w", err)
	}

	return nil
}

func (c *UpgradeClient) upgradeOpenBao(ctx context.Context, params openbaotypes.UpgradeParams, logger *slog.Logger) error {
	logger.Info("Installing OpenBao service")

	debFilename := fmt.Sprintf("openbao_%s.deb", params.TargetVersion)
	cmd := c.commandFunc(ctx,
		"curl",
		curlargs.New(
			openBaoGithubBaseURL+params.GitHubDownloadPath,
			curlargs.WithOutput(debFilename),
		)...,
	)
	if err := c.runCmd(cmd); err != nil {
		return fmt.Errorf("fetch deb: %w", err)
	}

	sigURL := openBaoGithubBaseURL + params.GitHubDownloadPath + ".gpgsig"
	if err := openbaosigning.VerifyDeb(ctx, c.commandFunc, logger, workDir, debFilename, sigURL); err != nil {
		return fmt.Errorf("verify deb: %w", err)
	}

	// Remove the old bao installation, if it exists.
	// Probably only required due to the package naming change in v2.5.0.
	cmd = c.commandFunc(ctx, "sudo", "apt-get", "-o", "DPkg::Lock::Timeout=300", "remove", "-y", "bao")
	if err := c.runCmd(cmd); err != nil {
		logger.Warn("Error removing package", "err", err)
	}

	// Installing the deb restarts the OpenBao service with the new version.
	cmd = c.commandFunc(ctx, "sudo", "apt-get", "-o", "DPkg::Lock::Timeout=300", "install", "-y", "./"+debFilename)
	if err := c.runCmd(cmd); err != nil {
		return fmt.Errorf("install deb: %w", err)
	}

	return nil
}

func (c *UpgradeClient) waitForHealthyNode(ctx context.Context, logger *slog.Logger) error {
	ctx, cancel := context.WithTimeout(ctx, cmp.Or(c.cfg.Upgrade.NodeHealthTimeout, defaultUpgradeNodeHealthTimeout))
	defer cancel()

	ticker := time.NewTicker(cmp.Or(c.cfg.Upgrade.NodeHealthInterval, defaultUpgradeNodeHealthInterval))
	defer ticker.Stop()

	threshold := cmp.Or(c.cfg.Upgrade.NodeHealthThreshold, defaultUpgradeNodeHealthThreshold)

	var attempt int
	var healthySince time.Time

	for {
		select {
		case <-ticker.C:
			attempt++

			health, err := httpclient.GetHealth(ctx, c.cfg.ServerAddr, c.httpClient)
			if err != nil {
				logger.Warn("Node health check failed", "err", err, "attempt", attempt, "timeout", defaultUpgradeNodeHealthTimeout)
				healthySince = time.Time{}
				continue
			}

			if !health.Initialized || health.Sealed {
				logger.Warn("Node health check failed", "initialized", health.Initialized, "sealed", health.Sealed)
				healthySince = time.Time{}
				continue
			}

			token, err := c.authenticator.Authenticate(ctx, openbaotypes.AuthenticatorRoleClusterOperator, openbaotypes.AuthenticatorMountClusterOperator)
			if err != nil {
				logger.Warn("Unable to authenticate with OpenBao server", "err", err, "attempt", attempt, "timeout", defaultUpgradeNodeHealthTimeout)
				healthySince = time.Time{}
				continue
			}

			raftState, err := httpclient.GetRaftState(ctx, c.cfg.ServerAddr, token, c.httpClient)
			if err != nil {
				logger.Warn("Node raft state check failed", "err", err, "attempt", attempt, "timeout", defaultUpgradeNodeHealthTimeout)
				healthySince = time.Time{}
				continue
			}

			if !raftState.Data.Healthy {
				logger.Warn("Raft cluster state not reporting as healthy", "err", err, "attempt", attempt, "timeout", defaultUpgradeNodeHealthTimeout)
				healthySince = time.Time{}
				continue
			}

			if healthySince.IsZero() {
				healthySince = time.Now()
			}

			healthyFor := time.Since(healthySince)
			if healthyFor < threshold {
				logger.Info("Node appears healthy, waiting for healthy threshold", "healthy_for", healthyFor, "threshold", defaultUpgradeNodeHealthThreshold)
				continue
			}

			logger.Info("Health check succeeded")
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (c *UpgradeClient) runCmd(cmd *exec.Cmd) error {
	if output, err := cmd.CombinedOutput(); err != nil {
		var exitCode *int
		if cmd.ProcessState != nil {
			exitCodeVal := cmd.ProcessState.ExitCode()
			exitCode = &exitCodeVal
		}
		c.logger.Error("Command failed", "name", cmd.Path, "args", cmd.Args, "exit_code", exitCode, "output", string(output))
		return fmt.Errorf("run command: %w", err)
	}

	return nil
}
