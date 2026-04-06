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
	"google.golang.org/grpc/metadata"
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
		grpc.WithChainUnaryInterceptor(
			defaultTimeoutInterceptor(5*time.Second),
			traceIDInterceptor,
		),
	)
	if err != nil {
		return nil, fmt.Errorf("new gRPC client: %w", err)
	}

	return conn, nil
}

// APIError is an error returned by an API call that includes the server-side
// trace ID for correlation.
type APIError struct {
	Err     error
	TraceID string
}

// Error implements the Error interface.
func (e *APIError) Error() string {
	return fmt.Sprintf("%s [trace_id=%s]", e.Err.Error(), e.TraceID)
}

// Unwrap unwraps the error.
func (e *APIError) Unwrap() error { return e.Err }

// defaultTimeoutInterceptor returns a unary client interceptor that sets a
// default deadline on outgoing calls that do not already have one.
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

// traceIDInterceptor is a unary client interceptor that captures the X-Trace-ID
// response header and attaches it to any error returned by the call.
func traceIDInterceptor(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
	var header metadata.MD
	opts = append(opts, grpc.Header(&header))

	err := invoker(ctx, method, req, reply, cc, opts...)
	if err != nil {
		if ids := header.Get("x-trace-id"); len(ids) > 0 {
			return &APIError{Err: err, TraceID: ids[0]}
		}
	}
	return err
}
