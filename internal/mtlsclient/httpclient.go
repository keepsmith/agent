// SPDX-License-Identifier: MPL-2.0

// Package mtlsclient contains clients and helpers for communicating over mutual
// TLS.
package mtlsclient

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"os"
)

// HTTPClientParams are the parameters for constructing an mTLS HTTP client.
type HTTPClientParams struct {
	CACertPath     string
	ServerName     string
	MTLSClientCert tls.Certificate
}

// NewHTTPClient returns an HTTP client configured using params.
func NewHTTPClient(params HTTPClientParams) (*http.Client, error) {
	if params.ServerName == "" {
		return nil, errors.New("missing server name")
	}
	if len(params.MTLSClientCert.Certificate) == 0 {
		return nil, errors.New("missing mTLS client cert")
	}

	caCertPEM, err := os.ReadFile(params.CACertPath)
	if err != nil {
		return nil, fmt.Errorf("read server CA cert: %w", err)
	}

	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(caCertPEM) {
		return nil, errors.New("parse server CA cert")
	}

	return &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
		Certificates: []tls.Certificate{params.MTLSClientCert},
		RootCAs:      roots,
		ServerName:   params.ServerName,
		MinVersion:   tls.VersionTLS13,
	}}}, nil
}
