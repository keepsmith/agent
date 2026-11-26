// SPDX-License-Identifier: MPL-2.0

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
	"sync"
	"time"

	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"

	"github.com/keepsmith/agent/internal/cloudproviders/aws"
	openbaotypes "github.com/keepsmith/agent/internal/stackproviders/openbao/types"
	"github.com/keepsmith/agent/internal/types"
)

// STSAuthenticator can be used to authenticate with an OpenBao instance via an
// IAM instance role.
type STSAuthenticator struct {
	retrieveCredentials aws.CredentialsRetriever
	baoAddr             string
	region              string
	httpClient          types.HTTPClient

	mu    sync.Mutex
	cache map[string]auth // keyed by role:mount
}

type auth struct {
	ClientToken string
	ExpiresAt   time.Time
}

// NewSTSAuthenticator creates a new STSAuthenticator.
func NewSTSAuthenticator(retrieveCredentials aws.CredentialsRetriever, baoAddr, region string, httpClient types.HTTPClient) openbaotypes.Authenticator {
	return &STSAuthenticator{
		retrieveCredentials: retrieveCredentials,
		baoAddr:             baoAddr,
		region:              region,
		httpClient:          httpClient,
		cache:               make(map[string]auth),
	}
}

func buildCacheKey(role, mount string) string {
	return role + ":" + mount
}

// Authenticate attempts to authenticate using the IAM instance role for the
// provided role and mount.
func (a *STSAuthenticator) Authenticate(ctx context.Context, role string, mount string) (string, error) {
	cacheKey := buildCacheKey(role, mount)

	a.mu.Lock()
	// Refresh token if it has less than one minute of validity:
	if cachedAuth, ok := a.cache[cacheKey]; ok && time.Now().Before(cachedAuth.ExpiresAt.Add(-time.Minute)) {
		a.mu.Unlock()
		return cachedAuth.ClientToken, nil
	}
	a.mu.Unlock()

	creds, err := a.retrieveCredentials(ctx)
	if err != nil {
		return "", fmt.Errorf("retrieve credentials: %w", err)
	}

	stsURL := fmt.Sprintf("https://sts.%s.amazonaws.com/", a.region)
	stsBody := []byte("Action=GetCallerIdentity&Version=2011-06-15")
	stsReq, err := http.NewRequestWithContext(ctx, http.MethodPost, stsURL, bytes.NewReader(stsBody))
	if err != nil {
		return "", fmt.Errorf("build sts request: %w", err)
	}
	stsReq.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")

	payloadHash := fmt.Sprintf("%x", sha256.Sum256(stsBody))
	signer := v4.NewSigner()
	if err = signer.SignHTTP(ctx, creds, stsReq, payloadHash, "sts", a.region, time.Now()); err != nil {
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

	loginURL := fmt.Sprintf("%s/v1/auth/%s/login", a.baoAddr, mount)
	req, err := http.NewRequestWithContext(ctx, "POST", loginURL, bytes.NewReader(loginPayload))
	if err != nil {
		return "", fmt.Errorf("new login request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := a.httpClient.Do(req)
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
			ClientToken   string `json:"client_token"`
			LeaseDuration int    `json:"lease_duration"`
		} `json:"auth"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return "", fmt.Errorf("decode response: %w", err)
	}
	if result.Auth.ClientToken == "" {
		return "", fmt.Errorf("no client_token in response: %s", body)
	}

	a.mu.Lock()
	a.cache[cacheKey] = auth{
		ClientToken: result.Auth.ClientToken,
		ExpiresAt:   time.Now().Add(time.Duration(result.Auth.LeaseDuration) * time.Second),
	}
	a.mu.Unlock()

	return result.Auth.ClientToken, nil
}

// Invalidate removes the cached token for the given role and mount.
func (a *STSAuthenticator) Invalidate(role string, mount string) {
	cacheKey := buildCacheKey(role, mount)

	a.mu.Lock()
	defer a.mu.Unlock()

	delete(a.cache, cacheKey)
}
