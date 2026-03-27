// Package signing provides utilities for verifying Stackforger binary signatures.
package signing

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/stackforger/agent/internal/types"
)

// VerifyBinary downloads the detached GPG signature for a binary and verifies
// it against the embedded Stackforger public key. workDir is used as the GPG
// homedir and must already exist. binaryFile is the local filename of the
// binary relative to workDir. sigURL is the full URL of the .sig file.
func VerifyBinary(ctx context.Context, commandFunc types.CommandFunc, logger *slog.Logger, workDir, binaryFile, sigURL string) error {
	keyFile := filepath.Join(workDir, "stackforger.asc")
	if err := os.WriteFile(keyFile, pubKey, 0600); err != nil {
		return fmt.Errorf("write public key: %w", err)
	}

	if out, err := commandFunc(ctx, "gpg", "--homedir", workDir, "--import", keyFile).CombinedOutput(); err != nil {
		return fmt.Errorf("import public key: %w: %s", err, out)
	}

	sigFile := binaryFile + ".sig"
	if out, err := commandFunc(ctx,
		"curl",
		"--retry", "5",
		"--retry-delay", "5",
		"--retry-all-errors",
		"--fail",
		"--silent",
		"--show-error",
		"--location",
		"--output", sigFile,
		sigURL,
	).CombinedOutput(); err != nil {
		return fmt.Errorf("fetch signature: %w: %s", err, out)
	}

	out, err := commandFunc(ctx, "gpg", "--quiet", "--homedir", workDir, "--verify", sigFile, binaryFile).CombinedOutput()
	if err != nil {
		return fmt.Errorf("verify signature: %w: %s", err, out)
	}

	logger.Info("Verified Stackforger binary signature", "file", binaryFile, "gpg_output", strings.TrimSpace(string(out)))
	return nil
}
