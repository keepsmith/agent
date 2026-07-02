package agent

import (
	"time"
)

// Config holds static agent configuration.
type Config struct {
	SendInterval             time.Duration
	UpdateNodeConfigInterval time.Duration
	PollTaskInterval         time.Duration
	CheckStackReadyInterval  time.Duration
	AgentVersion             string
	DryRun                   bool
}

// Exported constants.
const (
	DefaultSendInterval             = 15 * time.Second
	DefaultUpdateNodeConfigInterval = time.Hour
	DefaultPollTaskInterval         = 30 * time.Second
	DefaultCheckStackReadyInterval  = 3 * time.Second
	MinBackoff                      = 500 * time.Millisecond
	MaxBackoff                      = 30 * time.Second
)
