package agent

import (
	"time"

	"github.com/google/uuid"
)

// Config holds static agent configuration.
type Config struct {
	StackID                    uuid.UUID
	SendInterval               time.Duration
	UpdateNodeConfigInterval   time.Duration
	PollActionTriggersInterval time.Duration
	CheckStackReadyInterval    time.Duration
	AgentVersion               string
	DryRun                     bool
}

// Exported constants.
const (
	DefaultSendInterval               = 15 * time.Second
	DefaultUpdateNodeConfigInterval   = time.Hour
	DefaultPollActionTriggersInterval = 30 * time.Second
	DefaultCheckStackReadyInterval    = 3 * time.Second
	MinBackoff                        = 500 * time.Millisecond
	MaxBackoff                        = 30 * time.Second
)
