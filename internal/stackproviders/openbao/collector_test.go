// SPDX-License-Identifier: MPL-2.0

package openbao_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/keepsmith/agent/internal/generated/mocks"
	"github.com/keepsmith/agent/internal/stackproviders/openbao"
	"github.com/keepsmith/agent/internal/stackproviders/openbao/httpclient"
	openbaotypes "github.com/keepsmith/agent/internal/stackproviders/openbao/types"
	"github.com/keepsmith/agent/internal/types"
)

func TestCollector(t *testing.T) {
	const stackID = "abcdef"

	healthResponses := map[string]httpclient.HealthResponse{
		"ip-10-0-0-1.eu-central-1.compute.internal": buildHealth(true, false, false),
		"ip-10-0-0-2.eu-central-1.compute.internal": buildHealth(true, false, true),
		"ip-10-0-0-3.eu-central-1.compute.internal": buildHealth(true, true, false),
	}

	raftStateResponse := httpclient.RaftStateResponse{
		Data: httpclient.RaftStateResponseData{
			Healthy:          true,
			FailureTolerance: 1,
			Leader:           "i-000001",
			Servers: map[string]httpclient.RaftStateServer{
				"i-000001": {
					Healthy:    true,
					NodeStatus: "alive",
				},
			},
			Voters: []string{"i-000000", "i-000001"},
		},
	}

	cloudProvider := mocks.NewCloudProvider(t)
	cloudProvider.EXPECT().GetNodes(mock.Anything, stackID).Return([]types.Node{
		buildNode(0, types.NodeRoleStack),
		buildNode(1, types.NodeRoleStack),
		buildNode(2, types.NodeRoleStack),
		buildNode(3, types.NodeRoleAgent),
	}, nil)

	httpClient := mocks.NewHTTPClient(t)
	httpClient.EXPECT().Do(mock.Anything).RunAndReturn(func(req *http.Request) (*http.Response, error) {
		var response any
		var ok bool

		response, ok = healthResponses[req.URL.Hostname()]
		if !ok {
			response = raftStateResponse
		}

		respBody, _ := json.Marshal(response)

		return &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": {"application/json"},
			},
			Body: io.NopCloser(bytes.NewReader(respBody)),
		}, nil
	})

	authenticator := mocks.NewAuthenticator(t)
	authenticator.EXPECT().
		Authenticate(mock.Anything, openbaotypes.AuthenticatorRoleClusterOperator, openbaotypes.AuthenticatorMountClusterOperator).
		Return("t0k3n", nil)

	cfg := openbaotypes.Config{
		StackID:    stackID,
		ClusterURL: "https://cluster.internal",
	}
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))

	collector := openbao.NewCollector(cloudProvider, httpClient, authenticator, cfg, logger)

	metrics, err := collector.CollectMetrics(t.Context())
	require.NoError(t, err)

	require.False(t, metrics.RaftState.IsErr())
	require.Equal(t, raftStateResponse, metrics.RaftState.V)

	require.Len(t, metrics.HealthResponses, 3)

	require.False(t, metrics.HealthResponses["i-000000"].IsErr())
	resp1 := metrics.HealthResponses["i-000000"].V
	require.Equal(t, "2.5.5", resp1.Version)
	require.True(t, resp1.Initialized)
	require.False(t, resp1.Sealed)
	require.True(t, resp1.Standby)
	require.Equal(t, "cluster1", resp1.ClusterID)

	require.False(t, metrics.HealthResponses["i-000001"].IsErr())
	resp2 := metrics.HealthResponses["i-000001"].V
	require.Equal(t, "2.5.5", resp2.Version)
	require.True(t, resp2.Initialized)
	require.False(t, resp2.Sealed)
	require.False(t, resp2.Standby)
	require.Equal(t, "cluster1", resp2.ClusterID)

	require.False(t, metrics.HealthResponses["i-000002"].IsErr())
	resp3 := metrics.HealthResponses["i-000002"].V
	require.Equal(t, "2.5.5", resp3.Version)
	require.True(t, resp3.Initialized)
	require.True(t, resp3.Sealed)
	require.True(t, resp3.Standby)
	require.Equal(t, "cluster1", resp3.ClusterID)
}

func TestCollectorErrorHandlingHTTP(t *testing.T) {
	const stackID = "abcdef"

	cloudProvider := mocks.NewCloudProvider(t)
	cloudProvider.EXPECT().GetNodes(mock.Anything, stackID).Return([]types.Node{
		buildNode(0, types.NodeRoleStack),
	}, nil)

	httpClient := mocks.NewHTTPClient(t)
	httpClient.EXPECT().Do(mock.Anything).RunAndReturn(func(_ *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusInternalServerError,
			Header: http.Header{
				"Content-Type": {"application/json"},
			},
			Body: io.NopCloser(bytes.NewReader([]byte(`{"errors": ["an error"]}`))),
		}, nil
	})

	authenticator := mocks.NewAuthenticator(t)
	authenticator.EXPECT().
		Authenticate(mock.Anything, openbaotypes.AuthenticatorRoleClusterOperator, openbaotypes.AuthenticatorMountClusterOperator).
		Return("t0k3n", nil)

	cfg := openbaotypes.Config{
		StackID:    stackID,
		ClusterURL: "https://cluster.internal",
	}
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))

	collector := openbao.NewCollector(cloudProvider, httpClient, authenticator, cfg, logger)

	metrics, err := collector.CollectMetrics(t.Context())
	require.NoError(t, err)

	require.True(t, metrics.RaftState.IsErr())
	require.EqualError(t, metrics.RaftState.Err, "get raft state: unexpected status code: 500")

	require.Len(t, metrics.HealthResponses, 1)

	require.True(t, metrics.HealthResponses["i-000000"].IsErr())
	require.EqualError(t, metrics.HealthResponses["i-000000"].Err, "get health bytes: unexpected status code: 500")
}

func TestCollectorErrorHandlingAuth(t *testing.T) {
	const stackID = "abcdef"

	cloudProvider := mocks.NewCloudProvider(t)
	cloudProvider.EXPECT().GetNodes(mock.Anything, stackID).Return([]types.Node{
		buildNode(0, types.NodeRoleStack),
	}, nil)

	httpClient := mocks.NewHTTPClient(t)
	httpClient.EXPECT().Do(mock.Anything).RunAndReturn(func(_ *http.Request) (*http.Response, error) {
		respBody, _ := json.Marshal(buildHealth(true, false, true))

		return &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": {"application/json"},
			},
			Body: io.NopCloser(bytes.NewReader(respBody)),
		}, nil
	})

	authenticator := mocks.NewAuthenticator(t)
	authenticator.EXPECT().
		Authenticate(mock.Anything, openbaotypes.AuthenticatorRoleClusterOperator, openbaotypes.AuthenticatorMountClusterOperator).
		Return("", errors.New("authentication failure"))

	cfg := openbaotypes.Config{
		StackID:    stackID,
		ClusterURL: "https://cluster.internal",
	}
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))

	collector := openbao.NewCollector(cloudProvider, httpClient, authenticator, cfg, logger)

	metrics, err := collector.CollectMetrics(t.Context())
	require.NoError(t, err)

	require.True(t, metrics.RaftState.IsErr())
	require.EqualError(t, metrics.RaftState.Err, "authentication failure")

	require.Len(t, metrics.HealthResponses, 1)
	require.False(t, metrics.HealthResponses["i-000000"].IsErr())

	resp1 := metrics.HealthResponses["i-000000"].V
	require.Equal(t, "2.5.5", resp1.Version)
	require.True(t, resp1.Initialized)
	require.False(t, resp1.Sealed)
	require.False(t, resp1.Standby)
	require.Equal(t, "cluster1", resp1.ClusterID)
}

func buildNode(index int, role types.NodeRole) types.Node {
	return types.Node{
		CloudInstanceID: fmt.Sprintf("i-%06d", index),
		CloudProvider:   "aws",
		CloudRegion:     "eu-central-1",
		Hostname:        fmt.Sprintf("ip-10-0-0-%d.eu-central-1.compute.internal", index+1),
		InstanceType:    "t3.small",
		PrivateIPV4:     fmt.Sprintf("10.0.0.%d", index+1),
		Role:            role,
	}
}

func buildHealth(initialized bool, sealed bool, isLeader bool) httpclient.HealthResponse {
	return httpclient.HealthResponse{
		Version:     "2.5.5",
		Initialized: initialized,
		Sealed:      sealed,
		Standby:     !isLeader,
		ClusterID:   "cluster1",
	}
}
