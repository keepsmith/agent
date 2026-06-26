//go:build openbao

package httpclient_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/stackforger/agent/internal/generated/mocks"
	"github.com/stackforger/agent/internal/stackproviders/openbao/httpclient"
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

			initialized, err := httpclient.GetHealthInitialized(context.Background(), "https://10.0.0.5:8200", httpClient)
			if tc.wantErr != "" {
				require.EqualError(t, err, tc.wantErr)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, initialized)
		})
	}
}
