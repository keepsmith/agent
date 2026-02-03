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
	region := "eu-west-1"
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
			Body:       io.NopCloser(strings.NewReader(`{"auth":{"client_token":"s3cr3t"}}`)),
		}, nil)

	authenticator := aws.NewSTSAuthenticator(retrieveCredentials, region, addr, httpClient)
	token, err := authenticator(t.Context(), "my-role", "auth-mount")
	require.NoError(t, err)
	assert.Equal(t, "s3cr3t", token)
}
