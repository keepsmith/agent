package agent

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log/slog"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
)

// NewAPIConnParams are the params for creating a new API connection.
type NewAPIConnParams struct {
	APICACertPEM         string
	APIEndpoint          string
	APIMTLSClientCertPEM string
	APIMTLSClientKeyPEM  string
	APITLSNone           bool
}

// NewAPIConn initializes a new gRPC connection suitable for building API
// clients.
func NewAPIConn(params NewAPIConnParams, logger *slog.Logger) (*grpc.ClientConn, error) {
	var dialOpts []grpc.DialOption
	if params.APITLSNone {
		logger.Warn("Configuring gRPC client with TLS disabled. Only for development environments.")
		dialOpts = append(dialOpts, grpc.WithTransportCredentials(insecure.NewCredentials()))
	} else {
		cert, err := tls.X509KeyPair([]byte(params.APIMTLSClientCertPEM), []byte(params.APIMTLSClientKeyPEM))
		if err != nil {
			return nil, fmt.Errorf("load client cert: %w", err)
		}

		// In development mode only, a custom CA certificate is required to verify the API server.
		var caPool *x509.CertPool
		if params.APICACertPEM != "" {
			caPool = x509.NewCertPool()
			if !caPool.AppendCertsFromPEM([]byte(params.APICACertPEM)) {
				return nil, fmt.Errorf("failed to parse API CA cert")
			}
		}

		dialOpts = append(dialOpts,
			grpc.WithTransportCredentials(
				credentials.NewTLS(
					&tls.Config{
						Certificates: []tls.Certificate{cert},
						RootCAs:      caPool,
						NextProtos:   []string{"h2"},
						MinVersion:   tls.VersionTLS13,
					},
				),
			),
		)
	}

	conn, err := grpc.NewClient(params.APIEndpoint, dialOpts...)
	if err != nil {
		return nil, fmt.Errorf("new gRPC client: %w", err)
	}

	return conn, nil
}
