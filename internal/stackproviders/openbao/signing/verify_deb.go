//go:build openbao

// Package signing provides utilities for verifying OpenBao release artifacts.
package signing

import (
	"context"
	_ "embed"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/stackforger/agent/internal/types"
)

//go:embed keys/openbao.asc
var openbaoPubKey []byte

// VerifyDeb downloads the GPG signature for a downloaded OpenBao .deb file and
// verifies it against the embedded OpenBao public key. workDir is used as the GPG
// homedir and must already exist. sigURL is the full URL of the .deb.gpgsig file.
// debFile is the local filename of the .deb relative to workDir.
func VerifyDeb(ctx context.Context, commandFunc types.CommandFunc, logger *slog.Logger, workDir, debFile, sigURL string) error {
	keyFile := filepath.Join(workDir, "openbao.asc")
	if err := os.WriteFile(keyFile, openbaoPubKey, 0600); err != nil {
		return fmt.Errorf("write public key: %w", err)
	}

	if out, err := commandFunc(ctx, "gpg", "--homedir", workDir, "--import", keyFile).CombinedOutput(); err != nil {
		return fmt.Errorf("import public key: %w: %s", err, out)
	}

	sigFile := debFile + ".gpgsig"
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

	if out, err := commandFunc(ctx, "gpg", "--homedir", workDir, "--verify", sigFile, debFile).CombinedOutput(); err != nil {
		return fmt.Errorf("verify signature: %w: %s", err, out)
	}

	logger.Info("Verified OpenBao signature", "file", debFile)
	return nil
}
