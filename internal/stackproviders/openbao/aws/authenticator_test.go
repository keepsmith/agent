//go:build aws && openbao

package aws_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/stackforger/agent/internal/generated/mocks"
	"github.com/stackforger/agent/internal/stackproviders/openbao/aws"
)

func TestSTSAuthenticator(t *testing.T) {
	retrieveCredentials := func(context.Context) (awssdk.Credentials, error) {
		return awssdk.Credentials{}, nil
	}
	addr := "https://localhost:8200"

	httpClient := mocks.NewHTTPClient(t)
	httpClient.
		EXPECT().
		Do(
			mock.MatchedBy(func(req *http.Request) bool {
				return req.URL.String() == "https://localhost:8200/v1/auth/auth-mount/login"
			}),
		).
		Run(func(req *http.Request) {
			assert.Equal(t, "POST", req.Method)

			var payload struct {
				Role                 string `json:"role"`
				IAMHTTPRequestMethod string `json:"iam_http_request_method"`
			}
			require.NoError(t, json.NewDecoder(req.Body).Decode(&payload))
			assert.Equal(t, "my-role", payload.Role)
			assert.Equal(t, "POST", payload.IAMHTTPRequestMethod)
		}).
		Return(&http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"auth":{"client_token":"s3cr3t", "lease_duration": 65}}`)),
		}, nil).
		Once()

	authenticator := aws.NewSTSAuthenticator(retrieveCredentials, addr, httpClient)
	token, err := authenticator.Authenticate(t.Context(), "my-role", "auth-mount")
	require.NoError(t, err)
	assert.Equal(t, "s3cr3t", token)

	// Second request is cached, requires no call to OpenBao
	token, err = authenticator.Authenticate(t.Context(), "my-role", "auth-mount")
	require.NoError(t, err)
	assert.Equal(t, "s3cr3t", token)
}

func TestSTSAuthenticator_Invalidate(t *testing.T) {
	retrieveCredentials := func(context.Context) (awssdk.Credentials, error) {
		return awssdk.Credentials{}, nil
	}

	newLoginResponse := func() *http.Response {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"auth":{"client_token":"s3cr3t","lease_duration":65}}`)),
		}
	}

	httpClient := mocks.NewHTTPClient(t)
	httpClient.
		EXPECT().
		Do(mock.MatchedBy(func(req *http.Request) bool {
			return req.URL.String() == "https://localhost:8200/v1/auth/auth-mount/login"
		})).
		Return(newLoginResponse(), nil). //nolint:bodyclose
		Once()
	httpClient.
		EXPECT().
		Do(mock.MatchedBy(func(req *http.Request) bool {
			return req.URL.String() == "https://localhost:8200/v1/auth/auth-mount/login"
		})).
		Return(newLoginResponse(), nil). //nolint:bodyclose
		Once()

	authenticator := aws.NewSTSAuthenticator(retrieveCredentials, "https://localhost:8200", httpClient)

	token, err := authenticator.Authenticate(t.Context(), "my-role", "auth-mount")
	require.NoError(t, err)
	assert.Equal(t, "s3cr3t", token)

	authenticator.Invalidate("my-role", "auth-mount")

	token, err = authenticator.Authenticate(t.Context(), "my-role", "auth-mount")
	require.NoError(t, err)
	assert.Equal(t, "s3cr3t", token)
}
