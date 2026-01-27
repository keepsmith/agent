package openbao

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"

	"github.com/stackforger/agent/internal/types"
)

// ActionHandler is an OpenBao action handler.
type ActionHandler struct {
	authenticator Authenticator
	httpClient    types.HTTPClient
	logger        *slog.Logger
}

// NewActionHandler returns a new OpenBao action handler.
func NewActionHandler(authenticator Authenticator, httpClient types.HTTPClient, logger *slog.Logger) (*ActionHandler, error) {
	return &ActionHandler{
		authenticator: authenticator,
		httpClient:    httpClient,
		logger:        logger,
	}, nil
}

// Handle handles an incoming action.
func (h *ActionHandler) Handle(ctx context.Context, action types.Action) error {
	h.logger.Info("OpenBao action handler: handle action", "action", action.ID(), "type", action.Type())

	token, err := h.authenticator(ctx, "cluster-operator", "stackforger-internal")
	if err != nil {
		return fmt.Errorf("authenticate: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, "GET", os.Getenv("BAO_ADDR")+"/v1/sys/storage/raft/snapshot", nil)
	if err != nil {
		return fmt.Errorf("new request: %w", err)
	}
	req.Header.Add("X-Vault-Token", token)

	resp, err := h.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("do request: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status code, want %d got %d", http.StatusOK, resp.StatusCode)
	}

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read body: %w", err)
	}

	h.logger.Info("Read snapshot response successfully", "bytes", len(respBytes))

	return nil
}
