package agent

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/stackforger/agent/internal/buildinfo"
	"github.com/stackforger/agent/internal/curlargs"
	agentv1 "github.com/stackforger/agent/internal/generated/grpc/agent/v1"
	"github.com/stackforger/agent/internal/signing"
	"github.com/stackforger/agent/internal/types"
)

// pendingCompleteEnvVar is the environment variable used to pass a command ID
// across an exec boundary so the restarted process can complete it.
const pendingCompleteEnvVar = "STACKFORGER_UPGRADE_COMPLETE_COMMAND_ID"

// upgradeAgent downloads the binary at url, and a GPG signature at {{url}}.sig.
// It then verifies the downloaded binary using Stackforger's GPG public key. If
// verification succeeds, it proceeds to atomically overwrite the current binary
// and os.Exec into a new process.
//
// commandID is injected into the new process's environment so that
// [completeUpgradeIfPending] can mark the command complete after the restart.
//
// Note that in the success case - this function never returns.
func upgradeAgent(
	ctx context.Context,
	url string,
	commandID string,
	commandFunc types.CommandFunc,
	logger *slog.Logger,
) error {
	// First, download the unverified binary to a temporary directory.
	tempDir, err := os.MkdirTemp("", "upgrade-agent")
	if err != nil {
		return fmt.Errorf("mkdir temp: %w", err)
	}
	defer os.RemoveAll(tempDir) //nolint:errcheck

	fname := fmt.Sprintf("stackforger-agent-%d", time.Now().Unix())
	updatedBinary := filepath.Join(tempDir, fname)
	curlCmd := commandFunc(
		ctx,
		"curl",
		curlargs.New(
			url,
			curlargs.WithOutput(updatedBinary),
		)...,
	)
	if out, err := curlCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("fetch signature: %w: %s", err, out)
	}

	// Verify the downloaded binary.
	sigURL := url + ".sig"
	if err = signing.VerifyBinary(ctx, commandFunc, logger, tempDir, updatedBinary, sigURL); err != nil {
		return fmt.Errorf("verify agent: %w", err)
	}

	// Now, we can move it into the main executable path ready for an atomic move.
	execPath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("get executuable: %w", err)
	}
	execPath, err = filepath.EvalSymlinks(execPath)
	if err != nil {
		return fmt.Errorf("follow symbolic links: %w", err)
	}

	destPath := filepath.Join(filepath.Dir(execPath), fname)
	cmd := commandFunc(ctx,
		"install",
		"-m", "0755",
		"-o", "stackforger",
		"-g", "stackforger",
		updatedBinary,
		destPath,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("install agent binary: %w: %s", err, out)
	}
	updatedBinary = destPath

	// Finally, perform the atomic move followed by exec.
	if err := os.Rename(updatedBinary, execPath); err != nil {
		return err
	}

	logger.Info("Executing updated binary", "url", url)
	env := append(os.Environ(), pendingCompleteEnvVar+"="+commandID)
	return syscall.Exec(execPath, os.Args, env) //nolint:gosec // execPath is safe.
}

// completeUpgradeIfPending checks for a pending command completion left by a
// previous self-upgrade exec and, if found, marks it complete via the API.
func completeUpgradeIfPending(ctx context.Context, apiClient types.APIClient, logger *slog.Logger) {
	commandID := os.Getenv(pendingCompleteEnvVar)
	if commandID == "" {
		return
	}
	os.Unsetenv(pendingCompleteEnvVar) //nolint:errcheck

	if _, err := apiClient.CompleteCommand(ctx, &agentv1.CompleteCommandRequest{
		CommandId: commandID,
		Labels:    map[string]string{"agent_version": buildinfo.String()},
	}); err != nil {
		logger.Error("Failed to complete upgrade command after restart", "command_id", commandID, "err", err)
		return
	}

	logger.Info("Upgraded agent successfully", "command_id", commandID)
}
