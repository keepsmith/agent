// SPDX-License-Identifier: MPL-2.0

package nodectl_test

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"

	"github.com/keepsmith/agent/internal/generated/mocks"
	"github.com/keepsmith/agent/internal/openbao/nodectl"
)

// TestServiceHandler verifies that the service periodically uploads audit logs.
// It also verifies that upon receiving a /shutdown request, the service waits
// for any ongoing upload to complete before stopping the OpenBao service,
// force-rotating and then re-uploading the logs.
func TestServiceHandler(t *testing.T) {
	bucketName := "audit-logs-bucket"
	instanceID := "i-000001"
	auditLogsUploadInterval := 250 * time.Millisecond
	logger := slog.New(slog.NewTextHandler(t.Output(), nil))

	s3Client := mocks.NewNodectlS3Client(t)

	s3Client.EXPECT().ListObjectsV2(mock.Anything, mock.MatchedBy(func(p *s3.ListObjectsV2Input) bool {
		return *p.Bucket == bucketName && *p.Prefix != ""
	})).Return(&s3.ListObjectsV2Output{}, nil)

	// Allow the first PutObject (primary device) to succeed.
	s3Client.EXPECT().PutObject(mock.Anything, mock.Anything).
		RunAndReturn(func(_ context.Context, p *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
			assert.True(t, strings.HasSuffix(*p.Key, "primary/primary.log.1.gz"))
			assert.Equal(t, bucketName, *p.Bucket)
			assert.Equal(t, "*", *p.IfNoneMatch)

			return &s3.PutObjectOutput{}, nil
		}).Once()

	// Allow the second PutObject (secondary device) to succeed.
	s3Client.EXPECT().PutObject(mock.Anything, mock.Anything).
		RunAndReturn(func(_ context.Context, p *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
			assert.True(t, strings.HasSuffix(*p.Key, "secondary/secondary.log.1.gz"))
			assert.Equal(t, bucketName, *p.Bucket)
			assert.Equal(t, "*", *p.IfNoneMatch)

			return &s3.PutObjectOutput{}, nil
		}).Once()

	// The third PutObject blocks for a few moments, while the shutdown request is
	// received, similar to a slow upload.
	s3Client.EXPECT().PutObject(mock.Anything, mock.Anything).
		RunAndReturn(func(_ context.Context, p *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
			assert.True(t, strings.HasSuffix(*p.Key, "primary/primary.log.1.gz"))

			time.Sleep(300 * time.Millisecond)

			return &s3.PutObjectOutput{}, nil
		}).Once()

	// The fourth request completes the second periodic iteration.
	s3Client.EXPECT().PutObject(mock.Anything, mock.Anything).
		RunAndReturn(func(_ context.Context, p *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
			assert.True(t, strings.HasSuffix(*p.Key, "secondary/secondary.log.1.gz"))

			return &s3.PutObjectOutput{}, nil
		}).Once()

	// The fifth upload is the post-rotation shutdown upload.
	s3Client.EXPECT().PutObject(mock.Anything, mock.Anything).
		RunAndReturn(func(_ context.Context, p *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
			assert.True(t, strings.HasSuffix(*p.Key, "primary/primary.log.1.gz"))

			return &s3.PutObjectOutput{}, nil
		}).Once()

	// The sixth upload is the post-rotation shutdown upload.
	s3Client.EXPECT().PutObject(mock.Anything, mock.Anything).
		RunAndReturn(func(_ context.Context, p *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
			assert.True(t, strings.HasSuffix(*p.Key, "secondary/secondary.log.1.gz"))

			return &s3.PutObjectOutput{}, nil
		}).Once()

	tempDir := t.TempDir()
	deviceNamesToDirs := map[string]string{
		"primary":   filepath.Join(tempDir, "primary"),
		"secondary": filepath.Join(tempDir, "secondary"),
	}
	for _, v := range deviceNamesToDirs {
		require.NoError(t, os.Mkdir(v, 0750))
	}
	require.NoError(t, os.WriteFile(filepath.Join(deviceNamesToDirs["primary"], "primary.log"), []byte("logs"), 0600)) // ignored
	require.NoError(t, os.WriteFile(filepath.Join(deviceNamesToDirs["primary"], "primary.log.1.gz"), []byte("logs"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(deviceNamesToDirs["secondary"], "secondary.log"), []byte("logs"), 0600)) // ignored
	require.NoError(t, os.WriteFile(filepath.Join(deviceNamesToDirs["secondary"], "secondary.log.1.gz"), []byte("logs"), 0600))

	commandRunner := mocks.NewCommandRunner(t)
	commandRunner.EXPECT().Run(mock.Anything, "systemctl", []string{
		"show", "openbao.service", "--property=ActiveState", "--property=MainPID", "--property=InvocationID",
	}).Return([]byte("ActiveState=inactive\n"), nil).Maybe()
	apiGate := nodectl.NewAPIGateWithRunner(commandRunner, http.DefaultClient, "http://127.0.0.1:8200", logger)

	svc := nodectl.NewService(
		s3Client,
		instanceID,
		fakeCommand(t),
		deviceNamesToDirs,
		bucketName,
		auditLogsUploadInterval,
		apiGate,
		logger,
	)
	srv := httptest.NewServer(svc.Handler())
	defer srv.Close()

	g, ctx := errgroup.WithContext(t.Context())

	g.Go(func() error {
		return svc.Run(ctx)
	})

	g.Go(func() error {
		<-time.After(600 * time.Millisecond)

		req, err := http.NewRequest(http.MethodPost, srv.URL+"/shutdown", nil)
		assert.NoError(t, err) //nolint:testifylint // should not use require in goroutine
		client := &http.Client{Timeout: 10 * time.Second}
		resp, err := client.Do(req)
		assert.NoError(t, err)  //nolint:testifylint // should not use require in goroutine
		defer resp.Body.Close() //nolint:errcheck
		assert.Equal(t, http.StatusOK, resp.StatusCode)

		return nil
	})

	require.NoError(t, g.Wait())
}

func TestHelperProcess(*testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}

	os.Exit(0)
}

func fakeCommand(t *testing.T) func(context.Context, string, ...string) *exec.Cmd {
	return func(ctx context.Context, command string, args ...string) *exec.Cmd {
		t.Logf("Received command cmd=%s args=%v", command, args)
		cargs := []string{"-test.run=TestHelperProcess", "--", command}
		cargs = append(cargs, args...)
		cmd := exec.CommandContext(ctx, os.Args[0], cargs...) //nolint:gosec
		cmd.Env = []string{"GO_WANT_HELPER_PROCESS=1"}
		return cmd
	}
}
