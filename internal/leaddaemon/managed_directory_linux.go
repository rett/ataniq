package leaddaemon

import (
	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/homeclient"
	"ataniq/internal/homegate/frame"
)

// homeDirectoryMaxField bounds one encoded head or holder of a snapshot row.
const homeDirectoryMaxField = 4 << 10

// HomeDirectorySnapshots is the directory's snapshot port over the home
// client's view: the composition passes the client's View. It reads the
// view's last verified snapshot and its staleness, and nothing else: it
// never dials and never writes, and the launch of a row comes from the
// registry, not from the view's launches.
type HomeDirectorySnapshots struct {
	View func() homeclient.View
}

var _ directorySnapshots = HomeDirectorySnapshots{}

// DirectorySnapshot decodes the rows of the view's snapshot. A view with no
// snapshot gives none. A row whose head or holder is not the canonical
// encoding of its type, and two rows with one key, make the snapshot
// unusable: the directory then shows the registry's rows, stale with the
// reason "snapshot-malformed", so that a target stays visible to the brake.
// Stale and Reason are otherwise the view's.
func (s HomeDirectorySnapshots) DirectorySnapshot() DirectorySnapshot {
	if s.View == nil {
		return DirectorySnapshot{Stale: true, Reason: directoryNoSnapshot}
	}
	v := s.View()
	if v.Snapshot == nil {
		return DirectorySnapshot{Stale: v.Stale, Reason: v.Reason}
	}
	rows, ok := homeDirectoryRows(v)
	if !ok {
		return DirectorySnapshot{Stale: true, Reason: directorySnapshotMalformed}
	}
	return DirectorySnapshot{Present: true, Rows: rows, Stale: v.Stale, Reason: v.Reason}
}

// homeDirectoryRows decodes every row of the view's snapshot, or reports
// false. The holder is the ledger row's holder binding, as the home encodes
// it (assignment.Binding); the directory reads its authority, store,
// incarnation and binding ID.
func homeDirectoryRows(v homeclient.View) ([]DirectoryLedgerRow, bool) {
	rows := make([]DirectoryLedgerRow, 0, len(v.Snapshot.Rows))
	seen := make(map[assignment.Key]bool, len(v.Snapshot.Rows))
	for _, r := range v.Snapshot.Rows {
		var head assignment.Head
		var holder assignment.Binding
		if frame.Unmarshal(r.Head, &head, homeDirectoryMaxField) != nil ||
			frame.Unmarshal(r.Holder, &holder, homeDirectoryMaxField) != nil || seen[head.Key] {
			return nil, false
		}
		seen[head.Key] = true
		rows = append(rows, DirectoryLedgerRow{Head: head, Holder: launchrec.Holder{
			Authority: holder.Authority, BindingID: holder.ID, Incarnation: holder.Incarnation, Store: holder.Store,
		}})
	}
	return rows, true
}
