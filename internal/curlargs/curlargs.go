// SPDX-License-Identifier: MPL-2.0

// Package curlargs builds arguments to pass to a curl command.
package curlargs

import "strconv"

type config struct {
	retryCount     int
	retryDelay     int
	retryAllErrors bool
	fail           bool
	silent         bool
	showError      bool
	location       bool
	output         string
}

// Option is a functional option.
type Option func(*config)

// WithRetryCount sets --retry.
func WithRetryCount(count int) Option {
	return func(cfg *config) {
		cfg.retryCount = count
	}
}

// WithRetryDelay sets --retry-delay.
func WithRetryDelay(delay int) Option {
	return func(cfg *config) {
		cfg.retryDelay = delay
	}
}

// WithRetryAllErrors sets --retry-all-errors.
func WithRetryAllErrors(enabled bool) Option {
	return func(cfg *config) {
		cfg.retryAllErrors = enabled
	}
}

// WithFail sets --fail (-f).
func WithFail(enabled bool) Option {
	return func(cfg *config) {
		cfg.fail = enabled
	}
}

// WithSilent sets --silent (-s).
func WithSilent(enabled bool) Option {
	return func(cfg *config) {
		cfg.silent = enabled
	}
}

// WithShowError sets --show-error (-S).
func WithShowError(enabled bool) Option {
	return func(cfg *config) {
		cfg.showError = enabled
	}
}

// WithLocation sets --location (-L).
func WithLocation(enabled bool) Option {
	return func(cfg *config) {
		cfg.location = enabled
	}
}

// WithOutput sets --output (-O).
func WithOutput(output string) Option {
	return func(cfg *config) {
		cfg.output = output
	}
}

// New returns a set of arguments that will execute curl with arguments
// matching:
//
//	curl -fsSL --retry 5 --retry-delay 5 --retry-all-errors [url]
func New(url string, opts ...Option) []string {
	cfg := config{
		retryCount:     5,
		retryDelay:     5,
		retryAllErrors: true,
		fail:           true,
		silent:         true,
		showError:      true,
		location:       true,
	}

	for _, opt := range opts {
		opt(&cfg)
	}

	var args []string

	if cfg.retryCount > 0 {
		args = append(args, "--retry", strconv.Itoa(cfg.retryCount))

		if cfg.retryDelay > 0 {
			args = append(args, "--retry-delay", strconv.Itoa(cfg.retryDelay))
		}

		if cfg.retryAllErrors {
			args = append(args, "--retry-all-errors")
		}
	}

	if cfg.fail {
		args = append(args, "--fail")
	}

	if cfg.silent {
		args = append(args, "--silent")
	}

	if cfg.showError {
		args = append(args, "--show-error")
	}

	if cfg.location {
		args = append(args, "--location")
	}

	if cfg.output != "" {
		args = append(args, "--output", cfg.output)
	}

	return append(args, url)
}
