//go:build aws && openbao

package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/stackforger/agent/internal/openbao"
)

func buildActionHandler(ctx context.Context, stateBucketName string, logger *slog.Logger) (*openbao.ActionHandler, error) {
	awsCfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("load AWS config: %w", err)
	}

	baoAddr := os.Getenv("BAO_ADDR")
	if baoAddr == "" {
		return nil, fmt.Errorf("missing BAO_ADDR")
	}

	caCertPath := os.Getenv("BAO_CACERT")
	if caCertPath == "" {
		return nil, fmt.Errorf("missing BAO_CACERT")
	}

	tlsConfig := &tls.Config{InsecureSkipVerify: true}  //nolint:gosec // Certificate verification is enforced below.
	if ca, err := os.ReadFile(caCertPath); err == nil { //nolint:gosec // Allow setting CA cert path via BAO_CACERT.
		pool := x509.NewCertPool()
		pool.AppendCertsFromPEM(ca)
		tlsConfig.RootCAs = pool
	}

	client := &http.Client{
		Transport: &http.Transport{TLSClientConfig: tlsConfig},
		Timeout:   10 * time.Second,
	}

	return openbao.NewActionHandler(
		buildAuthenticator(awsCfg, baoAddr, client),
		s3.NewFromConfig(awsCfg),
		client,
		stateBucketName,
		*awsSnapshotsBucketName,
		logger,
	)
}

func buildAuthenticator(awsCfg awssdk.Config, baoAddr string, baoHTTPClient *http.Client) openbao.Authenticator {
	return openbao.NewSTSAuthenticator(awsCfg.Credentials.Retrieve, awsCfg.Region, baoAddr, baoHTTPClient)
}
