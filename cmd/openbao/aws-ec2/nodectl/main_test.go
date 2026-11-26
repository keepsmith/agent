// SPDX-License-Identifier: MPL-2.0

//go:build aws && openbao

package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestNewServerTLSConfig(t *testing.T) {
	serverCA := newTestCA(t, "server CA")
	clientCA := newTestCA(t, "client CA")
	serverCertPEM, serverKeyPEM := serverCA.Issue(t, "nodectl", []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, []string{"nodectl"})
	clientCertPEM, clientKeyPEM := clientCA.Issue(t, "agent", []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, nil)

	certPath := writeTestFile(t, "tls.crt", serverCertPEM)
	keyPath := writeTestFile(t, "tls.key", serverKeyPEM)
	clientCAPath := writeTestFile(t, "client-ca.crt", clientCA.pem)

	serverTLS, err := newServerTLSConfig(certPath, keyPath, clientCAPath)
	require.NoError(t, err)
	require.Equal(t, uint16(tls.VersionTLS13), serverTLS.MinVersion)
	require.Equal(t, tls.RequireAndVerifyClientCert, serverTLS.ClientAuth)

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	srv.TLS = serverTLS
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	defer srv.Close()

	serverRoots := x509.NewCertPool()
	require.True(t, serverRoots.AppendCertsFromPEM(serverCA.pem))

	clientCert, err := tls.X509KeyPair(clientCertPEM, clientKeyPEM)
	require.NoError(t, err)

	client := newTestHTTPClient(serverRoots, &clientCert)
	resp, err := client.Get(srv.URL)
	require.NoError(t, err)
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
	require.NoError(t, resp.Body.Close())

	_, err = newTestHTTPClient(serverRoots, nil).Get(srv.URL) //nolint:bodyclose
	require.ErrorContains(t, err, "tls: certificate required")

	untrustedCA := newTestCA(t, "untrusted client CA")
	untrustedCertPEM, untrustedKeyPEM := untrustedCA.Issue(t, "untrusted agent", []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, nil)
	untrustedCert, err := tls.X509KeyPair(untrustedCertPEM, untrustedKeyPEM)
	require.NoError(t, err)

	_, err = newTestHTTPClient(serverRoots, &untrustedCert).Get(srv.URL) //nolint:bodyclose
	require.ErrorContains(t, err, "tls: unknown certificate authority")
}

func TestNewServerTLSConfigMissingFiles(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")

	_, err := newServerTLSConfig(missing, missing, missing)
	require.ErrorContains(t, err, "load server certificate and private key")
}

func TestNewServerTLSConfigRejectsInvalidClientCA(t *testing.T) {
	serverCA := newTestCA(t, "server CA")
	serverCertPEM, serverKeyPEM := serverCA.Issue(t, "nodectl", []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, []string{"nodectl"})

	_, err := newServerTLSConfig(
		writeTestFile(t, "tls.crt", serverCertPEM),
		writeTestFile(t, "tls.key", serverKeyPEM),
		writeTestFile(t, "client-ca.crt", []byte("not a certificate")),
	)
	require.ErrorContains(t, err, "parse client CA certificate")
}

func newTestHTTPClient(serverRoots *x509.CertPool, clientCert *tls.Certificate) *http.Client {
	tlsConfig := &tls.Config{
		RootCAs:    serverRoots,
		ServerName: "nodectl",
		MinVersion: tls.VersionTLS13,
	}
	if clientCert != nil {
		tlsConfig.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			return clientCert, nil
		}
	}

	return &http.Client{Transport: &http.Transport{TLSClientConfig: tlsConfig}}
}

type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  []byte
}

func newTestCA(t *testing.T, commonName string) testCA {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: commonName},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}

	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)

	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)

	return testCA{
		cert: cert,
		key:  key,
		pem:  pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
	}
}

func (ca testCA) Issue(t *testing.T, commonName string, extendedKeyUsage []x509.ExtKeyUsage, dnsNames []string) ([]byte, []byte) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	template := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: commonName},
		DNSNames:     dnsNames,
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  extendedKeyUsage,
	}

	der, err := x509.CreateCertificate(rand.Reader, template, ca.cert, &key.PublicKey, ca.key)
	require.NoError(t, err)

	keyDER, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)

	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
}

func writeTestFile(t *testing.T, name string, contents []byte) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(path, contents, 0o600))

	return path
}
