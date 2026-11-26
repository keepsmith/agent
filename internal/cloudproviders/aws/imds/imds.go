// SPDX-License-Identifier: MPL-2.0

//go:build aws

// Package imds provides access to the Amazon EC2 instance metadata service.
package imds

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const (
	baseURL                       = "http://169.254.169.254"
	metadataTokenHeader           = "X-Aws-Ec2-Metadata-Token"             //nolint:gosec // Not a token
	metadataTokenTTLSecondsHeader = "X-Aws-Ec2-Metadata-Token-Ttl-Seconds" //nolint:gosec // Not a token
)

// Token requests an IMDSv2 session token valid for ttl seconds.
func Token(ctx context.Context, ttl string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, baseURL+"/latest/api/token", nil)
	if err != nil {
		return "", fmt.Errorf("build token request: %w", err)
	}
	req.Header.Set(metadataTokenTTLSecondsHeader, ttl)

	return doRequest(req)
}

// Get returns the metadata at path.
func Get(ctx context.Context, path, token string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/latest/meta-data/"+strings.TrimPrefix(path, "/"), nil)
	if err != nil {
		return "", fmt.Errorf("build metadata request: %w", err)
	}
	if token != "" {
		req.Header.Set(metadataTokenHeader, token)
	}

	return doRequest(req)
}

func doRequest(req *http.Request) (string, error) {
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close() //nolint:errcheck

	if resp.StatusCode < http.StatusOK || resp.StatusCode > http.StatusNoContent {
		return "", fmt.Errorf("unexpected status: %s", resp.Status)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}

	return string(body), nil
}
