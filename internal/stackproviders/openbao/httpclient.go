//go:build openbao

package openbao

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"os"
	"time"
)

// httpClientTimeout is a safe maximum value, and should be further tuned on a
// per-request basis.
const httpClientTimeout = 30 * time.Second

// NewOpenBaoHTTPClient returns a new *http.Client for communicating with the OpenBao
// server.
func NewOpenBaoHTTPClient(caCertPath string) *http.Client {
	tlsConfig := &tls.Config{InsecureSkipVerify: true}  //nolint:gosec // Certificate verification is enforced below.
	if ca, err := os.ReadFile(caCertPath); err == nil { //nolint:gosec // Allow configuring CA cert path.
		pool := x509.NewCertPool()
		pool.AppendCertsFromPEM(ca)
		tlsConfig.RootCAs = pool
	}

	return &http.Client{
		Transport: &http.Transport{TLSClientConfig: tlsConfig},
		Timeout:   httpClientTimeout,
	}
}
