package leadregistry

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/leadrole"
)

// DefineBound is Define for a managed registry: it adds a role, or updates the
// manager and requested profile of an existing one, and records with it the
// assignment the daemon read: the head of the home's ledger row, its public
// digest and the ledger checkpoint they were read at. Every rule of Define
// holds (a new role starts with epoch 0, desired stopped and shown stopped; a
// coordinator's profile gets its defaults; a profile that sets Pack is
// refused) and these are added, the same when a journal is replayed:
//
//   - head.key.home is the registry's authority and head.key.project the
//     role's project (a coordinator's define carries its lead's row);
//   - head.generation and head.revision are at least 1;
//   - ledger.ledger_id is the registry's ledger, and ledger.sequence is at
//     least 1;
//   - the assignment moves only forward: neither ledger.sequence nor
//     head.revision is below the role's previous define's (equal is allowed,
//     so a change of profile alone is a define).
//
// For a full snapshot from SnapshotCheckpoint, the ledger sequence must
// also be at least the registry-wide checkpoint. Equal sequences must agree
// on their digest and rows. A changed row needs a higher revision.
//
// A registry of version 1 or 2 refuses it with ErrCrossMode.
func (r *Registry) DefineBound(role leadrole.Role, manager Manager, requested Requested, a Assignment) (Entry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.usable(); err != nil {
		return Entry{}, err
	}
	if !r.v3() {
		return Entry{}, fmt.Errorf("%w: a define with an assignment is the managed registry's", ErrCrossMode)
	}
	if !requested.Pack.IsZero() {
		return Entry{}, invalid("a pack reference in the requested profile: provider packs are not wired in this build")
	}
	if role.Kind() == leadrole.KindCoordinator {
		requested = requested.withCoordinatorDefaults()
	}
	return r.mutate(kindDefine, role, &defineBoundPayload{Assignment: a, Manager: manager, Requested: requested})
}

// BeginLaunchBound records a launch of a managed registry from the home's
// signed launch record: binding is the line of the home's launch log as
// launchrec encodes it, with its final LF. It journals a launch-begin that
// embeds the binding and takes every member of the launch from it (the
// intent, the role epoch, the unit name, the profile digest, the boot, a
// coordinator's parent): nothing is drawn at random and no epoch is added to,
// since the home allocated them. The shown state becomes starting and the
// intent pending, as BeginLaunch does. The caller must not touch the unit
// manager before it returns.
//
// The registry records what the home signed and decides nothing the home's
// launch log decides: the gates of BeginLaunch (the shown state, the manager,
// the parent's state, earlier coordinators, a profile it cannot read) do not
// apply, so that a unit the manager may hold can always be stopped. What it
// refuses, writing nothing, is a binding that is not the home's or not this
// role's, with ErrBindingRefused (matching the launchrec refusal under it)
// unless said otherwise, in this order:
//
//   - the signature does not verify under the pinned home key, or the unit
//     does not derive from the record;
//   - the log_id is not the registry's launch log, the holder is not this
//     daemon's instance, key.home is not its authority, or the record's role
//     is not role;
//   - role is not defined (ErrNoRole), or its define's head key is not the
//     record's key;
//   - the launch sequence is not above every earlier binding's, or the role
//     epoch is not above the role's last (also ErrStaleEpoch);
//   - supersedes is not null exactly when the role has no launch yet, or does
//     not name the role's current launch with its recorded outcome; a launch
//     whose outcome is pending is ErrLaunchPending;
//   - a coordinator's parent is not its lead's current launch; a lead that is
//     not defined or has no launch is ErrLaunchNoParent.
//
// A registry of version 1 or 2 refuses it with ErrCrossMode.
func (r *Registry) BeginLaunchBound(role leadrole.Role, binding []byte) (Intent, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.usable(); err != nil {
		return Intent{}, err
	}
	if !r.v3() {
		return Intent{}, fmt.Errorf("%w: a binding is the managed registry's", ErrCrossMode)
	}
	rec, err := r.admitBound(role, binding)
	if err != nil {
		return Intent{}, err
	}
	next, err := r.mutate(kindLaunchBegin, role, newBoundBegin(role, rec, binding))
	if err != nil {
		return Intent{}, err
	}
	return *next.Intent, nil
}

// admitBound is every check of a binding that does not need the other fields
// of its record, with the registry's state: those of BeginLaunchBound, in its
// order, for the line of a launch-begin that is being written or replayed.
func (r *Registry) admitBound(role leadrole.Role, line []byte) (launchrec.Record, error) {
	refuse := func(format string, a ...any) error {
		return fmt.Errorf("%w: %s", ErrBindingRefused, fmt.Sprintf(format, a...))
	}
	rec, err := launchrec.VerifySignature(r.pins.Key, line)
	if err != nil {
		return launchrec.Record{}, fmt.Errorf("%w: %w", ErrBindingRefused, err)
	}
	if err := launchrec.CheckUnit(rec); err != nil {
		return launchrec.Record{}, fmt.Errorf("%w: %w", ErrBindingRefused, err)
	}
	switch {
	case rec.LogID != r.pins.LaunchLogID:
		return launchrec.Record{}, refuse("log_id is not the registry's launch log")
	case rec.Holder.Authority != r.binding.Authority:
		return launchrec.Record{}, refuse("holder.authority is not this daemon's")
	case rec.Holder.Incarnation != r.binding.Incarnation:
		return launchrec.Record{}, refuse("holder.incarnation is not this daemon's store incarnation")
	case rec.Key.Home != r.binding.Authority:
		return launchrec.Record{}, refuse("key.home is not this daemon's authority")
	case rec.Role != role.String():
		return launchrec.Record{}, refuse("the record's role is not %s", role)
	}
	e, ok := r.roles[role]
	if !ok {
		return launchrec.Record{}, fmt.Errorf("%w: %s", ErrNoRole, role)
	}
	if e.Assignment == nil || e.Assignment.Head.Key != rec.Key {
		return launchrec.Record{}, refuse("key is not the head key of the role's define")
	}
	if rec.Sequence <= r.launchSeq {
		return launchrec.Record{}, refuse("sequence %d is not above the last binding's, %d", rec.Sequence, r.launchSeq)
	}
	if rec.RoleEpoch <= e.Epoch {
		return launchrec.Record{}, fmt.Errorf("%w: %w: role epoch %d is not above the role's, %d", ErrBindingRefused, ErrStaleEpoch, rec.RoleEpoch, e.Epoch)
	}
	switch cur := e.Intent; {
	case cur == nil:
		if rec.Supersedes != nil {
			return launchrec.Record{}, refuse("the first launch of the role supersedes another")
		}
	case cur.Outcome == OutcomePending:
		return launchrec.Record{}, ErrLaunchPending
	default:
		if s := rec.Supersedes; s == nil || s.RoleEpoch != cur.Epoch || s.LaunchIntent != cur.ID || s.Outcome != string(cur.Outcome) {
			return launchrec.Record{}, refuse("supersedes is not the role's current launch with its outcome")
		}
	}
	if role.Kind() == leadrole.KindCoordinator {
		lead, ok := r.roles[role.Parent()]
		if !ok || lead.Intent == nil {
			return launchrec.Record{}, ErrLaunchNoParent
		}
		if p := rec.Parent; p == nil || p.RoleEpoch != lead.Intent.Epoch || p.LaunchIntent != lead.Intent.ID {
			return launchrec.Record{}, refuse("parent is not the lead's current launch")
		}
	}
	return rec, nil
}

// SnapshotCheckpoint identifies the rows in an authenticated full snapshot.
// Older definitions contain only their selected row. When adopting a full
// snapshot, compare those observations wherever their checkpoint is known.
func (r *Registry) SnapshotCheckpoint(sequence uint64, digest string, rows map[assignment.Key]assignment.Row) (LedgerRef, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.usable(); err != nil {
		return LedgerRef{}, err
	}
	if !r.v3() {
		return LedgerRef{}, ErrCrossMode
	}
	for _, e := range r.roles {
		old := e.Assignment
		if old.Ledger.RowsDigest != "" || old.Ledger.Sequence != sequence {
			continue
		}
		row, ok := rows[old.Head.Key]
		if !ok || old.Ledger.Digest != digest || old.Head != row.Head || old.PublicDigest != row.PublicDigest {
			return LedgerRef{}, fmt.Errorf("%w: snapshot conflicts with registered row", ErrStaleRevision)
		}
	}
	return LedgerRef{LedgerID: r.pins.LedgerID, Sequence: sequence, Digest: digest, RowsDigest: snapshotRowsDigest(rows)}, nil
}

// Include every decoded row so the first definition of a second role at the
// same checkpoint must agree with what the home supplied for the first role.
// Order by key and hash only the ledger fields on the snapshot wire.
func snapshotRowsDigest(rows map[assignment.Key]assignment.Row) string {
	keys := slices.SortedFunc(maps.Keys(rows), func(a, b assignment.Key) int {
		return cmp.Or(cmp.Compare(a.Home, b.Home), cmp.Compare(a.Project, b.Project), cmp.Compare(a.Role, b.Role))
	})
	hash := sha256.New()
	enc := json.NewEncoder(hash)
	for _, key := range keys {
		r := rows[key]
		// These wire types contain only strings and integers.
		_ = enc.Encode(struct {
			Head         assignment.Head
			Holder       assignment.Binding
			PublicDigest string
		}{r.Head, r.Holder, r.PublicDigest})
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// ConfirmBound records the accepted checkpoint for an unchanged row without
// writing a role definition. Repeating the same checkpoint writes nothing.
func (r *Registry) ConfirmBound(role leadrole.Role, a Assignment) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.usable(); err != nil {
		return err
	}
	if !r.v3() {
		return ErrCrossMode
	}
	if err := a.validate(); err != nil {
		return err
	}
	if err := r.checkConfirmation(role, a); err != nil {
		return err
	}
	if r.checkpoint == a.Ledger {
		return nil
	}
	rec, line, sum, err := r.prepare(kindLedgerCheckpoint, role, &a)
	if err != nil {
		return err
	}
	if err := r.commit(rec, line, sum); err != nil {
		return err
	}
	r.checkpoint = a.Ledger
	return nil
}

func (r *Registry) checkConfirmation(role leadrole.Role, a Assignment) error {
	old := r.roles[role].Assignment
	if old == nil || a.Head != old.Head || a.PublicDigest != old.PublicDigest || a.Ledger.RowsDigest == "" {
		return invalid("checkpoint does not confirm the registered row")
	}
	return r.checkDefineBound(role, a)
}

func (r *Registry) checkDefineBound(role leadrole.Role, a Assignment) error {
	switch {
	case a.Head.Key.Home != r.binding.Authority:
		return invalid("head key home is not this daemon's authority")
	case a.Head.Key.Project != role.Project():
		return invalid("head key project is not the role's project")
	case a.Ledger.LedgerID != r.pins.LedgerID:
		return invalid("ledger id is not the registry's ledger")
	}
	// A definition read from a full snapshot is checked against the ledger,
	// including for a role that has never been defined. Old definitions
	// replay under their original per-role admission rules.
	if a.Ledger.RowsDigest != "" || r.checkpoint.RowsDigest != "" {
		if err := a.Ledger.checkAfter(r.checkpoint); err != nil {
			return err
		}
	}
	if old := r.roles[role].Assignment; old != nil {
		if a.Ledger.Sequence < old.Ledger.Sequence {
			return fmt.Errorf("%w: ledger sequence %d is below the role's, %d", ErrStaleRevision, a.Ledger.Sequence, old.Ledger.Sequence)
		}
		if a.Head.Revision < old.Head.Revision {
			return fmt.Errorf("%w: head revision %d is below the role's, %d", ErrStaleRevision, a.Head.Revision, old.Head.Revision)
		}
		if a.Ledger.RowsDigest != "" && (a.Head != old.Head || a.PublicDigest != old.PublicDigest) &&
			(a.Head.Revision == old.Head.Revision || a.Ledger.Sequence == old.Ledger.Sequence) {
			return fmt.Errorf("%w: row changed without advancing", ErrStaleRevision)
		}
	}
	return nil
}

// admitV3 applies the checks of a managed registry that need its state to a
// record that decoded: for a record being written and for a replayed one.
func (r *Registry) admitV3(rec record) error {
	switch p := rec.payload.(type) {
	case *defineBoundPayload:
		return r.checkDefineBound(rec.role, p.Assignment)
	case *beginPayload:
		_, err := r.admitBound(rec.role, p.line)
		return err
	}
	return nil
}

// install puts the entry a record produced in the registry, with whatever else
// the record changes in it. It is the one place besides reduce that changes
// state, for a live call and for replay alike.
func (r *Registry) install(rec record, next Entry) {
	r.roles[rec.role] = next
	if p, ok := rec.payload.(*defineBoundPayload); ok && p.Assignment.Ledger.Sequence >= r.checkpoint.Sequence {
		r.checkpoint = p.Assignment.Ledger
	}
	if !r.v3() {
		r.trackLate(rec, next)
	}
	if p, ok := rec.payload.(*beginPayload); ok && p.Binding != "" {
		r.launchSeq = p.rec.Sequence
		r.indexLaunch(rec.role, p)
	}
}
