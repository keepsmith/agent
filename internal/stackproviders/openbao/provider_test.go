//go:build openbao

package openbao

import (
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/stackforger/agent/internal/generated/mocks"
	openbaotypes "github.com/stackforger/agent/internal/stackproviders/openbao/types"
)

func TestGetMetrics_InvalidatesTokenOnRaftState403(t *testing.T) {
	auth := mocks.NewAuthenticator(t)
	httpClient := mocks.NewHTTPClient(t)

	httpClient.EXPECT().
		Do(mock.MatchedBy(func(req *http.Request) bool {
			return strings.HasSuffix(req.URL.Path, "/v1/sys/health")
		})).
		Return(&http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{}`)),
		}, nil)

	auth.EXPECT().
		Authenticate(mock.Anything, openbaotypes.AuthenticatorRoleClusterOperator, openbaotypes.AuthenticatorMountClusterOperator).
		Return("my-token", nil)

	httpClient.EXPECT().
		Do(mock.MatchedBy(func(req *http.Request) bool {
			return strings.HasSuffix(req.URL.Path, "/v1/sys/storage/raft/autopilot/state")
		})).
		Return(&http.Response{
			StatusCode: http.StatusForbidden,
			Body:       io.NopCloser(strings.NewReader(`{"errors":["permission denied"]}`)),
		}, nil)

	auth.EXPECT().
		Invalidate(openbaotypes.AuthenticatorRoleClusterOperator, openbaotypes.AuthenticatorMountClusterOperator)

	p := &Provider{
		cfg:           openbaotypes.Config{ServerAddr: "https://localhost:8200"},
		httpClient:    httpClient,
		authenticator: auth,
		logger:        slog.Default(),
	}

	metrics, err := p.GetMetrics(t.Context())
	require.NoError(t, err)
	assert.Contains(t, metrics["raft_state_error"], "token rejected")
}
