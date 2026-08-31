//go:build aws && openbao

package aws

import (
	"bytes"
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	secretsmanagertypes "github.com/aws/aws-sdk-go-v2/service/secretsmanager/types"
	"github.com/carlmjohnson/requests"

	"github.com/keepsmith/agent/internal/buildinfo"
	"github.com/keepsmith/agent/internal/curlargs"
	agentv1 "github.com/keepsmith/agent/internal/generated/grpc/agent/v1"
	openbaov1 "github.com/keepsmith/agent/internal/generated/grpc/openbao/v1"
	sharedv1 "github.com/keepsmith/agent/internal/generated/grpc/shared/v1"
	"github.com/keepsmith/agent/internal/signing"
	"github.com/keepsmith/agent/internal/stackproviders/openbao/httpclient"
	openbaosigning "github.com/keepsmith/agent/internal/stackproviders/openbao/signing"
	openbaotypes "github.com/keepsmith/agent/internal/stackproviders/openbao/types"
	"github.com/keepsmith/agent/internal/types"
)

// EC2Client is an EC2 client.
type EC2Client interface {
	DescribeInstances(ctx context.Context, params *ec2.DescribeInstancesInput, optFns ...func(*ec2.Options)) (*ec2.DescribeInstancesOutput, error)
}

// SecretsManagerClient is a secrets manager client.
type SecretsManagerClient interface {
	DescribeSecret(ctx context.Context, params *secretsmanager.DescribeSecretInput, optFns ...func(*secretsmanager.Options)) (*secretsmanager.DescribeSecretOutput, error)
	GetSecretValue(ctx context.Context, params *secretsmanager.GetSecretValueInput, optFns ...func(*secretsmanager.Options)) (*secretsmanager.GetSecretValueOutput, error)
	PutSecretValue(ctx context.Context, params *secretsmanager.PutSecretValueInput, optFns ...func(*secretsmanager.Options)) (*secretsmanager.PutSecretValueOutput, error)
	CreateSecret(ctx context.Context, params *secretsmanager.CreateSecretInput, optFns ...func(*secretsmanager.Options)) (*secretsmanager.CreateSecretOutput, error)
	RestoreSecret(ctx context.Context, params *secretsmanager.RestoreSecretInput, optFns ...func(*secretsmanager.Options)) (*secretsmanager.RestoreSecretOutput, error)
}

const (
	doneFile                         = "/var/lib/bootstrap.done"
	initLockKey                      = "cluster-initializing"
	openBaoCACertPath                = "/opt/openbao/tls/ca.crt"
	openBaoClusterOperatorPolicyName = "keepsmith-cluster-operator"
	openBaoGithubBaseURL             = "https://github.com/openbao/openbao/releases"
	workDir                          = "/tmp/work"
)

const (
	discoveryAttempts     = 6               // discoveryAttempts is the number of discovery attempts to make.
	discoveryInterval     = 5 * time.Second // discoveryInterval is the interval between attempts to discover an active cluster.
	discoveryProbeTimeout = 5 * time.Second // peerProbeTimeout is the timeout for connecting to a peer during cluster discovery.
	openBaoAutojoinTagKey = "tag:keepsmith:openbao-autojoin"
)

// RootToken is the OpenBao root token.
type RootToken string

var (
	//go:embed templates/policy-cluster-operator.hcl
	policyClusterOperator []byte

	//go:embed templates/openssl.cnf
	openSSLConfig string

	//go:embed templates/openbao.hcl
	openBaoConfig string

	//go:embed templates/keepsmith-agent.service
	keepsmithAgentService []byte

	//go:embed templates/agent.env
	keepsmithAgentEnvFile string

	//go:embed templates/sudoers-keepsmith
	keepsmithSudoers []byte

	//go:embed templates/logrotate-openbao
	logrotateOpenBao []byte

	//go:embed templates/openbao-logrotate.service
	openbaoLogrotateService []byte

	//go:embed templates/openbao-logrotate.timer
	openbaoLogrotateTimer []byte
)

// EC2Bootstrapper bootstraps an EC2 instance with a Keepsmith OpenBao installation.
type EC2Bootstrapper struct {
	params               EC2BootstrapperParams
	leaser               types.Leaser
	caStore              *OpenBaoCAStore
	ec2Client            EC2Client
	secretsManagerClient SecretsManagerClient
	apiClient            agentv1.NodeServiceClient
	httpClient           openbaotypes.OpenBaoHTTPClient
	buildCmd             types.CommandFunc // commandFunc builds commands to execute in the workDir
	logger               *slog.Logger
}

// EC2BootstrapperParams are the parameters required to bootstrap an EC2 instance.
type EC2BootstrapperParams struct {
	APICACertPEM                                       string `env:"API_CA_CERT_PEM" optional:"true"`
	APIEndpoint                                        string `env:"API_ENDPOINT"`
	APIMTLSClientCertPEM                               string `env:"API_MTLS_CLIENT_CERT_PEM"`
	APIMTLSClientKeySecretARN                          string `env:"API_MTLS_CLIENT_KEY_SECRET_ARN"`
	AgentStateBucketName                               string `env:"AGENT_STATE_BUCKET_NAME"`
	AgentURL                                           string `env:"AGENT_URL"`
	Home                                               string `env:"HOME"`
	KMSSealKeyARN                                      string `env:"KMS_SEAL_KEY_ARN"`
	OpenBaoAuditLogsBucketName                         string `env:"OPENBAO_AUDIT_LOGS_BUCKET_NAME"`
	OpenBaoCASecretName                                string `env:"OPENBAO_CA_SECRET_NAME"`
	OpenBaoDNSName                                     string `env:"OPENBAO_DNS_NAME"`
	OpenBaoGithubDebPath                               string `env:"OPENBAO_GITHUB_DEB_PATH"`
	OpenBaoInstanceRoleARN                             string `env:"OPENBAO_INSTANCE_ROLE_ARN"`
	OpenBaoLogLevel                                    string `env:"OPENBAO_LOG_LEVEL"`
	OpenBaoRaftAutopilotDeadServerLastContactThreshold string `env:"OPENBAO_RAFT_AUTOPILOT_DEAD_SERVER_LAST_CONTACT_THRESHOLD"`
	OpenBaoRaftAutopilotMinQuorum                      string `env:"OPENBAO_RAFT_AUTOPILOT_MIN_QUORUM"`
	OpenBaoRecoveryShares                              string `env:"OPENBAO_RECOVERY_SHARES"`
	OpenBaoRecoveryThreshold                           string `env:"OPENBAO_RECOVERY_THRESHOLD"`
	OpenBaoRootCredentialsSecretName                   string `env:"OPENBAO_ROOT_CREDENTIALS_SECRET_NAME"`
	OpenBaoSnapshotsBucketName                         string `env:"OPENBAO_SNAPSHOTS_BUCKET_NAME"`
	OpenBaoVersion                                     string `env:"OPENBAO_VERSION"`
	StackID                                            string `env:"STACK_ID"`

	// developmentBuildParams holds parameters required only by development
	// builds.
	developmentBuildParams //nolint:unused
}

// NewEC2Bootstrapper returns a new EC2Bootstrapper.
func NewEC2Bootstrapper(
	params EC2BootstrapperParams,
	leaser types.Leaser,
	ec2Client EC2Client,
	secretsManagerClient SecretsManagerClient,
	apiClient agentv1.NodeServiceClient,
	logger *slog.Logger,
) *EC2Bootstrapper {
	buildCmd := workDirCommandFunc(exec.CommandContext)

	return &EC2Bootstrapper{
		params:               params,
		leaser:               leaser,
		caStore:              NewOpenBaoCAStore(secretsManagerClient, params.OpenBaoCASecretName, buildCmd, workDir, logger),
		ec2Client:            ec2Client,
		secretsManagerClient: secretsManagerClient,
		apiClient:            apiClient,
		httpClient:           httpclient.New(openBaoCACertPath),
		buildCmd:             buildCmd,
		logger:               logger,
	}
}

// Bootstrap bootstraps an EC2 instance.
func (b *EC2Bootstrapper) Bootstrap(ctx context.Context) (err error) {
	b.logger.Info("Starting bootstrap", "stack_id", b.params.StackID, "openbao_version", b.params.OpenBaoVersion, "version", buildinfo.String())

	var done bool
	if done, err = isDone(); err != nil {
		return err
	} else if done {
		return errors.New("bootstrap file exists")
	}

	if err = os.MkdirAll(workDir, 0700); err != nil {
		return fmt.Errorf("make work dir: %w", err)
	}

	defer func() {
		os.RemoveAll(workDir) //nolint:errcheck

		if err == nil {
			if writeErr := os.WriteFile(doneFile, []byte("1"), 0600); writeErr != nil {
				b.logger.Error("Unable to write bootstrap done file", "err", writeErr)
			}
		}
	}()

	if err = b.mountVolumes(ctx); err != nil {
		return fmt.Errorf("mount volumes: %w", err)
	}

	if err = b.installOpenBao(ctx); err != nil {
		return fmt.Errorf("install OpenBao: %w", err)
	}

	if err = b.maybeInstallDevelopmentExtras(ctx); err != nil {
		return fmt.Errorf("development extras: %w", err)
	}

	ec2Metadata, err := b.fetchEC2Metadata(ctx)
	if err != nil {
		return fmt.Errorf("fetch EC2 metadata: %w", err)
	}

	if err := b.ensureCA(ctx); err != nil {
		return fmt.Errorf("ensure CA: %w", err)
	}

	if err := b.generateOpenBaoCerts(ctx, ec2Metadata); err != nil {
		return fmt.Errorf("generate certs: %w", err)
	}

	if err := b.validateNode(ctx, ec2Metadata.instanceID); err != nil {
		return fmt.Errorf("validate node: %w", err)
	}

	if err := b.startOpenBao(ctx, ec2Metadata); err != nil {
		return fmt.Errorf("start OpenBao: %w", err)
	}

	if err := b.installAgent(ctx, ec2Metadata); err != nil {
		return fmt.Errorf("install agent: %w", err)
	}

	if err := b.waitForNodeRegistration(ctx, ec2Metadata.instanceID); err != nil {
		return fmt.Errorf("wait for node registration: %w", err)
	}

	if err := b.initCluster(ctx, ec2Metadata); err != nil {
		return fmt.Errorf("init cluster: %w", err)
	}

	return nil
}

const (
	mountWaitInterval    = time.Second
	mountWaitMaxAttempts = 120
)

func (b *EC2Bootstrapper) mountVolumes(ctx context.Context) error {
	volumes := []struct {
		device     string
		mountPoint string
	}{
		{"/dev/xvdf", "/var/log/openbao"},
		{"/dev/xvdg", "/opt/openbao"},
	}
	for _, v := range volumes {
		if err := b.mountVolume(ctx, v.device, v.mountPoint); err != nil {
			return fmt.Errorf("mount %s at %s: %w", v.device, v.mountPoint, err)
		}
	}
	return nil
}

func (b *EC2Bootstrapper) mountVolume(ctx context.Context, device, mountPoint string) error {
	if err := waitFor(ctx, func() error {
		info, err := os.Stat(device)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeDevice == 0 || info.Mode()&os.ModeCharDevice != 0 {
			return fmt.Errorf("%s is not a block device", device)
		}
		return nil
	}, mountWaitInterval, mountWaitMaxAttempts, b.logger); err != nil {
		return fmt.Errorf("wait for device: %w", err)
	}

	blkidCmd := b.buildCmd(ctx, "blkid", device)
	if err := blkidCmd.Run(); err != nil {
		cmd := b.buildCmd(ctx, "mkfs.ext4", "-q", device)
		if err := b.runCmd(cmd); err != nil {
			return fmt.Errorf("format device: %w", err)
		}
	}

	if err := os.MkdirAll(mountPoint, 0755); err != nil { //nolint:gosec
		return fmt.Errorf("mkdir mount point: %w", err)
	}

	cmd := b.buildCmd(ctx, "mount", device, mountPoint)
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("mount device: %w", err)
	}

	f, err := os.OpenFile("/etc/fstab", os.O_APPEND|os.O_WRONLY, 0644) //nolint:gosec // Standard fstab permissions
	if err != nil {
		return fmt.Errorf("open fstab: %w", err)
	}
	if _, err := fmt.Fprintf(f, "%s %s ext4 defaults,nofail 0 2\n", device, mountPoint); err != nil {
		return fmt.Errorf("write fstab: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close fstab: %w", err)
	}

	return nil
}

func (b *EC2Bootstrapper) installOpenBao(ctx context.Context) error {
	debURL := openBaoGithubBaseURL + b.params.OpenBaoGithubDebPath
	sigURL := debURL + ".gpgsig"

	b.logger.Info("Downloading OpenBao", "url", debURL)

	debFilename := fmt.Sprintf("openbao_%s.deb", b.params.OpenBaoVersion)
	cmd := b.buildCmd(ctx,
		"curl",
		curlargs.New(
			debURL,
			curlargs.WithRetryCount(12),
			curlargs.WithOutput(debFilename),
		)...,
	)
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("fetch deb: %w", err)
	}

	if err := openbaosigning.VerifyDeb(ctx, b.buildCmd, b.logger, workDir, debFilename, sigURL); err != nil {
		return fmt.Errorf("verify deb: %w", err)
	}

	cmd = b.buildCmd(ctx, "apt-get", "-o", "DPkg::Lock::Timeout=300", "install", "-y", "./"+debFilename)
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("install deb: %w", err)
	}

	// Stop the service, this may also be possible with policy.rc-d.
	cmd = b.buildCmd(ctx, "systemctl", "stop", "openbao")
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("install deb: %w", err)
	}

	if err := b.installLogrotate(ctx); err != nil {
		return fmt.Errorf("install logrotate: %w", err)
	}

	return nil
}

func (b *EC2Bootstrapper) installLogrotate(ctx context.Context) error {
	if err := os.WriteFile(filepath.Join(workDir, "logrotate-openbao"), logrotateOpenBao, 0600); err != nil {
		return fmt.Errorf("write logrotate config: %w", err)
	}

	cmd := b.buildCmd(ctx,
		"install",
		"-D",
		"-o", "root",
		"-g", "root",
		"-m", "0644",
		"logrotate-openbao",
		"/etc/keepsmith/logrotate-openbao.conf",
	)
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("install logrotate config: %w", err)
	}

	if err := b.installLogrotateTimer(ctx); err != nil {
		return fmt.Errorf("install logrotate timer: %w", err)
	}

	return nil
}

func (b *EC2Bootstrapper) installLogrotateTimer(ctx context.Context) error {
	units := map[string][]byte{
		"openbao-logrotate.service": openbaoLogrotateService,
		"openbao-logrotate.timer":   openbaoLogrotateTimer,
	}

	for name, contents := range units {
		if err := os.WriteFile(filepath.Join(workDir, name), contents, 0600); err != nil {
			return fmt.Errorf("write %s: %w", name, err)
		}

		cmd := b.buildCmd(ctx,
			"install",
			"-o", "root",
			"-g", "root",
			"-m", "0644",
			name,
			filepath.Join("/etc/systemd/system", name),
		)
		if err := b.runCmd(cmd); err != nil {
			return fmt.Errorf("install %s: %w", name, err)
		}
	}

	cmd := b.buildCmd(ctx, "systemctl", "daemon-reload")
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("daemon-reload: %w", err)
	}

	cmd = b.buildCmd(ctx, "systemctl", "enable", "--now", "openbao-logrotate.timer")
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("enable openbao-logrotate.timer: %w", err)
	}

	return nil
}

// EC2Metadata holds AWS EC2 metadata.
type EC2Metadata struct {
	instanceID   string
	instanceType string
	region       string
	privateDNS   string
	privateIPv4  string
}

func (b *EC2Bootstrapper) fetchEC2Metadata(ctx context.Context) (EC2Metadata, error) {
	var metadataToken string

	fetch := func(ctx context.Context, path string) (string, error) {
		var result string
		if err := requests.
			URL("http://169.254.169.254/latest/meta-data/"+path).
			Header("X-aws-ec2-metadata-token", metadataToken).
			ToString(&result).
			Fetch(ctx); err != nil {
			return "", fmt.Errorf("get metadata at %q: %w", path, err)
		} else if result == "" {
			return "", fmt.Errorf("empty metadata at %q", path)
		}

		return result, nil
	}

	if err := requests.
		URL("http://169.254.169.254/latest/api/token").
		Header("X-aws-ec2-metadata-token-ttl-seconds", "600").
		Method("PUT").
		ToString(&metadataToken).
		Fetch(ctx); err != nil {
		return EC2Metadata{}, fmt.Errorf("get token: %w", err)
	}

	instanceID, err := fetch(ctx, "instance-id")
	if err != nil {
		return EC2Metadata{}, err
	}

	instanceType, err := fetch(ctx, "instance-type")
	if err != nil {
		return EC2Metadata{}, err
	}

	region, err := fetch(ctx, "placement/region")
	if err != nil {
		return EC2Metadata{}, err
	}

	privateIPv4, err := fetch(ctx, "local-ipv4")
	if err != nil {
		return EC2Metadata{}, err
	}

	privateDNS, err := fetch(ctx, "local-hostname")
	if err != nil {
		return EC2Metadata{}, err
	}

	return EC2Metadata{
		instanceID:   instanceID,
		instanceType: instanceType,
		region:       region,
		privateIPv4:  privateIPv4,
		privateDNS:   privateDNS,
	}, nil
}

func (b *EC2Bootstrapper) ensureCA(ctx context.Context) error {
	ca, ok, err := b.caStore.Get(ctx)
	if err != nil {
		return fmt.Errorf("get CA: %w", err)
	}

	if !ok {
		b.logger.Info("Generating OpenBao CA", "secret_name", b.params.OpenBaoCASecretName)

		caCertPEM, caKeyPEM, err := b.caStore.Generate(ctx)
		if err != nil {
			return fmt.Errorf("generate CA: %w", err)
		}

		// ca may be overwritten if err is nil. If this happens we have to re-write
		// the files, so returning early here is not possible. In some flows the
		// files are written twice, but this is harmless.
		if ca, err = b.caStore.Store(ctx, caCertPEM, caKeyPEM); err != nil {
			return fmt.Errorf("store CA: %w", err)
		}
	}

	if err := b.caStore.WriteFiles(ca.CACertPEM, ca.CAKeyPEM); err != nil {
		return fmt.Errorf("write CA: %w", err)
	}

	return nil
}

func (b *EC2Bootstrapper) generateOpenBaoCerts(ctx context.Context, ec2Metadata EC2Metadata) error {
	cmd := b.buildCmd(ctx,
		"openssl",
		"genrsa",
		"-out",
		"server.key",
		"4096",
	)
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("generate server.key: %w", err)
	}

	// Generate alternate names section, usually just the private and local ipv4
	// and local hostname of the instance.
	ips := []string{ec2Metadata.privateIPv4, "127.0.0.1"}
	hosts := []string{ec2Metadata.privateDNS}
	extraHosts, err := b.extraOpenBaoServerAltDNSNames(ctx)
	if err != nil {
		b.logger.Error("Error fetching extra alternate names", "err", err)
	}
	hosts = append(hosts, extraHosts...)

	var altNamesSection strings.Builder
	for i, ip := range ips {
		fmt.Fprintf(&altNamesSection, "IP.%d = %s\n", i+1, ip)
	}
	for i, host := range hosts {
		fmt.Fprintf(&altNamesSection, "DNS.%d = %s\n", i+len(ips), host)
	}

	if err := os.WriteFile(
		filepath.Join(workDir, "openssl.cnf"),
		fmt.Appendf(nil, openSSLConfig, altNamesSection.String()),
		0600,
	); err != nil {
		return fmt.Errorf("write openssl.cnf: %w", err)
	}

	cmd = b.buildCmd(ctx,
		"openssl",
		"req",
		"-new",
		"-key", "server.key",
		"-out", "server.csr",
		"-config", "openssl.cnf",
	)
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("generate server.csr: %w", err)
	}

	cmd = b.buildCmd(ctx,
		"openssl",
		"x509",
		"-req",
		"-in", "server.csr",
		"-CA", "ca.crt",
		"-CAkey", "ca.key",
		"-CAcreateserial",
		"-out", "server.crt",
		"-days", "825",
		"-sha256",
		"-extensions", "v3_req",
		"-extfile", "openssl.cnf",
	)
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("generate server.crt: %w", err)
	}

	cmd = b.buildCmd(ctx,
		"sh",
		"-c",
		"cat server.crt ca.crt > bundle.crt",
	)
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("cat bundle.crt: %w", err)
	}

	installs := []struct {
		src      string
		destFile string
		mode     string
	}{
		{
			src:      "ca.crt",
			destFile: "ca.crt",
			mode:     "0644",
		},
		{
			src:      "server.key",
			destFile: "tls.key",
			mode:     "0600",
		},
		{
			src:      "bundle.crt",
			destFile: "tls.crt",
			mode:     "0644",
		},
	}
	for _, install := range installs {
		cmd = b.buildCmd(ctx,
			"install",
			"-o", "openbao",
			"-g", "openbao",
			"-m", install.mode,
			install.src,
			filepath.Join("/opt/openbao/tls", install.destFile),
		)
		if err := b.runCmd(cmd); err != nil {
			return fmt.Errorf("install %s: %w", install.src, err)
		}
	}

	// Delete CA key for safety, will be removed on cleanup of temp dir anyway.
	if err := os.RemoveAll(filepath.Join(workDir, "ca.key")); err != nil {
		return fmt.Errorf("remove CA key: %w", err)
	}

	return nil
}

func (b *EC2Bootstrapper) validateNode(ctx context.Context, instanceID string) error {
	const validateNodeInterval = 20 * time.Second
	const validateNodeMaxAttempts = 6

	// There is a race condition waiting for the TLS cert to become available in
	// the control plane. Retry to workaround this.
	return waitFor(
		ctx,
		func() error {
			if _, err := b.apiClient.ValidateNode(ctx, &agentv1.ValidateNodeRequest{
				NodeIdentity: &sharedv1.NodeIdentity{
					CloudProvider:   sharedv1.CloudProvider_CLOUD_PROVIDER_AWS,
					CloudInstanceId: instanceID,
				},
				ValidationData: &agentv1.ValidateNodeRequest_Openbao{
					Openbao: &openbaov1.NodeValidation{
						OpenbaoVersion: b.params.OpenBaoVersion,
					},
				},
			}); err != nil {
				return fmt.Errorf("validate node: %w", err)
			}

			return nil
		},
		validateNodeInterval,
		validateNodeMaxAttempts,
		b.logger,
	)
}

const (
	primaryAuditLogsDir   = "/var/log/openbao"           // dedicated volume
	secondaryAuditLogsDir = "/var/log/openbao-secondary" // root volume
	auditLogsDirMode      = 0750                         // allow traversal by group for agent to upload
	pluginsDir            = "/opt/openbao/plugins"
)

func (b *EC2Bootstrapper) startOpenBao(ctx context.Context, ec2Metadata EC2Metadata) error {
	cmd := b.buildCmd(ctx, "chown", "openbao:openbao", primaryAuditLogsDir)
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("chown primary audit log dir: %w", err)
	}
	cmd = b.buildCmd(ctx, "chmod", fmt.Sprintf("%04o", auditLogsDirMode), primaryAuditLogsDir)
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("chmod primary audit log dir: %w", err)
	}

	if err := os.MkdirAll(secondaryAuditLogsDir, auditLogsDirMode); err != nil {
		return fmt.Errorf("make secondary audit log dir: %w", err)
	}
	cmd = b.buildCmd(ctx, "chown", "openbao:openbao", secondaryAuditLogsDir)
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("chown secondary audit log dir: %w", err)
	}

	if err := os.MkdirAll(pluginsDir, 0740); err != nil {
		return fmt.Errorf("make plugins dir: %w", err)
	}
	cmd = b.buildCmd(ctx, "chown", "openbao:openbao", pluginsDir)
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("chown plugins dir: %w", err)
	}

	vars := map[string]string{
		"AWS_REGION":        ec2Metadata.region,
		"EC2_INSTANCE_ID":   ec2Metadata.instanceID,
		"EC2_PRIVATE_DNS":   ec2Metadata.privateDNS,
		"KMS_SEAL_KEY_ARN":  b.params.KMSSealKeyARN,
		"OPENBAO_DNS_NAME":  b.params.OpenBaoDNSName,
		"OPENBAO_LOG_LEVEL": b.params.OpenBaoLogLevel,
		"STACK_ID":          b.params.StackID,
	}
	cfgFile := os.Expand(openBaoConfig, func(key string) string {
		return vars[key]
	})
	if err := os.WriteFile(filepath.Join(workDir, "openbao.hcl"), []byte(cfgFile), 0600); err != nil {
		return fmt.Errorf("write OpenBao config: %w", err)
	}

	cmd = b.buildCmd(ctx,
		"install",
		"-o", "openbao",
		"-g", "openbao",
		"-m", "0644",
		"openbao.hcl",
		"/etc/openbao/openbao.hcl",
	)
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("install OpenBao config: %w", err)
	}

	cmd = b.buildCmd(ctx, "systemctl", "enable", "--now", "openbao")
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("systemctl start: %w", err)
	}

	return nil
}

func (b *EC2Bootstrapper) installAgent(ctx context.Context, ec2Metadata EC2Metadata) error {
	cmd := b.buildCmd(ctx,
		"useradd",
		"--system",
		"--no-create-home",
		"--shell", "/usr/sbin/nologin",
		"--groups", "openbao",
		"keepsmith",
	)
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("create keepsmith user: %w", err)
	}

	if err := os.WriteFile(filepath.Join(workDir, "sudoers-keepsmith"), keepsmithSudoers, 0600); err != nil {
		return fmt.Errorf("write sudoers: %w", err)
	}
	cmd = b.buildCmd(ctx,
		"install",
		"-o", "root",
		"-g", "root",
		"-m", "0440",
		"sudoers-keepsmith",
		"/etc/sudoers.d/keepsmith",
	)
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("install sudoers: %w", err)
	}

	cmd = b.buildCmd(ctx,
		"curl",
		curlargs.New(
			b.params.AgentURL,
			curlargs.WithRetryCount(12),
			curlargs.WithOutput("keepsmith-agent"),
		)...,
	)
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("download agent: %w", err)
	}

	sigURL := b.params.AgentURL + ".sig"
	if err := signing.VerifyBinary(ctx, b.buildCmd, b.logger, workDir, "keepsmith-agent", sigURL); err != nil {
		return fmt.Errorf("verify agent: %w", err)
	}

	const binDir = "/opt/keepsmith/bin"
	if err := os.MkdirAll(binDir, 0700); err != nil {
		return fmt.Errorf("mkdir: %w", err)
	}
	cmd = b.buildCmd(ctx, "chown", "--recursive", "keepsmith:keepsmith", "/opt/keepsmith")
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("chown: %w", err)
	}

	cmd = b.buildCmd(ctx,
		"install",
		"-m", "0755",
		"-o", "keepsmith",
		"-g", "keepsmith",
		"keepsmith-agent",
		binDir+"/keepsmith-agent",
	)
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("install agent binary: %w", err)
	}

	if err := os.WriteFile(filepath.Join(workDir, "keepsmith-agent.service"), keepsmithAgentService, 0600); err != nil {
		return fmt.Errorf("write OpenBao config: %w", err)
	}
	cmd = b.buildCmd(ctx,
		"install",
		"-m", "0644",
		"keepsmith-agent.service",
		"/etc/systemd/system/",
	)
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("install agent service: %w", err)
	}

	vars := map[string]string{
		"agent_state_bucket_name":        b.params.AgentStateBucketName,
		"api_ca_cert_pem":                b.params.APICACertPEM,
		"api_endpoint":                   b.params.APIEndpoint,
		"api_mtls_client_cert_pem":       b.params.APIMTLSClientCertPEM,
		"api_mtls_client_key_secret_arn": b.params.APIMTLSClientKeySecretARN,
		"audit_logs_bucket_name":         b.params.OpenBaoAuditLogsBucketName,
		"aws_ec2_instance_id":            ec2Metadata.instanceID,
		"aws_ec2_instance_type":          ec2Metadata.instanceType,
		"aws_region":                     ec2Metadata.region,
		"root_credentials_secret_name":   b.params.OpenBaoRootCredentialsSecretName,
		"snapshots_bucket_name":          b.params.OpenBaoSnapshotsBucketName,
		"stack_id":                       b.params.StackID,
	}
	envFile := os.Expand(keepsmithAgentEnvFile, func(key string) string {
		return vars[key]
	})

	if err := os.WriteFile(filepath.Join(workDir, "agent.env"), []byte(envFile), 0600); err != nil {
		return fmt.Errorf("write OpenBao env file: %w", err)
	}
	cmd = b.buildCmd(ctx,
		"install",
		"-D",
		"-o", "keepsmith",
		"-g", "keepsmith",
		"-m", "0600",
		"agent.env",
		"/etc/keepsmith/agent.env",
	)
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("install agent env file: %w", err)
	}

	cmd = b.buildCmd(ctx, "systemctl", "daemon-reload")
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("daemon reload: %w", err)
	}

	cmd = b.buildCmd(ctx, "systemctl", "enable", "--now", "keepsmith-agent.service")
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("enable agent: %w", err)
	}

	return nil
}

func (b *EC2Bootstrapper) waitForNodeRegistration(ctx context.Context, instanceID string) error {
	const (
		interval = 10 * time.Second
		timeout  = 5 * time.Minute
	)

	timer := time.NewTimer(0)
	defer timer.Stop()

	ctx, cancel := context.WithTimeoutCause(ctx, timeout, fmt.Errorf("timed out after %v waiting for node registration", timeout))
	defer cancel()

	var err error
	for {
		select {
		case <-timer.C:
			var resp *agentv1.GetNodeRegistrationStatusResponse
			resp, err = b.apiClient.GetNodeRegistrationStatus(ctx, &agentv1.GetNodeRegistrationStatusRequest{
				NodeIdentity: &sharedv1.NodeIdentity{
					CloudProvider:   sharedv1.CloudProvider_CLOUD_PROVIDER_AWS,
					CloudInstanceId: instanceID,
				},
			})
			if err != nil {
				b.logger.Info("Failed to check node registration", "err", err)
				timer.Reset(interval)
				continue
			}

			switch resp.GetStatus() {
			case agentv1.NodeRegistrationStatus_NODE_REGISTRATION_STATUS_UNSPECIFIED:
				return errors.New("node registration status unspecified")
			case agentv1.NodeRegistrationStatus_NODE_REGISTRATION_STATUS_WAITING:
				b.logger.Info("Node not yet registered")
				timer.Reset(interval)
				continue
			case agentv1.NodeRegistrationStatus_NODE_REGISTRATION_STATUS_REGISTERED:
				b.logger.Info("Node registered")
				return nil
			case agentv1.NodeRegistrationStatus_NODE_REGISTRATION_STATUS_FAILED:
				return errors.New("node registration failed")
			default:
				return fmt.Errorf("unexpected node registration status: %s", resp.GetStatus())
			}
		case <-ctx.Done():
			if err != nil {
				return fmt.Errorf("%w: %w", context.Cause(ctx), err)
			}

			return context.Cause(ctx)
		}
	}
}

type initOpenBaoResponse struct {
	RootToken    RootToken `json:"root_token"`
	RecoveryKeys []string  `json:"recovery_keys_b64"`
}

func (b *EC2Bootstrapper) initCluster(ctx context.Context, ec2Metadata EC2Metadata) error {
	if err := waitForCommand(
		ctx,
		func() *exec.Cmd { return b.baoCmd(ctx, "status", "-format", "json") },
		[]int{0, 2},
		5*time.Second,
		b.logger,
	); err != nil {
		return fmt.Errorf("wait for cluster: %w", err)
	}

	if initialized, err := b.isNodeInitialized(ctx); err != nil {
		return fmt.Errorf("check cluster status: %w", err)
	} else if initialized {
		b.logger.Info("This node is already initialized with Raft data.")
		return nil
	}

	for attempt := range discoveryAttempts {
		discovered, err := b.discoverCluster(ctx, ec2Metadata.instanceID)
		if err != nil {
			return fmt.Errorf("discover cluster: %w", err)
		}
		if discovered {
			b.logger.Info("Cluster discovered. This node will join via retry_join")
			return nil
		}

		if attempt < discoveryAttempts-1 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(discoveryInterval):
			}
		}
	}

	b.logger.Info("Initializing new cluster")

	owner, isHeld, err := b.leaser.IsHeld(ctx, initLockKey)
	if err != nil {
		return fmt.Errorf("is held: %w", err)
	}

	// Check for a stale owner
	if isHeld {
		output, err := b.ec2Client.DescribeInstances(ctx, &ec2.DescribeInstancesInput{InstanceIds: []string{owner}})
		if err != nil {
			return fmt.Errorf("describe instances: %w", err)
		}

		if isInstanceTerminated(output) {
			b.logger.Warn("Stale lock detected, removing", "owner", owner)
			if err := b.removeLock(ctx, owner); err != nil {
				return fmt.Errorf("remove lock: %w", err)
			}
			isHeld = false
		} else {
			b.logger.Info("Existing lock detected", "owner", owner)
		}
	}

	if isHeld {
		b.logger.Info("Another instance holds the init lock. This instance will join via retry_join")
		return nil
	}

	var attempts int
	var lease types.Lease
	for {
		lease, err = b.leaser.Lease(ctx, initLockKey, ec2Metadata.instanceID)
		if err != nil {
			if errors.Is(err, types.ErrLeaseRetriable) && attempts < 3 {
				attempts++
				time.Sleep(2 * time.Second)
				continue
			}
			if errors.Is(err, types.ErrLeaseUnavailable) {
				b.logger.Info("Another instance holds the init lock. This instance will join via retry_join")
				return nil
			}
			return fmt.Errorf("lease init key: %w", err)
		}

		break
	}

	b.logger.Info("Init lock acquired. Initializing cluster...")

	var stdout bytes.Buffer
	cmd := b.baoCmd(ctx,
		"operator",
		"init",
		"-recovery-shares", fmt.Sprint(b.params.OpenBaoRecoveryShares),
		"-recovery-threshold", fmt.Sprint(b.params.OpenBaoRecoveryThreshold),
		"-format", "json",
	)
	cmd.Stdout = &stdout
	if err = cmd.Run(); err != nil {
		if releaseErr := b.leaser.Release(ctx, lease); releaseErr != nil {
			b.logger.Error("Error releasing init lock", "err", releaseErr)
		}

		return fmt.Errorf("init OpenBao: %w", err)
	}

	var resp initOpenBaoResponse
	if err := json.Unmarshal(stdout.Bytes(), &resp); err != nil {
		return fmt.Errorf("unmarshal secrets: %w", err)
	} else if resp.RootToken == "" || len(resp.RecoveryKeys) == 0 {
		return errors.New("missing secrets in response")
	}

	if err := b.storeCredentials(ctx, resp); err != nil {
		return fmt.Errorf("store credentials: %w", err)
	}

	// Cluster must be unsealed before configuring authentication.
	if err := waitForCommand(
		ctx,
		func() *exec.Cmd { return b.baoCmd(ctx, "status", "-format", "json") },
		[]int{0},
		5*time.Second,
		b.logger,
	); err != nil {
		return fmt.Errorf("wait for command: %w", err)
	}

	// The root token is used to configure IAM access for Keepsmith cluster
	// operator role, and then discarded.
	if err := b.configureIAM(ctx, resp.RootToken, ec2Metadata.region); err != nil {
		return fmt.Errorf("configure IAM: %w", err)
	}

	b.logger.Info("Cluster initialization complete")

	return nil
}

func (b *EC2Bootstrapper) storeCredentials(ctx context.Context, initResp initOpenBaoResponse) error {
	secretBytes, err := json.Marshal(initResp)
	if err != nil {
		return fmt.Errorf("marshal secret: %w", err)
	}

	secretName := b.params.OpenBaoRootCredentialsSecretName
	b.logger.Info("Storing root credentials in AWS secrets manager", "secret_name", secretName)

	describeSecretOutput, err := b.secretsManagerClient.DescribeSecret(ctx, &secretsmanager.DescribeSecretInput{SecretId: aws.String(secretName)})
	if err != nil {
		var notFound *secretsmanagertypes.ResourceNotFoundException
		if errors.As(err, &notFound) {
			_, err = b.secretsManagerClient.CreateSecret(ctx, &secretsmanager.CreateSecretInput{
				Name:         aws.String(secretName),
				SecretString: aws.String(string(secretBytes)),
			})
			if err != nil {
				return fmt.Errorf("create secret: %w", err)
			}

			return nil
		}

		return fmt.Errorf("describe secret: %w", err)
	}

	_, err = b.secretsManagerClient.PutSecretValue(ctx, &secretsmanager.PutSecretValueInput{
		SecretId:     describeSecretOutput.ARN,
		SecretString: aws.String(string(secretBytes)),
	})
	if err != nil {
		return fmt.Errorf("put secret value: %w", err)
	}

	return nil
}

func (b *EC2Bootstrapper) configureIAM(ctx context.Context, rootToken RootToken, region string) error {
	b.logger.Info("Configuring IAM authentication")

	cmd := b.baoCmd(ctx,
		"auth",
		"enable",
		"-path", "keepsmith-internal",
		"aws",
	)
	cmd.Env = append(cmd.Env, "BAO_TOKEN="+string(rootToken))
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("enable AWS auth: %w", err)
	}

	cmd = b.baoCmd(ctx,
		"write",
		fmt.Sprintf("auth/%s/config/client", openbaotypes.AuthenticatorMountClusterOperator),
		fmt.Sprintf("sts_endpoint=https://sts.%s.amazonaws.com", region),
		"sts_region="+region,
	)
	cmd.Env = append(cmd.Env, "BAO_TOKEN="+string(rootToken))
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("configure STS endpoint: %w", err)
	}

	cmd = b.baoCmd(ctx,
		"policy",
		"write",
		openBaoClusterOperatorPolicyName,
		"-",
	)
	cmd.Env = append(cmd.Env, "BAO_TOKEN="+string(rootToken))
	cmd.Stdin = bytes.NewReader(policyClusterOperator)
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("write cluster operator policy: %w", err)
	}

	cmd = b.baoCmd(ctx,
		"write",
		fmt.Sprintf("auth/%s/role/%s", openbaotypes.AuthenticatorMountClusterOperator, openbaotypes.AuthenticatorRoleClusterOperator),
		"auth_type=iam",
		"bound_iam_principal_arn="+b.params.OpenBaoInstanceRoleARN,
		"policies="+openBaoClusterOperatorPolicyName,
		"token_ttl=5m",
		"token_max_ttl=15m",
		"resolve_aws_unique_ids=false",
	)
	cmd.Env = append(cmd.Env, "BAO_TOKEN="+string(rootToken))
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("bind IAM role: %w", err)
	}

	cmd = b.baoCmd(ctx,
		"operator",
		"raft",
		"autopilot",
		"set-config",
		"-cleanup-dead-servers=true",
		"-min-quorum="+cmp.Or(b.params.OpenBaoRaftAutopilotMinQuorum, "3"),
		"-dead-server-last-contact-threshold="+cmp.Or(b.params.OpenBaoRaftAutopilotDeadServerLastContactThreshold, "10m"),
	)
	cmd.Env = append(cmd.Env, "BAO_TOKEN="+string(rootToken))
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("configure raft autopilot: %w", err)
	}

	return nil
}

func (b *EC2Bootstrapper) removeLock(ctx context.Context, owner string) error {
	if err := b.leaser.ForceReleaseIfOwner(ctx, initLockKey, owner); err != nil {
		return fmt.Errorf("force release %s: %w", initLockKey, err)
	}

	return nil
}

func isInstanceTerminated(output *ec2.DescribeInstancesOutput) bool {
	if len(output.Reservations) == 0 {
		return true
	}

	if len(output.Reservations[0].Instances) == 0 {
		return true
	}

	if output.Reservations[0].Instances[0].State == nil {
		return true
	}

	if output.Reservations[0].Instances[0].State.Name == "terminated" {
		return true
	}

	return false
}

func (b *EC2Bootstrapper) isNodeInitialized(ctx context.Context) (bool, error) {
	var stdout bytes.Buffer
	cmd := b.baoCmd(ctx, "status", "-format", "json")
	cmd.Stdout = &stdout
	err := cmd.Run()
	var exitCode int
	if cmd.ProcessState == nil {
		return false, fmt.Errorf("get bao status: %w", err)
	}
	exitCode = cmd.ProcessState.ExitCode()
	if exitCode != 0 && exitCode != 2 {
		return false, fmt.Errorf("get bao status: unexpected exit code %d", exitCode)
	}

	var status struct {
		Initialized bool `json:"initialized"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &status); err != nil {
		return false, fmt.Errorf("unmarshal bao status: %w", err)
	}

	return status.Initialized, nil
}

// discoverCluster attempts to discover an already running cluster.
func (b *EC2Bootstrapper) discoverCluster(ctx context.Context, selfInstanceID string) (bool, error) {
	output, err := b.ec2Client.DescribeInstances(ctx, &ec2.DescribeInstancesInput{
		Filters: []ec2types.Filter{
			{Name: aws.String(openBaoAutojoinTagKey), Values: []string{b.params.StackID}},
			{Name: aws.String("instance-state-name"), Values: []string{"running"}},
		},
	})
	if err != nil {
		return false, fmt.Errorf("describe instances: %w", err)
	}

	var addrs []string
	for _, reservation := range output.Reservations {
		for _, instance := range reservation.Instances {
			if aws.ToString(instance.InstanceId) == selfInstanceID || instance.PrivateIpAddress == nil {
				continue
			}
			addrs = append(addrs, fmt.Sprintf("https://%s:8200", aws.ToString(instance.PrivateIpAddress)))
		}
	}

	if len(addrs) == 0 {
		return false, nil
	}

	results := make(chan bool, len(addrs))
	for _, addr := range addrs {
		go func() {
			initialized, err := b.probePeerInitialized(ctx, addr)
			if err != nil {
				b.logger.Debug("Peer initialization probe failed", "addr", addr, "err", err)
			}
			results <- initialized
		}()
	}

	for range addrs {
		if <-results {
			return true, nil
		}
	}

	return false, nil
}

// probePeerInitialized reports whether the peer at addr is part of an
// initialized cluster.
func (b *EC2Bootstrapper) probePeerInitialized(ctx context.Context, addr string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, discoveryProbeTimeout)
	defer cancel()

	return httpclient.GetHealthInitialized(ctx, addr, b.httpClient)
}

func (b *EC2Bootstrapper) baoCmd(ctx context.Context, args ...string) *exec.Cmd {
	cmd := b.buildCmd(ctx, "bao", args...)
	cmd.Env = append(cmd.Env, "BAO_ADDR=https://127.0.0.1:8200")
	cmd.Env = append(cmd.Env, "BAO_CACERT="+openBaoCACertPath)
	return cmd
}

func (b *EC2Bootstrapper) runCmd(cmd *exec.Cmd) error {
	if output, err := cmd.CombinedOutput(); err != nil {
		var exitCode *int
		if cmd.ProcessState != nil {
			exitCodeVal := cmd.ProcessState.ExitCode()
			exitCode = &exitCodeVal
		}
		b.logger.Error("Command failed", "name", cmd.Path, "args", cmd.Args, "exit_code", exitCode, "output", string(output))
		return fmt.Errorf("run command: %w", err)
	}

	return nil
}

func isDone() (bool, error) {
	if _, err := os.Stat(doneFile); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, fmt.Errorf("stat file: %w", err)
	}

	return true, nil
}
