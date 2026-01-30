//go:build openbao

package openbao

// Config holds OpenBao-specific configuration.
type Config struct {
	SnapshotConfig SnapshotConfig
}

// SnapshotConfig holds configuration about Openbao snapshot behaviour.
type SnapshotConfig struct {
	// PeriodicIntervalSeconds is the configured periodic snapshot interval, or
	// zero if disabled. This does not necessarily set the interval (this may
	// happen via a cloud scheduler, for example) but is used to help verify and
	// deduplicate snapshot actions.
	PeriodicIntervalSeconds int
}
