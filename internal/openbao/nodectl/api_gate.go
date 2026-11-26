// SPDX-License-Identifier: MPL-2.0

package nodectl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os/exec"
	"strconv"
	"strings"

	"github.com/keepsmith/agent/internal/types"
)

const sysInitPath = "/v1/sys/init"

// CommandRunner runs a command.
type CommandRunner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

type commandRunnerFunc func(context.Context, string, ...string) *exec.Cmd

func (f commandRunnerFunc) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	return f(ctx, name, args...).CombinedOutput()
}

// APIGate opens the host's API firewall after the local OpenBao is initialized.
// OpenBao's systemd pre-start hook is responsible for closing it first.
type APIGate struct {
	command          CommandRunner
	httpClient       *http.Client
	url              string
	lastInvocationID string
	logger           *slog.Logger
}

// NewAPIGate builds a new APIGate.
func NewAPIGate(command types.CommandFunc, httpClient *http.Client, apiBaseURL string, logger *slog.Logger) *APIGate {
	return NewAPIGateWithRunner(commandRunnerFunc(command), httpClient, apiBaseURL, logger)
}

// NewAPIGateWithRunner builds a new APIGate with the provided command runner.
func NewAPIGateWithRunner(command CommandRunner, httpClient *http.Client, apiBaseURL string, logger *slog.Logger) *APIGate {
	return &APIGate{
		command:    command,
		httpClient: httpClient,
		url:        apiBaseURL + sysInitPath,
		logger:     logger,
	}
}

// Check runs on the nodectl service loop. Failed/inconclusive checks leave the
// gate closed and are retried; a successful check runs once per invocation.
func (g *APIGate) Check(ctx context.Context) error {
	invocationID, err := g.currentInvocationID(ctx)
	if err != nil {
		return err
	} else if invocationID == "" {
		return nil
	}

	if g.lastInvocationID == invocationID {
		return nil
	}

	initialized, err := g.isInitialized(ctx)
	if err != nil || !initialized {
		return err
	}

	output, err := g.command.Run(ctx, "sudo", "-n", "/usr/sbin/nft", "destroy", "table", "inet", "keepsmith_openbao_api_gate")
	if err != nil {
		return fmt.Errorf("open API gate: %w: %s", err, output)
	}

	g.logger.Info("OpenBao reporting initialized. Opened API gate", "invocation_id", invocationID)

	g.lastInvocationID = invocationID

	return nil
}

func (g *APIGate) currentInvocationID(ctx context.Context) (string, error) {
	output, err := g.command.Run(ctx, "systemctl", "show", "openbao.service", "--property=ActiveState", "--property=MainPID", "--property=InvocationID")
	if err != nil {
		return "", fmt.Errorf("inspect OpenBao service: %w", err)
	}

	properties := make(map[string]string)
	for line := range strings.SplitSeq(string(output), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if ok {
			properties[key] = value
		}
	}

	if properties["ActiveState"] != "active" {
		return "", nil
	}

	pid, err := strconv.Atoi(properties["MainPID"])
	if err != nil || pid <= 0 || properties["InvocationID"] == "" {
		return "", errors.New("active OpenBao service has no process identity")
	}

	return properties["InvocationID"] + ":" + strconv.Itoa(pid), nil
}

func (g *APIGate) isInitialized(ctx context.Context) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.url, nil)
	if err != nil {
		return false, err
	}
	resp, err := g.httpClient.Do(req)
	if err != nil {
		return false, fmt.Errorf("do request: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck

	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	if err != nil {
		return false, fmt.Errorf("read body: %w", err)
	}
	if len(body) > 4096 {
		return false, errors.New("initialization response too large")
	}
	var result struct {
		Initialized bool `json:"initialized"`
	}

	if err := json.Unmarshal(body, &result); err != nil {
		return false, fmt.Errorf("unmarshal JSON: %w", err)
	}

	return result.Initialized, nil
}
