// SPDX-License-Identifier: MPL-2.0

package mtlsclient

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNewHTTPClient(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	serverCert, err := x509.ParseCertificate(srv.TLS.Certificates[0].Certificate[0])
	require.NoError(t, err)
	require.NotEmpty(t, serverCert.DNSNames)

	caCertPath := filepath.Join(t.TempDir(), "server-ca.crt")
	require.NoError(t, os.WriteFile(caCertPath, pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: serverCert.Raw,
	}), 0o600))

	clientCert := srv.TLS.Certificates[0]
	client, err := NewHTTPClient(HTTPClientParams{
		CACertPath:     caCertPath,
		ServerName:     serverCert.DNSNames[0],
		MTLSClientCert: clientCert,
	})
	require.NoError(t, err)

	transport, ok := client.Transport.(*http.Transport)
	require.True(t, ok)
	require.Equal(t, uint16(tls.VersionTLS13), transport.TLSClientConfig.MinVersion)
	require.Equal(t, serverCert.DNSNames[0], transport.TLSClientConfig.ServerName)
	require.Equal(t, clientCert.Certificate, transport.TLSClientConfig.Certificates[0].Certificate)

	resp, err := client.Get(srv.URL)
	require.NoError(t, err)
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
	require.NoError(t, resp.Body.Close())
}

func TestNewHTTPClientRejectsInvalidConfig(t *testing.T) {
	validCert := tls.Certificate{Certificate: [][]byte{{1}}}

	_, err := NewHTTPClient(HTTPClientParams{CACertPath: "unused", MTLSClientCert: validCert})
	require.ErrorContains(t, err, "missing server name")

	_, err = NewHTTPClient(HTTPClientParams{CACertPath: "unused", ServerName: "server"})
	require.ErrorContains(t, err, "missing mTLS client cert")

	caCertPath := filepath.Join(t.TempDir(), "server-ca.crt")
	require.NoError(t, os.WriteFile(caCertPath, []byte("not a certificate"), 0o600))

	_, err = NewHTTPClient(HTTPClientParams{
		CACertPath:     caCertPath,
		ServerName:     "server",
		MTLSClientCert: validCert,
	})
	require.ErrorContains(t, err, "parse server CA cert")
}
