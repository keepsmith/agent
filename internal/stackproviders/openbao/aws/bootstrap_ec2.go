// SPDX-License-Identifier: MPL-2.0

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
	"regexp"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	ssmtypes "github.com/aws/aws-sdk-go-v2/service/ssm/types"

	cloudprovidersaws "github.com/keepsmith/agent/internal/cloudproviders/aws"
	"github.com/keepsmith/agent/internal/cloudproviders/aws/imds"
	"github.com/keepsmith/agent/internal/stackproviders/openbao/httpclient"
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
	doneFile                         = "/var/lib/keepsmith/bootstrap-openbao.done"
	initLockKey                      = "cluster-initializing"
	openBaoCACertPath                = "/opt/openbao/tls/ca.crt"
	openBaoClusterOperatorPolicyName = "keepsmith-cluster-operator"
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
	openBaoDNSNamePattern = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(?:\.[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)*\.?$`)

	//go:embed templates/policy-cluster-operator.hcl
	policyClusterOperator []byte

	//go:embed templates/openssl.cnf
	openSSLConfig string

	//go:embed templates/openbao.hcl
	openBaoConfig string
)

// EC2Bootstrapper bootstraps an EC2 instance with a Keepsmith OpenBao installation.
type EC2Bootstrapper struct {
	params               EC2BootstrapperParams
	leaser               types.Leaser
	caStore              *OpenBaoCAStore
	claimer              *StackInitializationClaimer
	ec2Client            EC2Client
	s3Client             cloudprovidersaws.S3Client
	secretsManagerClient SecretsManagerClient
	ssmClient            SSMClient
	buildCmd             types.CommandFunc // commandFunc builds commands to execute in the workDir
	logger               *slog.Logger
}

// EC2BootstrapperParams are the parameters required to bootstrap an EC2 instance.
type EC2BootstrapperParams struct {
	AgentRoleARN                                       string `env:"AGENT_ROLE_ARN"`
	Home                                               string `env:"HOME"`
	KMSSealKeyARN                                      string `env:"KMS_SEAL_KEY_ARN"`
	OpenBaoAuditLogsBucketName                         string `env:"OPENBAO_AUDIT_LOGS_BUCKET_NAME"`
	OpenBaoCACertParameterName                         string `env:"OPENBAO_CA_CERT_PARAMETER_NAME"`
	OpenBaoCASecretName                                string `env:"OPENBAO_CA_SECRET_NAME"`
	OpenBaoDNSName                                     string `env:"OPENBAO_DNS_NAME"`
	OpenBaoLogLevel                                    string `env:"OPENBAO_LOG_LEVEL"`
	OpenBaoRaftAutopilotDeadServerLastContactThreshold string `env:"OPENBAO_RAFT_AUTOPILOT_DEAD_SERVER_LAST_CONTACT_THRESHOLD"`
	OpenBaoRaftAutopilotMinQuorum                      string `env:"OPENBAO_RAFT_AUTOPILOT_MIN_QUORUM"`
	OpenBaoRecoveryShares                              string `env:"OPENBAO_RECOVERY_SHARES"`
	OpenBaoRecoveryThreshold                           string `env:"OPENBAO_RECOVERY_THRESHOLD"`
	OpenBaoRootTokenSecretName                         string `env:"OPENBAO_ROOT_TOKEN_SECRET_NAME"`
	OpenBaoRecoverySharesSecretName                    string `env:"OPENBAO_RECOVERY_SHARES_SECRET_NAME"`
	RuntimeBucketName                                  string `env:"RUNTIME_BUCKET_NAME"`
	StackID                                            string `env:"STACK_ID"`
}

// NewEC2Bootstrapper returns a new EC2Bootstrapper.
func NewEC2Bootstrapper(
	params EC2BootstrapperParams,
	leaser types.Leaser,
	ec2Client EC2Client,
	s3Client cloudprovidersaws.S3Client,
	secretsManagerClient SecretsManagerClient,
	ssmClient SSMClient,
	logger *slog.Logger,
) *EC2Bootstrapper {
	buildCmd := workDirCommandFunc(exec.CommandContext)

	return &EC2Bootstrapper{
		params:               params,
		leaser:               leaser,
		caStore:              NewOpenBaoCAStore(secretsManagerClient, params.OpenBaoCASecretName, buildCmd, workDir, logger),
		claimer:              NewStackInitializationClaimer(s3Client, params.RuntimeBucketName, 10*time.Second, logger),
		ec2Client:            ec2Client,
		s3Client:             s3Client,
		secretsManagerClient: secretsManagerClient,
		ssmClient:            ssmClient,
		buildCmd:             buildCmd,
		logger:               logger,
	}
}

// Bootstrap bootstraps an EC2 instance.
func (b *EC2Bootstrapper) Bootstrap(ctx context.Context) (err error) {
	var done bool
	if done, err = isDone(); err != nil {
		return err
	} else if done {
		return errors.New("bootstrap file exists")
	}

	if err = os.MkdirAll(filepath.Dir(doneFile), 0750); err != nil {
		return fmt.Errorf("make bootstrap state dir: %w", err)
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

	ec2Metadata, err := b.fetchEC2Metadata(ctx)
	if err != nil {
		return fmt.Errorf("fetch EC2 metadata: %w", err)
	}

	caCertPEM, err := b.ensureCA(ctx)
	if err != nil {
		return fmt.Errorf("ensure CA: %w", err)
	}

	if err := b.generateOpenBaoCerts(ctx, ec2Metadata); err != nil {
		return fmt.Errorf("generate certs: %w", err)
	}

	if err := b.startOpenBao(ctx, ec2Metadata); err != nil {
		return fmt.Errorf("start OpenBao: %w", err)
	}

	if err := b.initCluster(ctx, ec2Metadata, caCertPEM); err != nil {
		return fmt.Errorf("init cluster: %w", err)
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
	metadataToken, err := imds.Token(ctx, "600")
	if err != nil {
		return EC2Metadata{}, fmt.Errorf("get token: %w", err)
	}

	fetch := func(ctx context.Context, path string) (string, error) {
		result, err := imds.Get(ctx, path, metadataToken)
		if err != nil {
			return "", fmt.Errorf("get metadata at %q: %w", path, err)
		} else if result == "" {
			return "", fmt.Errorf("empty metadata at %q", path)
		}

		return result, nil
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

func (b *EC2Bootstrapper) ensureCA(ctx context.Context) ([]byte, error) {
	ca, ok, err := b.caStore.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("get CA: %w", err)
	}

	if !ok {
		b.logger.Info("Generating OpenBao CA", "secret_name", b.params.OpenBaoCASecretName)

		caCertPEM, caKeyPEM, err := b.caStore.Generate(ctx)
		if err != nil {
			return nil, fmt.Errorf("generate CA: %w", err)
		}

		// ca may be overwritten if err is nil. If this happens we have to re-write
		// the files, so returning early here is not possible. In some flows the
		// files are written twice, but this is harmless.
		if ca, err = b.caStore.Store(ctx, caCertPEM, caKeyPEM); err != nil {
			return nil, fmt.Errorf("store CA: %w", err)
		}
	}

	if err := b.caStore.WriteFiles(ca.CACertPEM, ca.CAKeyPEM); err != nil {
		return nil, fmt.Errorf("write CA: %w", err)
	}

	_, err = b.ssmClient.PutParameter(ctx, &ssm.PutParameterInput{
		Name:      aws.String(b.params.OpenBaoCACertParameterName),
		Value:     aws.String(ca.CACertPEM),
		Type:      ssmtypes.ParameterTypeString,
		Tier:      ssmtypes.ParameterTierStandard,
		Overwrite: aws.Bool(true),
	})
	if err != nil {
		return nil, fmt.Errorf("publish CA certificate: %w", err)
	}

	return []byte(ca.CACertPEM), nil
}

func (b *EC2Bootstrapper) certAltNames(ec2Metadata EC2Metadata) (string, error) {
	ips := []string{ec2Metadata.privateIPv4, "127.0.0.1"}
	hosts := []string{ec2Metadata.privateDNS, b.params.OpenBaoDNSName}

	var altNamesSection strings.Builder
	for i, ip := range ips {
		fmt.Fprintf(&altNamesSection, "IP.%d = %s\n", i+1, ip)
	}

	for i, host := range hosts {
		if len(host) > 253 || !openBaoDNSNamePattern.MatchString(host) {
			return "", fmt.Errorf("invalid certificate DNS name %q", host)
		}
		fmt.Fprintf(&altNamesSection, "DNS.%d = %s\n", i+1, host)
	}

	return altNamesSection.String(), nil
}

func (b *EC2Bootstrapper) generateOpenBaoCerts(ctx context.Context, ec2Metadata EC2Metadata) error {
	altNamesSection, err := b.certAltNames(ec2Metadata)
	if err != nil {
		return fmt.Errorf("cert alt names: %w", err)
	}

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

	if err := os.WriteFile(
		filepath.Join(workDir, "openssl.cnf"),
		fmt.Appendf(nil, openSSLConfig, altNamesSection),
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
			"-D",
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

const (
	primaryAuditLogsDir   = "/var/log/openbao"           // dedicated volume
	secondaryAuditLogsDir = "/var/log/openbao-secondary" // root volume
	auditLogsDirMode      = 0750                         // allow traversal by group for agent to upload
	pluginsDir            = "/opt/openbao/plugins"
	raftDataDir           = "/opt/openbao/data"
	imagePluginsDir       = "/opt/keepsmith/plugins" // populated at AMI build time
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

	// Copy OpenBao plugins (populated on the AMI with the exact directory
	// structure expected by OpenBao) into position:
	cmd = b.buildCmd(ctx, "cp", "-a", imagePluginsDir+"/.", pluginsDir+"/")
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("copy plugins: %w", err)
	}
	cmd = b.buildCmd(ctx, "chown", "-R", "openbao:openbao", pluginsDir)
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("chown plugins: %w", err)
	}

	if err := os.MkdirAll(raftDataDir, 0700); err != nil {
		return fmt.Errorf("make raft data dir: %w", err)
	}
	cmd = b.buildCmd(ctx, "chown", "openbao:openbao", raftDataDir)
	if err := b.runCmd(cmd); err != nil {
		return fmt.Errorf("chown raft data dir: %w", err)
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

type initOpenBaoResponse struct {
	RootToken    RootToken `json:"root_token"`
	RecoveryKeys []string  `json:"recovery_keys_b64"`
}

func (b *EC2Bootstrapper) initCluster(ctx context.Context, ec2Metadata EC2Metadata, caCertPEM []byte) error {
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

	client, err := httpclient.New(caCertPEM)
	if err != nil {
		return fmt.Errorf("build OpenBao HTTP client: %w", err)
	}
	defer client.CloseIdleConnections()

	for attempt := range discoveryAttempts {
		discovered, err := b.discoverCluster(ctx, ec2Metadata.instanceID, client)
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

	b.logger.Info("Init lock acquired. Claiming stack initialization...")

	claimResult, err := b.claimer.Claim(ctx, ec2Metadata.instanceID)
	if err != nil {
		// Release lease to unblock potential retry.
		// Only needed until we call bao operator init.
		if releaseErr := b.leaser.Release(ctx, lease); releaseErr != nil {
			b.logger.Error("Error releasing init lock", "err", releaseErr)
		}

		return fmt.Errorf("claim stack initialization: %w", err)
	}

	b.logger.Info("Stack initialization claim completed", "result", claimResult.String())

	b.logger.Info("Initializing cluster...")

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

	if claimResult == StackInitializationClaimResultAcquired {
		b.logger.Info("Storing credentials...")
		if err := b.storeCredentials(ctx, resp); err != nil {
			return fmt.Errorf("store credentials: %w", err)
		}
	} else {
		b.logger.Info("Not storing credentials for a stack that was previously initialized")
	}

	// Cluster must be unsealed before recording its identity and configuring authentication.
	if err := waitForCommand(
		ctx,
		func() *exec.Cmd { return b.baoCmd(ctx, "status", "-format", "json") },
		[]int{0},
		5*time.Second,
		b.logger,
	); err != nil {
		return fmt.Errorf("wait for command: %w", err)
	}

	if claimResult == StackInitializationClaimResultAcquired {
		b.logger.Info("Storing cluster ID...")
		if err := b.storeClusterID(ctx); err != nil {
			return fmt.Errorf("store cluster ID: %w", err)
		}
	} else {
		b.logger.Info("Not storing cluster ID for a stack that was previously initialized")
	}

	// The root token is used to configure IAM access for Keepsmith cluster
	// operator role, and then discarded.
	if err := b.configureIAM(ctx, resp.RootToken, ec2Metadata.region); err != nil {
		return fmt.Errorf("configure IAM: %w", err)
	}

	b.logger.Info("Cluster initialization complete")

	return nil
}

func (b *EC2Bootstrapper) storeClusterID(ctx context.Context) error {
	statusJSON, err := b.baoCmd(ctx, "status", "-format=json").Output()
	if err != nil {
		return fmt.Errorf("get local OpenBao status: %w", err)
	}

	var status struct {
		ClusterID string `json:"cluster_id"`
	}
	if err := json.Unmarshal(statusJSON, &status); err != nil {
		return fmt.Errorf("decode local OpenBao status: %w", err)
	}
	if status.ClusterID == "" {
		return errors.New("missing cluster ID")
	}

	_, err = b.s3Client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:      new(b.params.RuntimeBucketName),
		Key:         new("openbao/bootstrap/cluster-id"),
		Body:        strings.NewReader(status.ClusterID),
		ContentType: new("text/plain"),
		IfNoneMatch: new("*"),
	})
	if err != nil {
		return fmt.Errorf("write cluster ID object: %w", err)
	}

	return nil
}

func (b *EC2Bootstrapper) storeCredentials(ctx context.Context, initResp initOpenBaoResponse) error {
	recoveryShares, err := json.Marshal(initResp.RecoveryKeys)
	if err != nil {
		return fmt.Errorf("marshal recovery shares: %w", err)
	}

	// Store recovery shares first:
	if err := b.createCredentialsSecret(ctx, b.params.OpenBaoRecoverySharesSecretName, string(recoveryShares)); err != nil {
		return fmt.Errorf("store recovery shares: %w", err)
	}
	if err := b.createCredentialsSecret(ctx, b.params.OpenBaoRootTokenSecretName, string(initResp.RootToken)); err != nil {
		return fmt.Errorf("store root token: %w", err)
	}

	return nil
}

func (b *EC2Bootstrapper) createCredentialsSecret(ctx context.Context, name, value string) error {
	b.logger.Info("Creating secret for OpenBao credentials", "secret_name", name)

	if _, err := b.secretsManagerClient.CreateSecret(ctx, &secretsmanager.CreateSecretInput{
		Name:         aws.String(name),
		SecretString: aws.String(value),
	}); err != nil {
		return fmt.Errorf("create secret %s: %w", name, err)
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
		"bound_iam_principal_arn="+b.params.AgentRoleARN,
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
func (b *EC2Bootstrapper) discoverCluster(ctx context.Context, selfInstanceID string, client openbaotypes.OpenBaoHTTPClient) (bool, error) {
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
			initialized, err := b.probePeerInitialized(ctx, addr, client)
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
func (b *EC2Bootstrapper) probePeerInitialized(ctx context.Context, addr string, client openbaotypes.OpenBaoHTTPClient) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, discoveryProbeTimeout)
	defer cancel()

	return httpclient.GetHealthInitialized(ctx, addr, client)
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
