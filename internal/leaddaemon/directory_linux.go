package leaddaemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/clientapi"
	"ataniq/internal/instanceid"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
)

// DirectoryScope is an immutable snapshot of readable project IDs and their
// display names. An empty name uses the project ID. Nil denies the directory.
type DirectoryScope map[string]string

type directoryRegistry interface {
	// Revision is the journal's sequence number. Every change to an entry
	// moves it.
	Revision() (uint64, error)
	List() ([]leadregistry.Entry, error)
}

var _ directoryRegistry = (*leadregistry.Registry)(nil)

// DirectoryLedgerRow is one row of the home's ledger as the home's last
// verified snapshot holds it: the row's head and its holder.
type DirectoryLedgerRow struct {
	Head   assignment.Head
	Holder launchrec.Holder
}

// DirectorySnapshot is the home's last verified snapshot as the directory
// reads it. Present is false when there is none, or none that can be used.
// Stale is true when the snapshot is not fresh or absent, and Reason then
// names why, as the home client's refusal word.
type DirectorySnapshot struct {
	Present bool
	Rows    []DirectoryLedgerRow
	Stale   bool
	Reason  string
}

type directorySnapshots interface {
	DirectorySnapshot() DirectorySnapshot
}

// The stale reasons the handler sets itself.
const (
	// directoryNoSnapshot: no snapshot, and no reason from the port.
	directoryNoSnapshot = "no-snapshot"
	// directoryStaleWord replaces a reason that is not a short word.
	directoryStaleWord = "stale"
	// directorySnapshotMalformed: the snapshot cannot be used.
	directorySnapshotMalformed = "snapshot-malformed"
	// directoryMaxReason is the longest reason word, in bytes.
	directoryMaxReason = 64
)

// DirectoryHandler serves a managed directory from the home's last verified
// snapshot and the local registry. It only reads.
//
// With a snapshot, a lead's row is the ledger row of its define's key, shown
// only while this daemon holds it. With none, as while the home is down, the
// row is the registry's last define, marked stale with the reason, so that a
// target stays visible to the brake. The launch is always the registry's
// current one and is not part of the target.
type DirectoryHandler struct {
	registry  directoryRegistry
	snapshots directorySnapshots
	authority string
	binding   instanceid.Binding
	scope     func(clientapi.Principal) DirectoryScope
	// marked says that root's mark names the project as removed, and closing
	// that a role's launch is still being closed (setRemovedPorts). They are
	// called under the desk's mutex, so neither reads a file nor waits. With a
	// nil marked no row is marked; with a nil closing no role is closing.
	marked  func(project string) bool
	closing func(role leadrole.Role) bool
}

var _ clientapi.ManagedHandler = (*DirectoryHandler)(nil)

// NewDirectoryHandler binds the registry and the home's snapshots to the
// daemon's instance identity and the current principal-to-project policy. A
// nil snapshots shows every row from the registry, stale.
func NewDirectoryHandler(registry directoryRegistry, snapshots directorySnapshots, home instanceid.Identity, scope func(clientapi.Principal) DirectoryScope) *DirectoryHandler {
	return &DirectoryHandler{registry: registry, snapshots: snapshots, authority: home.Authority, binding: home.Binding, scope: scope}
}

func (h *DirectoryHandler) policy(ctx context.Context) DirectoryScope {
	p, ok := clientapi.PrincipalFromContext(ctx)
	if !ok || p.Issuer == "" || p.ClientID == "" || ctx.Err() != nil || h.scope == nil || h.authority == "" {
		return nil
	}
	return h.scope(p)
}

// errDirectoryMoving reports a registry that kept changing while its rows were
// read, so that no consistent read was made.
var errDirectoryMoving = errors.New("the registry changed during every read of the directory")

// directoryReadAttempts bounds the rereads of a registry that changes under a
// read.
const directoryReadAttempts = 3

// rows reads the rows from one snapshot value and one registry state. The
// snapshot is taken once. The journal revision before and after the
// registry's read tells whether the registry moved under it: rows are
// returned only when it did not, and otherwise the read runs again, up to
// directoryReadAttempts times.
func (h *DirectoryHandler) rows(scope DirectoryScope) ([]clientapi.DirectoryRow, error) {
	if len(scope) == 0 {
		return []clientapi.DirectoryRow{}, nil
	}
	snap := h.snapshot()
	for range directoryReadAttempts {
		before, err := h.registry.Revision()
		if err != nil {
			return nil, err
		}
		rows, err := h.readRows(scope, snap)
		if err != nil {
			return nil, err
		}
		after, err := h.registry.Revision()
		if err != nil {
			return nil, err
		}
		if before == after {
			return rows, nil
		}
	}
	return nil, errDirectoryMoving
}

// directoryView is one snapshot value with its rows by key.
type directoryView struct {
	present bool
	rows    map[assignment.Key]DirectoryLedgerRow
	stale   bool
	reason  string
}

// snapshot takes one value from the port. A value that names one key twice
// cannot be used: every row then comes from the registry, stale.
func (h *DirectoryHandler) snapshot() directoryView {
	if h.snapshots == nil {
		return directoryView{stale: true, reason: directoryNoSnapshot}
	}
	s := h.snapshots.DirectorySnapshot()
	v := directoryView{present: s.Present, stale: s.Stale, reason: s.Reason}
	if !v.present {
		v.stale = true
		return v
	}
	v.rows = make(map[assignment.Key]DirectoryLedgerRow, len(s.Rows))
	for _, r := range s.Rows {
		if _, twice := v.rows[r.Head.Key]; twice {
			return directoryView{stale: true, reason: directorySnapshotMalformed}
		}
		v.rows[r.Head.Key] = r
	}
	return v
}

func (h *DirectoryHandler) readRows(scope DirectoryScope, snap directoryView) ([]clientapi.DirectoryRow, error) {
	rows := []clientapi.DirectoryRow{}
	entries, err := h.registry.List()
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		project := e.Role.Project()
		name, visible := scope[project]
		if !visible || e.Role.Kind() != leadrole.KindLead || e.Assignment == nil {
			continue
		}
		define := e.Assignment.Head
		if !h.validHead(define, project) {
			continue
		}
		launch, ok := directoryLaunchOf(e.Intent)
		if !ok {
			continue
		}
		head := define
		if snap.present {
			// The ledger decides: the row of the define's key, held by this
			// daemon. A key the ledger does not hold is not shown.
			r, held := snap.rows[define.Key]
			if !held || !h.holds(r) || !h.validHead(r.Head, project) {
				continue
			}
			head = r.Head
		}
		if name == "" {
			name = project
		}
		id := clientapi.DirectoryTarget{
			Authority: h.authority, ProjectID: project, LeadRole: e.Role.String(),
			Generation: head.Generation, BindingID: head.BindingID,
		}
		rows = append(rows, clientapi.DirectoryRow{
			DirectoryTarget: id, Target: id.ID(), Launch: launch,
			Stale: snap.stale, StaleReason: directoryReason(snap), DisplayName: name,
		})
	}
	h.fillCoordinatorCounts(rows, entries)
	h.fillRemoved(rows, entries)
	slices.SortFunc(rows, func(a, b clientapi.DirectoryRow) int { return strings.Compare(a.ProjectID, b.ProjectID) })
	return rows, nil
}

// validHead is the shape a row's head must have: a generation, a binding ID,
// and the key of this daemon and of the entry's project.
func (h *DirectoryHandler) validHead(head assignment.Head, project string) bool {
	return head.Generation != 0 && head.BindingID != "" && head.Key.Home == h.authority && head.Key.Project == project
}

// holds reports a ledger row whose holder is this daemon, its store
// incarnation and the daemon store, under the row's own binding.
func (h *DirectoryHandler) holds(r DirectoryLedgerRow) bool {
	hl := r.Holder
	return hl.Authority == h.authority && h.binding.Incarnation != "" && hl.Incarnation == h.binding.Incarnation &&
		hl.Store == launchrec.DaemonStore && hl.BindingID == r.Head.BindingID
}

// directoryLaunchOf is the row's launch, from the registry's current launch
// (its last launch-begin, whatever its outcome): nil for none, and false for
// an intent that cannot name a launch.
func directoryLaunchOf(in *leadregistry.Intent) (*clientapi.DirectoryLaunch, bool) {
	if in == nil {
		return nil, true
	}
	l := clientapi.DirectoryLaunch{Epoch: in.Epoch, Intent: in.ID}
	if !l.Valid() || len(in.Binding) == 0 {
		return nil, false
	}
	return &l, true
}

// directoryReason is the reason a row carries: none for a fresh row; for a
// stale one, the port's word, "no-snapshot" for none without a snapshot, and
// "stale" for anything else that is not 1 to 64 bytes of [a-z0-9-].
func directoryReason(snap directoryView) string {
	switch {
	case !snap.stale:
		return ""
	case snap.reason == "" && !snap.present:
		return directoryNoSnapshot
	case !directoryWord(snap.reason):
		return directoryStaleWord
	}
	return snap.reason
}

func directoryWord(s string) bool {
	if s == "" || len(s) > directoryMaxReason {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

// The server rechecks the requested target at delivery. Bind the aggregate
// target to its sorted rows so losing one row invalidates the whole response.
func (h *DirectoryHandler) listing(scope DirectoryScope) ([]clientapi.DirectoryRow, string, error) {
	rows, err := h.rows(scope)
	if err != nil {
		return nil, "", err
	}
	hash := sha256.New()
	if err := json.NewEncoder(hash).Encode(rows); err != nil {
		return nil, "", err
	}
	return rows, "directory/" + h.authority + "/" + hex.EncodeToString(hash.Sum(nil)), nil
}

func (h *DirectoryHandler) Capabilities(ctx context.Context) (clientapi.TargetCapabilities, error) {
	scope := h.policy(ctx)
	caps := clientapi.TargetCapabilities{}
	if scope == nil {
		return caps, nil
	}
	rows, target, err := h.listing(scope)
	if err != nil {
		return nil, err
	}
	caps[target] = []string{clientapi.OpDirectoryList}
	for _, row := range rows {
		caps[row.Target] = []string{}
	}
	return caps, nil
}

func (h *DirectoryHandler) HandleManaged(ctx context.Context, target, op string, _ json.RawMessage) (any, *clientapi.ErrorBody) {
	forbidden := &clientapi.ErrorBody{Code: clientapi.CodeForbidden, Message: "the managed request is not authorized"}
	scope := h.policy(ctx)
	if scope == nil || op != clientapi.OpDirectoryList {
		return nil, forbidden
	}
	rows, currentTarget, err := h.listing(scope)
	if err != nil {
		return nil, &clientapi.ErrorBody{Code: clientapi.CodeInternal, Message: "the directory could not be read"}
	}
	current := h.policy(ctx)
	if current == nil || !maps.Equal(current, scope) || target != currentTarget {
		return nil, forbidden
	}
	return clientapi.DirectoryListResult{Rows: rows}, nil
}
