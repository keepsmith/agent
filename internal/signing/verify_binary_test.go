package signing_test

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stackforger/agent/internal/signing"
	"github.com/stackforger/agent/internal/types"
)

func TestVerifyBinary(t *testing.T) {
	testCases := []struct {
		name    string
		cmdFunc types.CommandFunc
		wantErr string
	}{
		{
			name:    "success",
			cmdFunc: binarySuccessCommand,
		},
		{
			name:    "sig fetch failure",
			cmdFunc: binaryFailCurlCommand,
			wantErr: "fetch signature: exit status 1: curl: fetch failed",
		},
		{
			name:    "verify failure",
			cmdFunc: binaryFailGPGVerifyCommand,
			wantErr: "verify signature: exit status 1: gpg: bad signature",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			workDir := t.TempDir()
			require.NoError(t, os.WriteFile(workDir+"/stackforger-agent", []byte("binary"), 0600))

			err := signing.VerifyBinary(
				t.Context(),
				tc.cmdFunc,
				slog.New(slog.DiscardHandler),
				workDir,
				"stackforger-agent",
				"https://example.com/stackforger-agent.sig",
			)

			if tc.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.EqualError(t, err, tc.wantErr)
			}
		})
	}
}

func binarySuccessCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	cs := []string{"-test.run=TestVerifyBinaryHelperProcess", "--", name}
	cs = append(cs, args...)
	cmd := exec.CommandContext(ctx, os.Args[0], cs...) //nolint:gosec
	cmd.Env = []string{"GO_WANT_HELPER_PROCESS=1", "HELPER_MODE=success"}
	return cmd
}

func binaryFailCurlCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	cs := []string{"-test.run=TestVerifyBinaryHelperProcess", "--", name}
	cs = append(cs, args...)
	cmd := exec.CommandContext(ctx, os.Args[0], cs...) //nolint:gosec
	cmd.Env = []string{"GO_WANT_HELPER_PROCESS=1", "HELPER_MODE=fail_curl"}
	return cmd
}

func binaryFailGPGVerifyCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	cs := []string{"-test.run=TestVerifyBinaryHelperProcess", "--", name}
	cs = append(cs, args...)
	cmd := exec.CommandContext(ctx, os.Args[0], cs...) //nolint:gosec
	cmd.Env = []string{"GO_WANT_HELPER_PROCESS=1", "HELPER_MODE=fail_gpg_verify"}
	return cmd
}

func TestVerifyBinaryHelperProcess(*testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}

	args := os.Args
	for i, a := range args {
		if a == "--" {
			args = args[i+1:]
			break
		}
	}
	if len(args) == 0 {
		os.Exit(0)
	}

	mode := os.Getenv("HELPER_MODE")
	cmdName := args[0]
	cmdArgs := args[1:]

	switch mode {
	case "fail_curl":
		if cmdName == "curl" {
			os.Stderr.WriteString("curl: fetch failed") //nolint:errcheck
			os.Exit(1)
		}
	case "fail_gpg_verify":
		if cmdName == "gpg" {
			for _, a := range cmdArgs {
				if a == "--verify" {
					os.Stderr.WriteString("gpg: bad signature") //nolint:errcheck
					os.Exit(1)
				}
			}
		}
	}

	os.Exit(0)
}
