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

	"github.com/stackforger/agent/internal/types"
)

func workDirCommandFunc(commandFunc types.CommandFunc) types.CommandFunc {
	return func(ctx context.Context, name string, args ...string) *exec.Cmd {
		cmd := commandFunc(ctx, name, args...)
		cmd.Dir = workDir
		cmd.Env = os.Environ()
		return cmd
	}
}

// waitFor repeatedly tries to call fn, waiting for duration interval in the
// case of a non-nil error.
func waitFor(
	ctx context.Context,
	fn func() error,
	interval time.Duration,
	maxAttempts int,
	logger *slog.Logger,
) error {
	for i := range maxAttempts {
		err := fn()
		if err != nil {
			if i < maxAttempts {
				logger.Info("Failed to call function", "err", err, "attempt", i+1, "max_attempts", maxAttempts)

				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(interval):
				}

				continue
			}

			return err
		}

		break
	}

	return nil
}

// waitForCommand tries to execute an [*exec.Cmd], returned by cmdFunc, until it
// returns an acceptableExitCode. In the case of a failed attempt, it will wait
// for the duration of waitFor before retrying.
func waitForCommand(
	ctx context.Context,
	cmdFunc func() *exec.Cmd,
	acceptableExitCodes []int,
	waitFor time.Duration,
	logger *slog.Logger,
) error {
	const maxAttempts = 30
	for range maxAttempts {
		cmd := cmdFunc()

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

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(waitFor):
		}
	}

	return errors.New("command did not return an acceptable exit code")
}
