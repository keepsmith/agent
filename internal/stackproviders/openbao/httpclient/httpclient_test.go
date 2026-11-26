// SPDX-License-Identifier: MPL-2.0

//go:build openbao

package httpclient_test

import (
	"bytes"
	_ "embed"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/keepsmith/agent/internal/generated/mocks"
	"github.com/keepsmith/agent/internal/stackproviders/openbao/httpclient"
)

func TestGetHealthInitialized(t *testing.T) {
	testCases := []struct {
		name       string
		body       string
		statusCode int
		want       bool
		wantErr    string
	}{
		{
			name:       "initialized",
			body:       `{"initialized": true, "sealed": false}`,
			statusCode: http.StatusOK,
			want:       true,
		},
		{
			name:       "uninitialized",
			body:       `{"initialized": false, "sealed": true}`,
			statusCode: http.StatusOK,
			want:       false,
		},
		{
			name:       "server error",
			statusCode: http.StatusInternalServerError,
			wantErr:    "unexpected status code: 500",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			httpClient := mocks.NewHTTPClient(t)
			httpClient.EXPECT().
				Do(mock.Anything).
				RunAndReturn(func(req *http.Request) (*http.Response, error) {
					assert.Equal(t, "/v1/sys/health", req.URL.Path)
					assert.Equal(t, "standbyok=true&sealedcode=200&uninitcode=200", req.URL.RawQuery)

					return &http.Response{
						StatusCode: tc.statusCode,
						Body:       io.NopCloser(bytes.NewReader([]byte(tc.body))),
					}, nil
				})

			initialized, err := httpclient.GetHealthInitialized(t.Context(), "https://10.0.0.5:8200", httpClient)
			if tc.wantErr != "" {
				require.EqualError(t, err, tc.wantErr)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, initialized)
		})
	}
}

//go:embed testdata/raft_state_response1.json
var raftStateResponse1 []byte

func TestGetRaftState(t *testing.T) {
	httpClient := mocks.NewHTTPClient(t)
	httpClient.EXPECT().
		Do(mock.Anything).
		RunAndReturn(func(req *http.Request) (*http.Response, error) {
			assert.Equal(t, "/v1/sys/storage/raft/autopilot/state", req.URL.Path)
			assert.Equal(t, "t0k3n", req.Header.Get("X-Vault-Token"))

			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewReader(raftStateResponse1)),
			}, nil
		})

	raftState, err := httpclient.GetRaftState(t.Context(), "https://10.0.0.5:8200", "t0k3n", httpClient)
	require.NoError(t, err)

	const instanceID = "i-02c4b280e22665b99"

	assert.True(t, raftState.Data.Healthy)
	assert.Zero(t, raftState.Data.FailureTolerance)
	assert.Equal(t, instanceID, raftState.Data.Leader)
	require.Len(t, raftState.Data.Servers, 1)
	require.Contains(t, raftState.Data.Servers, instanceID)
	assert.True(t, raftState.Data.Servers[instanceID].Healthy)
	assert.Equal(t, "alive", raftState.Data.Servers[instanceID].NodeStatus)
	assert.Equal(t, []string{instanceID}, raftState.Data.Voters)
}
