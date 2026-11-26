// SPDX-License-Identifier: MPL-2.0

//go:build aws && openbao

package aws

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"log/slog"
	"math/big"
	"os"
	"os/user"
	"path/filepath"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/ssm"
	"github.com/aws/aws-sdk-go-v2/service/ssm/types"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/keepsmith/agent/internal/generated/mocks"
)

func TestTLSBootstrapper(t *testing.T) {
	tempDir := t.TempDir()
	logger := slog.New(slog.NewTextHandler(t.Output(), nil))

	serverIdentity := generateServerIdentity(t, generateTestCA(t, "test-server-ca"))
	clientCA := generateTestCA(t, "test-client-ca")

	ssmClient := mocks.NewSSMClient(t)
	ssmClient.EXPECT().
		GetParameter(mock.Anything, &ssm.GetParameterInput{Name: new("SERVER_IDENTITY_PARAM"), WithDecryption: new(true)}).
		Return(&ssm.GetParameterOutput{
			Parameter: &types.Parameter{
				Value:   &serverIdentity,
				Version: 1,
			},
		}, nil)
	ssmClient.EXPECT().
		GetParameter(mock.Anything, &ssm.GetParameterInput{Name: new("CLIENT_CA_PARAM"), WithDecryption: new(false)}).
		Return(&ssm.GetParameterOutput{
			Parameter: &types.Parameter{
				Value:   &clientCA.certPEM,
				Version: 1,
			},
		}, nil)

	user, err := user.Current()
	require.NoError(t, err)

	bootstrapper := newTLSBootstrapper(
		TLSBootstrapperParams{
			ServerIdentityParameterName: "SERVER_IDENTITY_PARAM",
			ClientCAParameterName:       "CLIENT_CA_PARAM",
		},
		tlsBootstrapperConfig{
			serviceName:    "test-service",
			destinationDir: tempDir,
			serviceUser:    user.Uid,
			serviceGroup:   user.Gid,
		},
		ssmClient,
		func(string, string) (int, int, error) { return os.Getuid(), os.Getgid(), nil },
		func(string, int, int) error { return nil },
		logger,
	)

	require.NoError(t, bootstrapper.Bootstrap(t.Context()))

	var expectedIdentity serverIdentityJSON
	require.NoError(t, json.Unmarshal([]byte(serverIdentity), &expectedIdentity))

	currentDir := filepath.Join(tempDir, "current")
	currentTarget, err := os.Readlink(currentDir)
	require.NoError(t, err)
	require.Equal(t, filepath.Join("versions", "1-1"), currentTarget)

	for path, expected := range map[string]string{
		"tls.crt":       expectedIdentity.CertPEM,
		"tls.key":       expectedIdentity.KeyPEM,
		"client-ca.crt": clientCA.certPEM,
	} {
		actual, err := os.ReadFile(filepath.Join(currentDir, path)) //nolint:gosec // path is selected from fixed TLS filenames.
		require.NoError(t, err)
		require.Equal(t, expected, string(actual))
	}

	versionDir := filepath.Join(tempDir, "versions", "1-1")
	requireMode(t, versionDir, 0750)
	requireMode(t, filepath.Join(versionDir, "tls.crt"), 0640)
	requireMode(t, filepath.Join(versionDir, "tls.key"), 0600)
	requireMode(t, filepath.Join(versionDir, "client-ca.crt"), 0640)
}

func requireMode(t *testing.T, path string, expected os.FileMode) {
	t.Helper()

	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, expected, info.Mode().Perm())
}

type testCA struct {
	cert    *x509.Certificate
	key     *ecdsa.PrivateKey
	certPEM string
}

func generateTestCA(t *testing.T, commonName string) testCA {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	now := time.Now()
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: commonName},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}

	der, err := x509.CreateCertificate(
		rand.Reader,
		template,
		template,
		&key.PublicKey,
		key,
	)
	require.NoError(t, err)

	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)

	return testCA{
		cert: cert,
		key:  key,
		certPEM: string(pem.EncodeToMemory(&pem.Block{
			Type:  "CERTIFICATE",
			Bytes: der,
		})),
	}
}

func generateServerIdentity(t *testing.T, ca testCA) string {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject: pkix.Name{
			CommonName: "test-service.example.internal",
		},
		DNSNames: []string{
			"test-service.example.internal",
		},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(time.Hour),
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{
			x509.ExtKeyUsageServerAuth,
		},
	}

	certDER, err := x509.CreateCertificate(
		rand.Reader,
		template,
		ca.cert,
		&key.PublicKey,
		ca.key,
	)
	require.NoError(t, err)

	certPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: certDER,
	})

	keyDER, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)

	keyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "EC PRIVATE KEY",
		Bytes: keyDER,
	})

	encoded, err := json.Marshal(serverIdentityJSON{
		CertPEM:   string(certPEM),
		KeyPEM:    string(keyPEM),
		CACertPEM: ca.certPEM,
	})
	require.NoError(t, err)

	return string(encoded)
}
