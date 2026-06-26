//go:build aws && openbao

package aws

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/stackforger/agent/internal/generated/mocks"
)

func TestClusterDiscovery(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelWarn}))

	healthResponse := func(initialized bool) *http.Response {
		body := `{"initialized": false, "sealed": true}`
		if initialized {
			body = `{"initialized": true, "sealed": false}`
		}

		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(bytes.NewReader([]byte(body))),
		}
	}

	describeInstancesOutput := func(instances ...ec2types.Instance) *ec2.DescribeInstancesOutput {
		return &ec2.DescribeInstancesOutput{
			Reservations: []ec2types.Reservation{{Instances: instances}},
		}
	}

	instance := func(id, privateIP string) ec2types.Instance {
		return ec2types.Instance{
			InstanceId:       aws.String(id),
			PrivateIpAddress: aws.String(privateIP),
		}
	}

	newBootstrapper := func(ec2Client EC2Client, httpClient *mocks.HTTPClient) *EC2Bootstrapper {
		return &EC2Bootstrapper{
			params:     EC2BootstrapperParams{StackIDShort: "abc123"},
			ec2Client:  ec2Client,
			httpClient: httpClient,
			logger:     logger,
		}
	}

	t.Run("a peer reports initialized", func(t *testing.T) {
		ec2Client := mocks.NewEC2Client(t)
		ec2Client.EXPECT().
			DescribeInstances(mock.Anything, mock.Anything).
			Return(describeInstancesOutput(instance("i-self", "10.0.0.1"), instance("i-peer", "10.0.0.2")), nil)

		httpClient := mocks.NewHTTPClient(t)
		httpClient.EXPECT().
			Do(mock.Anything).
			RunAndReturn(func(req *http.Request) (*http.Response, error) {
				assert.Equal(t, "10.0.0.2:8200", req.URL.Host)
				return healthResponse(true), nil
			})

		discovered, err := newBootstrapper(ec2Client, httpClient).discoverCluster(t.Context(), "i-self")
		require.NoError(t, err)
		assert.True(t, discovered)
	})

	t.Run("all peers uninitialized", func(t *testing.T) {
		ec2Client := mocks.NewEC2Client(t)
		ec2Client.EXPECT().
			DescribeInstances(mock.Anything, mock.Anything).
			Return(describeInstancesOutput(instance("i-self", "10.0.0.1"), instance("i-peer", "10.0.0.2")), nil)

		httpClient := mocks.NewHTTPClient(t)
		httpClient.EXPECT().
			Do(mock.Anything).
			RunAndReturn(func(*http.Request) (*http.Response, error) {
				return healthResponse(false), nil
			})

		discovered, err := newBootstrapper(ec2Client, httpClient).discoverCluster(t.Context(), "i-self")
		require.NoError(t, err)
		assert.False(t, discovered)
	})

	t.Run("no peers other than self", func(t *testing.T) {
		ec2Client := mocks.NewEC2Client(t)
		ec2Client.EXPECT().
			DescribeInstances(mock.Anything, mock.Anything).
			Return(describeInstancesOutput(instance("i-self", "10.0.0.1")), nil)

		httpClient := mocks.NewHTTPClient(t)

		discovered, err := newBootstrapper(ec2Client, httpClient).discoverCluster(t.Context(), "i-self")
		require.NoError(t, err)
		assert.False(t, discovered)
	})

	t.Run("discovery error", func(t *testing.T) {
		ec2Client := mocks.NewEC2Client(t)
		ec2Client.EXPECT().
			DescribeInstances(mock.Anything, mock.Anything).
			Return(nil, errors.New("boom"))

		httpClient := mocks.NewHTTPClient(t)

		_, err := newBootstrapper(ec2Client, httpClient).discoverCluster(t.Context(), "i-self")
		require.EqualError(t, err, "describe instances: boom")
	})
}
