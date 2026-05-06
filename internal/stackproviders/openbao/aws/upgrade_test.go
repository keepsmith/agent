//go:build aws && openbao

package aws_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/stackforger/agent/internal/generated/mocks"
	"github.com/stackforger/agent/internal/stackproviders/openbao/aws"
	"github.com/stackforger/agent/internal/stackproviders/openbao/httpclient"
	openbaotypes "github.com/stackforger/agent/internal/stackproviders/openbao/types"
)

func TestUpgrade(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelError}))

	healthResponse, err := json.Marshal(httpclient.HealthResponse{
		Version:       "1.0.0",
		Initialized:   true,
		Sealed:        false,
		Standby:       false,
		ClusterID:     "5e759ac6-577f-49a0-aa31-eda9b99972c8",
		ClusterName:   "cluster-name",
		ServerTimeUTC: 1234567890,
	})
	require.NoError(t, err)

	raftStateResponse := []byte(`{"data": {"healthy": true}}`)

	authenticator := mocks.NewAuthenticator(t)
	authenticator.EXPECT().
		Authenticate(mock.Anything, openbaotypes.AuthenticatorRoleClusterOperator, openbaotypes.AuthenticatorMountClusterOperator).
		Return("s3cr3t", nil)

	httpClient := mocks.NewHTTPClient(t)
	httpClient.EXPECT().
		Do(mock.Anything).
		RunAndReturn(func(req *http.Request) (*http.Response, error) {
			assert.Equal(t, http.MethodGet, req.Method)

			switch req.URL.Path {
			case "/v1/sys/health":
				return &http.Response{
					StatusCode:    http.StatusOK,
					Body:          io.NopCloser(bytes.NewReader(healthResponse)),
					ContentLength: int64(len(healthResponse)),
				}, nil
			case "/v1/sys/storage/raft/autopilot/state":
				return &http.Response{
					StatusCode:    http.StatusOK,
					Body:          io.NopCloser(bytes.NewReader(raftStateResponse)),
					ContentLength: int64(len(raftStateResponse)),
				}, nil
			default:
				t.Fatal("unexpected HTTP client path", req.URL.Path)
				return nil, nil
			}
		}).
		Times(8)

	cfg := openbaotypes.Config{
		ServerAddr: "https://localhost:9999",
		Upgrade: openbaotypes.UpgradeConfig{
			NodeHealthInterval:  20 * time.Millisecond,
			NodeHealthThreshold: 50 * time.Millisecond,
			NodeHealthTimeout:   time.Second,
		},
	}

	upgradeClient := aws.NewUpgradeClient(httpClient, authenticator, cfg, mockCommand, logger)

	err = upgradeClient.Upgrade(t.Context(), openbaotypes.UpgradeParams{
		TargetVersion:      "1.2.3",
		GitHubDownloadPath: "https://www.github.com/releases/openbao_1.2.3.deb",
	})
	require.NoError(t, err)
}

func mockCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	cs := []string{"-test.run=TestHelperProcess", "--", name}
	cs = append(cs, args...)
	cmd := exec.CommandContext(ctx, os.Args[0], cs...) //nolint:gosec // Safe in test environment
	cmd.Env = []string{"GO_WANT_HELPER_PROCESS=1"}
	return cmd
}

func TestHelperProcess(*testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}

	// Just return exit code 0, no output
	os.Exit(0)
}
