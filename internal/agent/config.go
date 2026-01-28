package agent

import "time"

// Config holds agent configuration.
type Config struct {
	StackID         string
	SendInterval    time.Duration
	AgentVersion    string
	CloudProvider   string
	CloudRegion     string
	CloudInstanceID string
	DryRun          bool
}

// AWSConfig holds configuration required for AWS agents.
type AWSConfig struct {
	ActionsQueueURL string
}

// Exported constants.
const (
	DefaultSendInterval = 15 * time.Second
	MinBackoff          = 500 * time.Millisecond
	MaxBackoff          = 30 * time.Second
)
