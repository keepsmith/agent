// Package buildinfo provides build metadata stamped via ldflags.
package buildinfo

// Variables stamped at build time via -ldflags -X.
var (
	Version = "0.0.0"
	GitSHA  = "unknown"
	Dirty   = "false"
)

// String returns a human-readable version string, e.g. "0.0.0+abc1234"
// or "0.0.0+abc1234.dirty".
func String() string {
	v := Version + "+" + GitSHA
	if Dirty == "true" {
		v += ".dirty"
	}
	return v
}
