//go:build aws && openbao

package aws

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"time"

	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"

	"github.com/stackforger/agent/internal/cloudproviders/aws"
	openbaotypes "github.com/stackforger/agent/internal/stackproviders/openbao/types"
	"github.com/stackforger/agent/internal/types"
)

// NewSTSAuthenticator returns a function that can be used to authenticate with
// an OpenBao instance via an IAM instance role.
func NewSTSAuthenticator(retrieveCredentials aws.CredentialsRetriever, region string, baoAddr string, httpClient types.HTTPClient) openbaotypes.Authenticator {
	return func(ctx context.Context, role string, mount string) (string, error) {
		creds, err := retrieveCredentials(ctx)
		if err != nil {
			return "", fmt.Errorf("retrieve credentials: %w", err)
		}

		stsURL := fmt.Sprintf("https://sts.%s.amazonaws.com/", region)
		stsBody := []byte("Action=GetCallerIdentity&Version=2011-06-15")
		stsReq, err := http.NewRequestWithContext(ctx, http.MethodPost, stsURL, bytes.NewReader(stsBody))
		if err != nil {
			return "", fmt.Errorf("build sts request: %w", err)
		}
		stsReq.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")

		payloadHash := fmt.Sprintf("%x", sha256.Sum256(stsBody))
		signer := v4.NewSigner()
		if err = signer.SignHTTP(ctx, creds, stsReq, payloadHash, "sts", region, time.Now()); err != nil {
			return "", fmt.Errorf("sign request: %w", err)
		}

		headers := make(map[string][]string)
		maps.Copy(headers, stsReq.Header)
		headersJSON, err := json.Marshal(headers)
		if err != nil {
			return "", fmt.Errorf("marshal headers: %w", err)
		}

		loginPayload, err := json.Marshal(map[string]string{
			"role":                    role,
			"iam_http_request_method": "POST",
			"iam_request_url":         base64.StdEncoding.EncodeToString([]byte(stsURL)),
			"iam_request_body":        base64.StdEncoding.EncodeToString(stsBody),
			"iam_request_headers":     base64.StdEncoding.EncodeToString(headersJSON),
		})
		if err != nil {
			return "", fmt.Errorf("marshal login payload: %w", err)
		}

		loginURL := fmt.Sprintf("%s/v1/auth/%s/login", baoAddr, mount)
		req, err := http.NewRequestWithContext(ctx, "POST", loginURL, bytes.NewReader(loginPayload))
		if err != nil {
			return "", fmt.Errorf("new login request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")

		resp, err := httpClient.Do(req)
		if err != nil {
			return "", fmt.Errorf("login request: %w", err)
		}
		defer resp.Body.Close() //nolint:errcheck

		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return "", fmt.Errorf("read response: %w", err)
		}
		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("login returned %d: %s", resp.StatusCode, body)
		}

		var result struct {
			Auth struct {
				ClientToken string `json:"client_token"`
			} `json:"auth"`
		}
		if err := json.Unmarshal(body, &result); err != nil {
			return "", fmt.Errorf("decode response: %w", err)
		}
		if result.Auth.ClientToken == "" {
			return "", fmt.Errorf("no client_token in response: %s", body)
		}

		return result.Auth.ClientToken, nil
	}
}
