// SPDX-License-Identifier: MPL-2.0

//go:build openbao

package openbao_test

import (
	"io"
	"log/slog"
	"net/http"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	agentv1 "github.com/keepsmith/agent/internal/generated/grpc/agent/v1"
	openbaov1 "github.com/keepsmith/agent/internal/generated/grpc/openbao/v1"
	"github.com/keepsmith/agent/internal/generated/mocks"
	"github.com/keepsmith/agent/internal/stackproviders/openbao"
	openbaotypes "github.com/keepsmith/agent/internal/stackproviders/openbao/types"
	"github.com/keepsmith/agent/internal/types"
)

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestTaskHandlerSnapshotRestore(t *testing.T) {
	const stackID = "abcdef"

	synctest.Test(t, func(t *testing.T) {
		snapshotClient := mocks.NewSnapshotClient(t)
		httpClient := mocks.NewHTTPClient(t)
		authenticator := mocks.NewAuthenticator(t)

		mock.InOrder(
			snapshotClient.EXPECT().
				GetSnapshot(mock.Anything, "s3://snapshot").
				Return(nil, nil).
				Once(),

			// First response: connection error
			httpClient.EXPECT().
				Do(mock.Anything).
				Run(func(req *http.Request) {
					assert.Equal(t, "http://localhost:8200/v1/sys/health", req.URL.String())
				}).
				Return(nil, syscall.ECONNREFUSED).
				Once(),

			// Second response: 500
			httpClient.EXPECT().
				Do(mock.Anything).
				Return(&http.Response{StatusCode: http.StatusInternalServerError}, nil).
				Once(),

			// Third response: success
			httpClient.EXPECT().
				Do(mock.Anything).
				Return(&http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"initialized": true, "sealed": false}`)),
				}, nil).
				Once(),

			authenticator.EXPECT().
				Authenticate(mock.Anything, mock.Anything, mock.Anything).
				Return("t0k3n", nil).
				Once(),

			// Fourth response: restore snapshot
			httpClient.EXPECT().
				Do(mock.Anything).
				Run(func(req *http.Request) {
					assert.Equal(t, "http://localhost:8200/v1/sys/storage/raft/snapshot", req.URL.String())
				}).
				Return(&http.Response{StatusCode: http.StatusNoContent}, nil).
				Once(),

			authenticator.EXPECT().
				Invalidate(mock.Anything, mock.Anything).
				Once(),
		)

		handler, err := openbao.NewTaskHandler(
			nil,
			nil,
			authenticator,
			snapshotClient,
			nil,
			nil,
			&http.Client{
				Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
					return httpClient.Do(req)
				}),
			},
			nil,
			openbaotypes.Config{StackID: stackID, ClusterURL: "http://localhost:8200"},
			slog.New(slog.NewTextHandler(t.Output(), nil)),
		)
		require.NoError(t, err)

		_, err = handler.Handle(t.Context(), &agentv1.Task{
			Id:        stackID,
			CreatedAt: &timestamppb.Timestamp{},
			Payload: &agentv1.Task_OpenbaoRestoreSnapshot{
				OpenbaoRestoreSnapshot: &openbaov1.RestoreSnapshotTask{
					SnapshotId: "snapshot-1",
					Uri:        "s3://snapshot",
				},
			},
		}, nil)
		require.NoError(t, err)
	})
}

func TestTaskHandlerHandlePrepareForShutdownUsesHTTPS(t *testing.T) {
	const (
		stackID    = "stack-id"
		instanceID = "i-123"
		hostname   = "node.internal"
	)

	cloudProvider := mocks.NewCloudProvider(t)
	cloudProvider.EXPECT().GetNodes(mock.Anything, stackID).Return([]types.Node{{
		CloudInstanceID: instanceID,
		Hostname:        hostname,
	}}, nil)

	nodectlClient := httpClientFunc(func(req *http.Request) (*http.Response, error) {
		require.Equal(t, "https", req.URL.Scheme)
		require.Equal(t, "node.internal:3000", req.URL.Host)
		require.Equal(t, "/shutdown", req.URL.Path)
		deadline, ok := req.Context().Deadline()
		require.True(t, ok)
		require.WithinDuration(t, time.Now().Add(20*time.Minute), deadline, time.Second)

		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"success":true}`)),
		}, nil
	})

	handler, err := openbao.NewTaskHandler(
		cloudProvider,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nodectlClient,
		openbaotypes.Config{StackID: stackID, NodectlPort: 3000},
		slog.New(slog.DiscardHandler),
	)
	require.NoError(t, err)

	_, err = handler.Handle(t.Context(), &agentv1.Task{
		Payload: &agentv1.Task_OpenbaoPrepareForShutdown{
			OpenbaoPrepareForShutdown: &openbaov1.PrepareForShutdownTask{CloudInstanceId: instanceID},
		},
	}, nil)
	require.NoError(t, err)
}

type httpClientFunc func(*http.Request) (*http.Response, error)

func (f httpClientFunc) Do(req *http.Request) (*http.Response, error) {
	return f(req)
}
