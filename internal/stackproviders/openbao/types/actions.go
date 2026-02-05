//go:build openbao

package types

import "github.com/stackforger/agent/internal/types"

// OpenBao action types
const (
	ActionTypeSnapshotsCreate  types.ActionType = "snapshots-create"
	ActionTypeSnapshotsRestore types.ActionType = "snapshots-restore"
)

// ActionSnapshotCreate is an action that creates an OpenBao snapshot.
type ActionSnapshotCreate struct {
	Scheduled bool `json:"scheduled"`
}

// ActionSnapshotRestore is an action that restores an OpenBao snapshot with the
// provided key.
type ActionSnapshotRestore struct {
	SnapshotID string `json:"snapshot_id"`
	RestoreID  string `json:"snapshot_restore_id"`
	URI        string `json:"uri"`
}
