package agent

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log/slog"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

// NewAPIConnParams are the params for creating a new API connection.
type NewAPIConnParams struct {
	APICACertPEM         string
	APIEndpoint          string
	APIMTLSClientCertPEM string
	APIMTLSClientKeyPEM  string
}

// NewAPIConn initializes a new gRPC connection suitable for building API
// clients.
func NewAPIConn(params NewAPIConnParams, _ *slog.Logger) (*grpc.ClientConn, error) {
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

	conn, err := grpc.NewClient(
		params.APIEndpoint,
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
		grpc.WithUnaryInterceptor(defaultTimeoutInterceptor(5*time.Second)),
	)
	if err != nil {
		return nil, fmt.Errorf("new gRPC client: %w", err)
	}

	return conn, nil
}

func defaultTimeoutInterceptor(d time.Duration) grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		if _, ok := ctx.Deadline(); !ok {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, d)
			defer cancel()
		}

		return invoker(ctx, method, req, reply, cc, opts...)
	}
}
