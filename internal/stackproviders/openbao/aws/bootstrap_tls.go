// SPDX-License-Identifier: MPL-2.0

//go:build aws && openbao

package aws

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/ssm"
)

const (
	openBaoNodectlTLSDir = "/etc/keepsmith/openbao-nodectl/tls"
	openBaoNodectlUser   = "keepsmith-openbao-nodectl"
	nodeExporterTLSDir   = "/etc/keepsmith/node-exporter/tls"
	nodeExporterUser     = "prometheus"
)

// SSMClient is an SSM client.
type SSMClient interface {
	GetParameter(ctx context.Context, params *ssm.GetParameterInput, optFns ...func(*ssm.Options)) (*ssm.GetParameterOutput, error)
	PutParameter(ctx context.Context, params *ssm.PutParameterInput, optFns ...func(*ssm.Options)) (*ssm.PutParameterOutput, error)
}

// TLSBootstrapperParams are the parameters for bootstrapping TLS for a
// supporting service such as node-exporter or openbao-nodectl.
type TLSBootstrapperParams struct {
	ServerIdentityParameterName string `env:"KEEPSMITH_SERVER_IDENTITY_PARAMETER_NAME"`
	ClientCAParameterName       string `env:"KEEPSMITH_CLIENT_CA_PARAMETER_NAME"`
}

type tlsBootstrapperConfig struct {
	serviceName    string
	destinationDir string
	serviceUser    string
	serviceGroup   string
}

type serverIdentity struct {
	CertPEM []byte
	KeyPEM  []byte
}

type serverIdentityJSON struct {
	CertPEM   string `json:"cert_pem"`
	KeyPEM    string `json:"key_pem"`
	CACertPEM string `json:"ca_cert_pem"`
}

type installedTLSMaterial struct {
	certPEM     []byte
	keyPEM      []byte
	clientCAPEM []byte
}

type (
	lookupIDsFunc func(string, string) (int, int, error)
	chownFunc     func(string, int, int) error
)

// TLSBootstrapper bootstraps the TLS material used by one auxiliary OpenBao
// service.
type TLSBootstrapper struct {
	params    TLSBootstrapperParams
	cfg       tlsBootstrapperConfig
	ssmClient SSMClient
	logger    *slog.Logger
	now       func() time.Time
	lookupIDs lookupIDsFunc
	chownFunc chownFunc
}

// NewOpenBaoNodectlTLSBootstrapper returns a bootstrapper for the OpenBao
// nodectl server identity.
func NewOpenBaoNodectlTLSBootstrapper(params TLSBootstrapperParams, ssmClient SSMClient, logger *slog.Logger) *TLSBootstrapper {
	return newTLSBootstrapper(
		params,
		tlsBootstrapperConfig{
			serviceName:    "openbao-nodectl",
			destinationDir: openBaoNodectlTLSDir,
			serviceUser:    openBaoNodectlUser,
			serviceGroup:   openBaoNodectlUser,
		},
		ssmClient,
		lookupUserAndGroupIDs,
		os.Chown,
		logger,
	)
}

// NewNodeExporterTLSBootstrapper returns a bootstrapper for the
// node_exporter server identity.
func NewNodeExporterTLSBootstrapper(params TLSBootstrapperParams, ssmClient SSMClient, logger *slog.Logger) *TLSBootstrapper {
	return newTLSBootstrapper(
		params,
		tlsBootstrapperConfig{
			serviceName:    "node-exporter",
			destinationDir: nodeExporterTLSDir,
			serviceUser:    nodeExporterUser,
			serviceGroup:   nodeExporterUser,
		},
		ssmClient,
		lookupUserAndGroupIDs,
		os.Chown,
		logger,
	)
}

func newTLSBootstrapper(
	params TLSBootstrapperParams,
	config tlsBootstrapperConfig,
	ssmClient SSMClient,
	lookupIDs lookupIDsFunc,
	chownFunc chownFunc,
	logger *slog.Logger,
) *TLSBootstrapper {
	return &TLSBootstrapper{
		params:    params,
		cfg:       config,
		ssmClient: ssmClient,
		logger:    logger,
		now:       time.Now,
		lookupIDs: lookupIDs,
		chownFunc: chownFunc,
	}
}

// Bootstrap bootstraps the configured TLS material.
func (b *TLSBootstrapper) Bootstrap(ctx context.Context) error {
	identityValue, identityVersion, err := b.getParameter(ctx, b.params.ServerIdentityParameterName, true)
	if err != nil {
		return fmt.Errorf("get server identity: %w", err)
	}

	identity, err := parseServerIdentity(identityValue, b.now())
	if err != nil {
		return fmt.Errorf("validate server identity: %w", err)
	}

	clientCAValue, clientCAVersion, err := b.getParameter(ctx, b.params.ClientCAParameterName, false)
	if err != nil {
		return fmt.Errorf("get client CA: %w", err)
	}
	if _, err := parseCACertificate([]byte(clientCAValue), b.now()); err != nil {
		return fmt.Errorf("validate client CA: %w", err)
	}

	uid, gid, err := b.lookupIDs(b.cfg.serviceUser, b.cfg.serviceGroup)
	if err != nil {
		return fmt.Errorf("look up service ownership: %w", err)
	}

	versionName := fmt.Sprintf("%d-%d", identityVersion, clientCAVersion)
	material := installedTLSMaterial{
		certPEM:     identity.CertPEM,
		keyPEM:      identity.KeyPEM,
		clientCAPEM: []byte(clientCAValue),
	}
	if err := b.installTLSMaterial(b.cfg.destinationDir, versionName, material, uid, gid); err != nil {
		return fmt.Errorf("install TLS material: %w", err)
	}

	b.logger.Info("Bootstrapped TLS material",
		"service", b.cfg.serviceName,
		"identity_version", identityVersion,
		"client_ca_version", clientCAVersion,
	)
	return nil
}

func (b *TLSBootstrapper) getParameter(ctx context.Context, name string, decrypt bool) (string, int64, error) {
	output, err := b.ssmClient.GetParameter(ctx, &ssm.GetParameterInput{
		Name:           new(name),
		WithDecryption: new(decrypt),
	})
	if err != nil {
		return "", 0, err
	}
	if output.Parameter == nil {
		return "", 0, errors.New("response has no parameter")
	}
	if output.Parameter.Value == nil || *output.Parameter.Value == "" {
		return "", 0, errors.New("parameter has no value")
	}
	if output.Parameter.Version <= 0 {
		return "", 0, errors.New("parameter has no version")
	}
	return *output.Parameter.Value, output.Parameter.Version, nil
}

func parseServerIdentity(encoded string, now time.Time) (serverIdentity, error) {
	var identity serverIdentityJSON
	if err := json.Unmarshal([]byte(encoded), &identity); err != nil {
		return serverIdentity{}, fmt.Errorf("decode JSON: %w", err)
	}
	if identity.CertPEM == "" {
		return serverIdentity{}, errors.New("missing cert_pem")
	}
	if identity.KeyPEM == "" {
		return serverIdentity{}, errors.New("missing key_pem")
	}
	if identity.CACertPEM == "" {
		return serverIdentity{}, errors.New("missing ca_cert_pem")
	}

	certPEM := []byte(identity.CertPEM)
	cert, err := parseSingleCertPEM(certPEM)
	if err != nil {
		return serverIdentity{}, fmt.Errorf("parse server certificate: %w", err)
	}
	if cert.IsCA {
		return serverIdentity{}, errors.New("server certificate is a CA")
	}
	if err := validateCurrent(cert, now); err != nil {
		return serverIdentity{}, fmt.Errorf("validate current: %w", err)
	}
	if !hasExtKeyUsage(cert, x509.ExtKeyUsageServerAuth) {
		return serverIdentity{}, errors.New("server certificate does not allow server authentication")
	}
	if hasExtKeyUsage(cert, x509.ExtKeyUsageClientAuth) {
		return serverIdentity{}, errors.New("server certificate allows client authentication")
	}

	keyPEM := []byte(identity.KeyPEM)
	if err := parseKeyPEM(keyPEM); err != nil {
		return serverIdentity{}, fmt.Errorf("parse server private key: %w", err)
	}
	if _, err := tls.X509KeyPair(certPEM, keyPEM); err != nil {
		return serverIdentity{}, fmt.Errorf("match certificate and private key: %w", err)
	}

	// Verify against CA:
	caCert, err := parseCACertificate([]byte(identity.CACertPEM), now)
	if err != nil {
		return serverIdentity{}, fmt.Errorf("parse server CA: %w", err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(caCert)
	if _, err := cert.Verify(x509.VerifyOptions{
		Roots:       roots,
		KeyUsages:   []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		CurrentTime: now,
	}); err != nil {
		return serverIdentity{}, fmt.Errorf("verify server certificate: %w", err)
	}

	return serverIdentity{CertPEM: certPEM, KeyPEM: keyPEM}, nil
}

func parseKeyPEM(value []byte) error {
	block, rest := pem.Decode(value)
	if block == nil {
		return errors.New("invalid PEM")
	}
	if len(bytes.TrimSpace(rest)) != 0 {
		return errors.New("private key PEM contains additional data")
	}

	var err error
	switch block.Type {
	case "PRIVATE KEY":
		_, err = x509.ParsePKCS8PrivateKey(block.Bytes)
	case "EC PRIVATE KEY":
		_, err = x509.ParseECPrivateKey(block.Bytes)
	case "RSA PRIVATE KEY":
		_, err = x509.ParsePKCS1PrivateKey(block.Bytes)
	default:
		return fmt.Errorf("unexpected PEM block type %q", block.Type)
	}
	return err
}

func parseCACertificate(value []byte, now time.Time) (*x509.Certificate, error) {
	cert, err := parseSingleCertPEM(value)
	if err != nil {
		return nil, err
	}
	if !cert.BasicConstraintsValid || !cert.IsCA {
		return nil, errors.New("certificate is not a CA")
	}
	if cert.KeyUsage&x509.KeyUsageCertSign == 0 {
		return nil, errors.New("CA certificate does not allow certificate signing")
	}
	if err := validateCurrent(cert, now); err != nil {
		return nil, err
	}
	return cert, nil
}

func parseSingleCertPEM(certPEM []byte) (*x509.Certificate, error) {
	block, rest := pem.Decode(certPEM)
	if block == nil {
		return nil, errors.New("invalid PEM")
	}
	if block.Type != "CERTIFICATE" {
		return nil, fmt.Errorf("unexpected PEM block type %q", block.Type)
	}
	if len(bytes.TrimSpace(rest)) != 0 {
		return nil, errors.New("certificate PEM contains additional data")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, err
	}
	return cert, nil
}

func validateCurrent(cert *x509.Certificate, now time.Time) error {
	if now.Before(cert.NotBefore) {
		return fmt.Errorf("certificate is not valid before %s", cert.NotBefore.UTC().Format(time.RFC3339))
	}
	if now.After(cert.NotAfter) {
		return fmt.Errorf("certificate expired at %s", cert.NotAfter.UTC().Format(time.RFC3339))
	}
	return nil
}

func hasExtKeyUsage(cert *x509.Certificate, usage x509.ExtKeyUsage) bool {
	return slices.Contains(cert.ExtKeyUsage, usage)
}

func lookupUserAndGroupIDs(userName, groupName string) (int, int, error) {
	serviceUser, err := user.Lookup(userName)
	if err != nil {
		return 0, 0, fmt.Errorf("look up user %q: %w", userName, err)
	}
	serviceGroup, err := user.LookupGroup(groupName)
	if err != nil {
		return 0, 0, fmt.Errorf("look up group %q: %w", groupName, err)
	}
	uid, err := strconv.Atoi(serviceUser.Uid)
	if err != nil {
		return 0, 0, fmt.Errorf("parse user %q ID: %w", userName, err)
	}
	gid, err := strconv.Atoi(serviceGroup.Gid)
	if err != nil {
		return 0, 0, fmt.Errorf("parse group %q ID: %w", groupName, err)
	}
	return uid, gid, nil
}

func (b *TLSBootstrapper) installTLSMaterial(baseDir, versionName string, material installedTLSMaterial, uid, gid int) error {
	if err := b.ensureDirectory(baseDir, 0, gid, 0750); err != nil {
		return err
	}
	versionsDir := filepath.Join(baseDir, "versions")
	if err := b.ensureDirectory(versionsDir, 0, gid, 0750); err != nil {
		return err
	}

	versionDir := filepath.Join(versionsDir, versionName)
	info, err := os.Lstat(versionDir)
	switch {
	case err == nil:
		if !info.IsDir() {
			return fmt.Errorf("version path %q is not a directory", versionDir)
		}
	case errors.Is(err, os.ErrNotExist):
		if err := b.writeTLSMaterialVersion(versionsDir, versionDir, material, uid, gid); err != nil {
			return err
		}
	default:
		return fmt.Errorf("inspect version directory: %w", err)
	}

	if err := replaceCurrentSymlink(baseDir, filepath.Join("versions", versionName)); err != nil {
		return err
	}
	return nil
}

func (b *TLSBootstrapper) ensureDirectory(path string, uid, gid int, mode os.FileMode) error {
	if err := os.MkdirAll(path, mode); err != nil {
		return fmt.Errorf("create directory %q: %w", path, err)
	}
	if err := b.chownFunc(path, uid, gid); err != nil {
		return fmt.Errorf("set directory %q ownership: %w", path, err)
	}
	if err := os.Chmod(path, mode); err != nil {
		return fmt.Errorf("set directory %q mode: %w", path, err)
	}
	return nil
}

func (b *TLSBootstrapper) writeTLSMaterialVersion(versionsDir, versionDir string, material installedTLSMaterial, uid, gid int) (err error) {
	temporaryDir, err := os.MkdirTemp(versionsDir, ".tmp-")
	if err != nil {
		return fmt.Errorf("create temporary version directory: %w", err)
	}
	defer func() {
		if err != nil {
			os.RemoveAll(temporaryDir) //nolint:errcheck
		}
	}()

	if err = os.Chmod(temporaryDir, 0700); err != nil { //nolint:gosec // The owning process needs directory traversal.
		return fmt.Errorf("set temporary directory mode: %w", err)
	}
	if err = os.WriteFile(filepath.Join(temporaryDir, "tls.crt"), material.certPEM, 0600); err != nil {
		return fmt.Errorf("write server certificate: %w", err)
	}
	if err = os.WriteFile(filepath.Join(temporaryDir, "tls.key"), material.keyPEM, 0600); err != nil {
		return fmt.Errorf("write server private key: %w", err)
	}
	if err = os.WriteFile(filepath.Join(temporaryDir, "client-ca.crt"), material.clientCAPEM, 0600); err != nil {
		return fmt.Errorf("write client CA: %w", err)
	}
	if err = b.setTLSMaterialOwnershipAndModes(temporaryDir, uid, gid); err != nil {
		return err
	}
	if err = os.Rename(temporaryDir, versionDir); err != nil {
		return fmt.Errorf("publish version directory: %w", err)
	}
	return nil
}

func (b *TLSBootstrapper) setTLSMaterialOwnershipAndModes(versionDir string, uid, gid int) error {
	if err := b.chownFunc(versionDir, 0, gid); err != nil {
		return fmt.Errorf("set version directory ownership: %w", err)
	}
	if err := os.Chmod(versionDir, 0750); err != nil { //nolint:gosec // The service group needs directory traversal.
		return fmt.Errorf("set version directory mode: %w", err)
	}
	for _, path := range []string{"tls.crt", "client-ca.crt"} {
		filePath := filepath.Join(versionDir, path)
		if err := b.chownFunc(filePath, 0, gid); err != nil {
			return fmt.Errorf("set %q ownership: %w", path, err)
		}
		if err := os.Chmod(filePath, 0640); err != nil { //nolint:gosec // The service group must read public certificates.
			return fmt.Errorf("set %q mode: %w", path, err)
		}
	}
	keyPath := filepath.Join(versionDir, "tls.key")
	if err := b.chownFunc(keyPath, uid, gid); err != nil {
		return fmt.Errorf("set private key ownership: %w", err)
	}
	if err := os.Chmod(keyPath, 0600); err != nil {
		return fmt.Errorf("set private key mode: %w", err)
	}
	return nil
}

func replaceCurrentSymlink(baseDir, target string) (err error) {
	currentPath := filepath.Join(baseDir, "current")
	if info, statErr := os.Lstat(currentPath); statErr == nil && info.Mode()&os.ModeSymlink == 0 {
		return fmt.Errorf("current path %q is not a symlink", currentPath)
	} else if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return fmt.Errorf("inspect current symlink: %w", statErr)
	}

	temporaryPath := filepath.Join(baseDir, fmt.Sprintf(".current-%d", time.Now().UnixNano()))
	defer func() {
		if err != nil {
			os.Remove(temporaryPath) //nolint:errcheck
		}
	}()
	if err = os.Symlink(target, temporaryPath); err != nil {
		return fmt.Errorf("create temporary current symlink: %w", err)
	}
	if err = os.Rename(temporaryPath, currentPath); err != nil {
		return fmt.Errorf("replace current symlink: %w", err)
	}
	return nil
}
