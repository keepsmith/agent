// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"time"
)

// Config holds static agent configuration.
type Config struct {
	StackID                   string
	SendInterval              time.Duration
	UpdateStackConfigInterval time.Duration
	PollTaskInterval          time.Duration
	CheckStackReadyInterval   time.Duration
	CollectMetricsTimeout     time.Duration
	AgentVersion              string
	DryRun                    bool
}

// Exported constants.
const (
	DefaultSendInterval              = 15 * time.Second
	DefaultUpdateStackConfigInterval = time.Hour
	DefaultPollTaskInterval          = 10 * time.Second
	DefaultCheckStackReadyInterval   = 3 * time.Second
	DefaultCollectMetricsTimeout     = 10 * time.Second
	MinBackoff                       = 500 * time.Millisecond
	MaxBackoff                       = 30 * time.Second
)
