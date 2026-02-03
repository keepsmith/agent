//go:build openbao

package types

import "github.com/stackforger/agent/internal/types"

// OpenBao action types
const (
	ActionTypeSnapshotsCreatedScheduled types.ActionType = "snapshots-create-scheduled"
	ActionTypeSnapshotsRestore          types.ActionType = "snapshots-restore"
)

// ActionSnapshotRestore is an action that restores an OpenBao snapshot with the
// provided key.
type ActionSnapshotRestore struct {
	URI string `json:"uri"`
}
