// SPDX-License-Identifier: MPL-2.0

//go:build openbao

package openbao_test

import (
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	agentv1 "github.com/keepsmith/agent/internal/generated/grpc/agent/v1"
	openbaov1 "github.com/keepsmith/agent/internal/generated/grpc/openbao/v1"
	"github.com/keepsmith/agent/internal/generated/mocks"
	"github.com/keepsmith/agent/internal/stackproviders/openbao"
	openbaotypes "github.com/keepsmith/agent/internal/stackproviders/openbao/types"
	"github.com/keepsmith/agent/internal/types"
)

func TestHandlePrepareForShutdownUsesHTTPS(t *testing.T) {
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
