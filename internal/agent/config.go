package agent

import "time"

// Config holds agent configuration.
type Config struct {
	ServerURL     string
	StackID       string
	SendInterval  time.Duration
	AgentVersion  string
	CloudProvider string
	CloudRegion   string
	DryRun        bool
}

const (
	DefaultSendInterval = 15 * time.Second
	MinBackoff          = 500 * time.Millisecond
	MaxBackoff          = 30 * time.Second
)
