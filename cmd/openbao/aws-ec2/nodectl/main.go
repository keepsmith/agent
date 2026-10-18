//go:build aws && openbao

package main

import (
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/carlmjohnson/requests"
	"golang.org/x/sync/errgroup"

	"github.com/keepsmith/agent/internal/buildinfo"
	"github.com/keepsmith/agent/internal/openbao/nodectl"
)

func main() {
	ctx := context.Background()

	if err := run(ctx); err != nil && err != context.Canceled {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

const (
	defaultBindAddr               = ":3000"
	defaultUploadAuditLogInterval = "1h"

	tlsCertPath     = "/etc/keepsmith/openbao-nodectl/tls/current/tls.crt"
	tlsKeyPath      = "/etc/keepsmith/openbao-nodectl/tls/current/tls.key"
	tlsClientCAPath = "/etc/keepsmith/openbao-nodectl/tls/current/client-ca.crt"

	openBaoCAPath     = "/opt/openbao/tls/ca.crt"
	openBaoAPIBaseURL = "https://127.0.0.1:8200"
)

var deviceNamesToDirs = map[string]string{
	"primary":   "/var/log/openbao",
	"secondary": "/var/log/openbao-secondary",
}

func run(ctx context.Context) error {
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	logger := slog.
		New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})).
		With("component", "openbao-nodectl")

	bindAddr := cmp.Or(os.Getenv("KEEPSMITH_BIND_ADDR"), defaultBindAddr)

	tlsConfig, err := newServerTLSConfig(tlsCertPath, tlsKeyPath, tlsClientCAPath)
	if err != nil {
		return fmt.Errorf("configure server TLS: %w", err)
	}

	uploadAuditLogsBucketName := os.Getenv("KEEPSMITH_AWS_AUDIT_LOGS_BUCKET_NAME")
	if uploadAuditLogsBucketName == "" {
		return fmt.Errorf("missing KEEPSMITH_AWS_AUDIT_LOGS_BUCKET_NAME")
	}

	uploadAuditLogsInterval, err := time.ParseDuration(cmp.Or(os.Getenv("KEEPSMITH_UPLOAD_AUDIT_LOGS_INTERVAL"), defaultUploadAuditLogInterval))
	if err != nil {
		return fmt.Errorf("parse KEEPSMITH_UPLOAD_AUDIT_LOGS_INTERVAL: %w", err)
	}

	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithEC2IMDSRegion())
	if err != nil {
		return fmt.Errorf("load AWS config: %w", err)
	}

	instanceID, err := fetchInstanceID(ctx)
	if err != nil {
		return fmt.Errorf("fetch instance ID: %w", err)
	}

	ca, err := os.ReadFile(openBaoCAPath)
	if err != nil {
		return fmt.Errorf("read OpenBao CA: %w", err)
	}

	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return errors.New("invalid OpenBao CA")
	}

	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13}} // Ignore HTTP_PROXY if set.
	httpClient := &http.Client{
		Transport: transport,
		Timeout:   2 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	logger.Info("Starting openbao-nodectl", "version", buildinfo.String())

	svc := nodectl.NewService(
		s3.NewFromConfig(awsCfg),
		instanceID,
		exec.CommandContext,
		deviceNamesToDirs,
		uploadAuditLogsBucketName,
		uploadAuditLogsInterval,
		nodectl.NewAPIGate(exec.CommandContext, httpClient, openBaoAPIBaseURL, logger),
		logger,
	)

	srv := &http.Server{
		Addr:              bindAddr,
		Handler:           svc.Handler(),
		ReadHeaderTimeout: 3 * time.Second,
		TLSConfig:         tlsConfig,
	}

	g, ctx := errgroup.WithContext(ctx)

	g.Go(func() error {
		if err := svc.Run(ctx); err != nil {
			return fmt.Errorf("run svc: %w", err)
		}

		return nil
	})

	g.Go(func() error {
		if err := srv.ListenAndServeTLS("", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("run TLS server: %w", err)
		}

		return nil
	})

	g.Go(func() error {
		<-ctx.Done()

		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()

		if err := srv.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("shutdown server: %w", err)
		}

		return nil
	})

	if err := g.Wait(); err != nil && !errors.Is(err, context.Canceled) {
		return fmt.Errorf("wait: %w", err)
	}

	return nil
}

func newServerTLSConfig(certPath, keyPath, clientCAPath string) (*tls.Config, error) {
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return nil, fmt.Errorf("load server certificate and private key: %w", err)
	}

	clientCAPEM, err := os.ReadFile(clientCAPath) //nolint:gosec // Intentionally passing clientCAPath
	if err != nil {
		return nil, fmt.Errorf("read client CA certificate: %w", err)
	}

	clientCAs := x509.NewCertPool()
	if !clientCAs.AppendCertsFromPEM(clientCAPEM) {
		return nil, fmt.Errorf("parse client CA certificate")
	}

	return &tls.Config{
		Certificates: []tls.Certificate{cert},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    clientCAs,
		MinVersion:   tls.VersionTLS13,
	}, nil
}

func fetchInstanceID(ctx context.Context) (string, error) {
	var metadataToken string

	if err := requests.
		URL("http://169.254.169.254/latest/api/token").
		Header("X-aws-ec2-metadata-token-ttl-seconds", "60").
		Method("PUT").
		ToString(&metadataToken).
		Fetch(ctx); err != nil {
		return "", fmt.Errorf("get token: %w", err)
	}

	var instanceID string
	if err := requests.
		URL("http://169.254.169.254/latest/meta-data/instance-id").
		Header("X-aws-ec2-metadata-token", metadataToken).
		ToString(&instanceID).
		Fetch(ctx); err != nil {
		return "", fmt.Errorf("get instance-id: %w", err)
	} else if instanceID == "" {
		return "", fmt.Errorf("empty instance-id")
	}

	return instanceID, nil
}
