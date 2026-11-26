// SPDX-License-Identifier: MPL-2.0

package nodectl_test

import (
	"cmp"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/keepsmith/agent/internal/generated/mocks"
	"github.com/keepsmith/agent/internal/openbao/nodectl"
)

func TestAPIGate(t *testing.T) {
	type testCase struct {
		name          string
		calls         int
		mocksFunc     func(t *testing.T, runner *mocks.CommandRunner)
		apiStatusCode int
		apiResponses  []string
		wantErr       string
		wantErrs      []string
	}

	systemctlShowServiceArgs := []string{"show", "openbao.service", "--property=ActiveState", "--property=MainPID", "--property=InvocationID"}
	systemctlShowServiceActiveResponse := []byte("ActiveState=active\nMainPID=1000\nInvocationID=123\n")
	nftDestroyTableArgs := []string{"-n", "/usr/sbin/nft", "destroy", "table", "inet", "keepsmith_openbao_api_gate"}

	testCases := []testCase{
		{
			name: "successfully remove gate",
			mocksFunc: func(t *testing.T, runner *mocks.CommandRunner) {
				runner.EXPECT().Run(t.Context(), "systemctl", systemctlShowServiceArgs).Return(systemctlShowServiceActiveResponse, nil).Once()
				runner.EXPECT().Run(t.Context(), "sudo", nftDestroyTableArgs).Return(nil, nil).Once()
			},
			apiResponses:  []string{`{"initialized": true}`},
			apiStatusCode: http.StatusOK,
		},
		{
			name: "systemd service not active, does not query OpenBao",
			mocksFunc: func(t *testing.T, runner *mocks.CommandRunner) {
				runner.EXPECT().Run(t.Context(), "systemctl", systemctlShowServiceArgs).Return([]byte("ActiveState=inactive\n"), nil).Once()
			},
		},
		{
			name: "systemd service has invalid PID",
			mocksFunc: func(t *testing.T, runner *mocks.CommandRunner) {
				runner.EXPECT().Run(t.Context(), "systemctl", systemctlShowServiceArgs).Return([]byte("ActiveState=active\nMainPID=-1\nInvocationID=123\n"), nil).Once()
			},
			wantErr: "active OpenBao service has no process identity",
		},
		{
			name: "systemd service has no invocation ID",
			mocksFunc: func(t *testing.T, runner *mocks.CommandRunner) {
				runner.EXPECT().Run(t.Context(), "systemctl", systemctlShowServiceArgs).Return([]byte("ActiveState=active\nMainPID=1000\nInvocationID=\n"), nil).Once()
			},
			wantErr: "active OpenBao service has no process identity",
		},
		{
			name: "systemd returns non-zero code",
			mocksFunc: func(t *testing.T, runner *mocks.CommandRunner) {
				runner.EXPECT().Run(t.Context(), "systemctl", systemctlShowServiceArgs).Return([]byte("something bad happened"), errors.New("exit status 1")).Once()
			},
			wantErr: "inspect OpenBao service: exit status 1",
		},
		{
			name: "API returns non-200 status code",
			mocksFunc: func(t *testing.T, runner *mocks.CommandRunner) {
				runner.EXPECT().Run(t.Context(), "systemctl", systemctlShowServiceArgs).Return(systemctlShowServiceActiveResponse, nil).Once()
			},
			apiResponses:  []string{"an error occurred"},
			apiStatusCode: http.StatusInternalServerError,
			wantErr:       "unexpected status code: 500",
		},
		{
			name: "API returns invalid JSON",
			mocksFunc: func(t *testing.T, runner *mocks.CommandRunner) {
				runner.EXPECT().Run(t.Context(), "systemctl", systemctlShowServiceArgs).Return(systemctlShowServiceActiveResponse, nil).Once()
			},
			apiResponses:  []string{"{"},
			apiStatusCode: http.StatusOK,
			wantErr:       "unmarshal JSON: unexpected end of JSON input",
		},
		{
			name: "API returns uninitialized",
			mocksFunc: func(t *testing.T, runner *mocks.CommandRunner) {
				runner.EXPECT().Run(t.Context(), "systemctl", systemctlShowServiceArgs).Return(systemctlShowServiceActiveResponse, nil).Once()
			},
			apiResponses:  []string{`{"initialized": false}`},
			apiStatusCode: http.StatusOK,
		},
		{
			name:  "check once per invocation and retry after restart",
			calls: 4,
			mocksFunc: func(t *testing.T, runner *mocks.CommandRunner) {
				runner.EXPECT().Run(t.Context(), "systemctl", systemctlShowServiceArgs).Return(systemctlShowServiceActiveResponse, nil).Twice()
				runner.EXPECT().Run(t.Context(), "systemctl", systemctlShowServiceArgs).Return([]byte("ActiveState=active\nMainPID=1001\nInvocationID=456\n"), nil).Twice()
				runner.EXPECT().Run(t.Context(), "sudo", nftDestroyTableArgs).Return(nil, nil).Twice()
			},
			apiStatusCode: http.StatusOK,
			apiResponses:  []string{`{"initialized": true}`, `{"initialized": false}`, `{"initialized": true}`},
		},
		{
			name:  "retry after firewall command fails",
			calls: 2,
			mocksFunc: func(t *testing.T, runner *mocks.CommandRunner) {
				runner.EXPECT().Run(t.Context(), "systemctl", systemctlShowServiceArgs).Return(systemctlShowServiceActiveResponse, nil).Twice()
				runner.EXPECT().Run(t.Context(), "sudo", nftDestroyTableArgs).Return([]byte("nft failed"), errors.New("exit status 1")).Once()
				runner.EXPECT().Run(t.Context(), "sudo", nftDestroyTableArgs).Return(nil, nil).Once()
			},
			apiResponses:  []string{`{"initialized": true}`, `{"initialized": true}`},
			apiStatusCode: http.StatusOK,
			wantErrs:      []string{"open API gate: exit status 1: nft failed", ""},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			logger := slog.New(slog.NewTextHandler(t.Output(), nil))

			var requestsReceived int

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodGet, r.Method)
				assert.Equal(t, "/v1/sys/init", r.URL.Path)

				w.WriteHeader(tc.apiStatusCode)
				_, _ = w.Write([]byte(tc.apiResponses[requestsReceived]))

				requestsReceived++
			}))
			defer srv.Close()

			runner := mocks.NewCommandRunner(t)
			tc.mocksFunc(t, runner)

			apiGate := nodectl.NewAPIGateWithRunner(runner, http.DefaultClient, srv.URL, logger)

			for i := range cmp.Or(tc.calls, 1) {
				wantErr := tc.wantErr
				if len(tc.wantErrs) > 0 {
					wantErr = tc.wantErrs[i]
				}

				err := apiGate.Check(t.Context())
				if wantErr == "" {
					require.NoError(t, err)
				} else {
					require.EqualError(t, err, wantErr)
				}
			}

			require.Equal(t, len(tc.apiResponses), requestsReceived, "unexpected number of API requests received")
		})
	}
}
