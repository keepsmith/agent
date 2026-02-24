//go:build aws && openbao

package aws

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"slices"
	"time"
)

// CommandFunc is a function that returns an [*exec.Cmd], like
// [exec.CommandContext].
type CommandFunc func(context.Context, string, ...string) *exec.Cmd

func workDirCommandFunc(commandFunc CommandFunc) CommandFunc {
	return func(ctx context.Context, name string, args ...string) *exec.Cmd {
		cmd := commandFunc(ctx, name, args...)
		cmd.Dir = workDir
		cmd.Env = os.Environ()
		return cmd
	}
}

func waitFor(fn func() error, interval time.Duration, maxAttempts int, logger *slog.Logger) error {
	for i := range maxAttempts {
		err := fn()
		if err != nil {
			if i < maxAttempts {
				logger.Info("Failed to call function", "err", err, "attempt", i+1, "max_attempts", maxAttempts)
				time.Sleep(interval)
				continue
			}

			return err
		}

		break
	}

	return nil
}

func waitForCommand(cmd *exec.Cmd, acceptableExitCodes []int, logger *slog.Logger) error {
	const maxAttempts = 30
	for range maxAttempts {
		var exitCode int
		err := cmd.Run()
		if err != nil {
			logger.Error("Command did not succeed", "cmd", cmd.Path, "err", err)
		}
		if cmd.ProcessState == nil {
			return fmt.Errorf("run command: %w", err)
		}
		exitCode = cmd.ProcessState.ExitCode()
		if slices.Contains(acceptableExitCodes, exitCode) {
			return nil
		}

		logger.Debug("Command unsuccessful, will retry", "exit_code", exitCode, "acceptable_exit_codes", acceptableExitCodes)
		time.Sleep(5 * time.Second)
	}

	return errors.New("command did not return an acceptable exit code")
}
