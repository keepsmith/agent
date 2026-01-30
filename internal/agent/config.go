package agent

import (
	"time"
)

// Config holds static agent configuration.
type Config struct {
	StackID                  string
	SendInterval             time.Duration
	UpdateNodeConfigInterval time.Duration
	AgentVersion             string
	DryRun                   bool
}

// Exported constants.
const (
	DefaultSendInterval             = 15 * time.Second
	DefaultUpdateNodeConfigInterval = time.Hour
	MinBackoff                      = 500 * time.Millisecond
	MaxBackoff                      = 30 * time.Second
)
