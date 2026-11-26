// SPDX-License-Identifier: MPL-2.0

// Package buildinfo provides build metadata stamped via ldflags.
package buildinfo

import "strings"

// Variables stamped at build time via -ldflags -X.
var (
	Version = "0.0.0-dev"
	GitSHA  = "unknown"
	Dirty   = "false"
)

// String returns a human-readable version string.
// Production builds (no pre-release identifier): "1.2.3"
// Pre-release builds: "0.0.0-development+df9f7b01" or "0.0.0-development+df9f7b01.dirty"
func String() string {
	if !strings.Contains(Version, "-") {
		return Version
	}
	v := Version + "+" + GitSHA
	if Dirty == "true" {
		v += ".dirty"
	}
	return v
}
