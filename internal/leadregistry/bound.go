package leadregistry

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/leadrole"
)

// LedgerRef is the ledger checkpoint an assignment was read at: the ledger,
// the sequence of the checkpoint and its digest. The members are in the order
// of the journal.
type LedgerRef struct {
	Digest   string `json:"digest"`
	LedgerID string `json:"ledger_id"`
	Sequence uint64 `json:"sequence,string"`
	// RowsDigest identifies the complete set of rows at this checkpoint.
	// Earlier define records only identify the selected row.
	RowsDigest string `json:"rows_digest,omitempty"`
}

// checkAfter compares a full snapshot to the pinned ledger's last accepted
// checkpoint. An older journal can supply a ledger digest alone.
func (l LedgerRef) checkAfter(last LedgerRef) error {
	switch {
	case l.Sequence < last.Sequence:
		return fmt.Errorf("%w: ledger sequence %d is below %d", ErrStaleRevision, l.Sequence, last.Sequence)
	case l.Sequence == last.Sequence && l.Digest != last.Digest:
		return fmt.Errorf("%w: conflicting ledger digest", ErrStaleRevision)
	case l.Sequence == last.Sequence && last.RowsDigest != "" && l.RowsDigest != last.RowsDigest:
		return fmt.Errorf("%w: conflicting snapshot rows", ErrStaleRevision)
	}
	return nil
}

// Assignment is what a define of a managed registry carries in place of a
// project version: the head of the home's ledger row as the daemon read it,
// the row's public digest, and the checkpoint of the ledger they were read at.
// The registry stores it as given and checks only its shape and that it moves
// forward; the home decides what it means.
type Assignment struct {
	Head         assignment.Head `json:"head"`
	Ledger       LedgerRef       `json:"ledger"`
	PublicDigest string          `json:"public_digest"`
}

// validate checks the shape of the assignment, with nothing of the registry:
// positive counters, hex digests, bounded texts.
func (a Assignment) validate() error {
	h := a.Head
	if h.Generation == 0 || h.Revision == 0 {
		return invalid("head generation and revision must be positive")
	}
	for _, f := range []struct{ name, v string }{
		{"head binding id", h.BindingID}, {"head transfer id", h.TransferID}, {"head phase", string(h.Phase)},
		{"head key home", h.Key.Home}, {"head key project", h.Key.Project}, {"head key role", h.Key.Role},
	} {
		if err := validText(f.name, f.v, assignment.MaxReferenceBytes, false); err != nil {
			return err
		}
	}
	switch {
	case len(a.PublicDigest) != hashHexLen || !isLowerHex([]byte(a.PublicDigest)):
		return invalid("public digest is not a hex SHA-256")
	case len(a.Ledger.Digest) != hashHexLen || !isLowerHex([]byte(a.Ledger.Digest)):
		return invalid("ledger digest is not a hex SHA-256")
	case a.Ledger.RowsDigest != "" && (len(a.Ledger.RowsDigest) != hashHexLen || !isLowerHex([]byte(a.Ledger.RowsDigest))):
		return invalid("ledger rows digest is not a hex SHA-256")
	case len(a.Ledger.LedgerID) != 32 || !isLowerHex([]byte(a.Ledger.LedgerID)):
		return invalid("ledger id is not 32 lower-case hex characters")
	case a.Ledger.Sequence == 0:
		return invalid("ledger sequence 0")
	}
	return nil
}

// boundShaped reports whether the assignment member of a define record has a
// member only the assignment of version 3 has.
func boundShaped(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var members map[string]json.RawMessage
	if json.Unmarshal(raw, &members) != nil {
		return false
	}
	for _, name := range []string{"head", "ledger", "public_digest"} {
		if _, ok := members[name]; ok {
			return true
		}
	}
	return false
}

// profiled is a define payload: the requested profile whose stored bytes give
// the profile digest (see [requestedDigest]).
type profiled interface {
	requested() Requested
	setProfile(digest string, foreign bool)
}

func (d *definePayload) requested() Requested { return d.Requested }
func (d *definePayload) setProfile(digest string, foreign bool) {
	d.digest, d.foreign = digest, foreign
}

// defineBoundPayload is the define record of a managed registry: today's
// payload with the assignment of the home's ledger in place of the project
// version.
type defineBoundPayload struct {
	Assignment Assignment `json:"assignment"`
	Manager    Manager    `json:"manager"`
	Requested  Requested  `json:"requested"`

	// See definePayload.
	digest  string
	foreign bool
}

func (d *defineBoundPayload) requested() Requested { return d.Requested }
func (d *defineBoundPayload) setProfile(digest string, foreign bool) {
	d.digest, d.foreign = digest, foreign
}

func (d *defineBoundPayload) validate() error {
	if err := d.Manager.validate(); err != nil {
		return err
	}
	return d.Assignment.validate()
}

// checkRole checks the profile for the kind of role.
func (d *defineBoundPayload) checkRole(role leadrole.Role) error {
	return d.Requested.validateFor(role)
}

// checkMode: only a managed registry has a define of this shape.
func (d *defineBoundPayload) checkMode(v3 bool) error {
	if !v3 {
		return fmt.Errorf("a define with an assignment of version 3 in a journal of version 1 or 2")
	}
	return nil
}

// checkMode: a launch of version 3 holds the binding and every other member
// is the binding's own; a launch of version 1 or 2 holds no binding. The
// binding is decoded here, strictly, and kept on the payload; whether it is the
// home's is [Registry.admitBound]'s to say.
func (b *beginPayload) checkMode(v3 bool) error {
	if !v3 {
		if b.Binding != "" {
			return fmt.Errorf("a binding in a journal of version 1 or 2")
		}
		return nil
	}
	if b.Assignment != nil {
		return fmt.Errorf("a project assignment in a launch of version 3")
	}
	line, err := base64.StdEncoding.Strict().DecodeString(b.Binding)
	if err != nil || base64.StdEncoding.EncodeToString(line) != b.Binding {
		return fmt.Errorf("the binding is not standard padded base64")
	}
	rec, err := launchrec.Decode(line)
	if err != nil {
		return fmt.Errorf("the binding does not decode: %w", err)
	}
	workload, err := rec.WorkloadName()
	if err != nil {
		return fmt.Errorf("the binding has no workload unit: %w", err)
	}
	var parentEpoch uint64
	if rec.Parent != nil {
		parentEpoch = rec.Parent.RoleEpoch
	}
	for _, c := range []struct {
		name string
		ok   bool
	}{
		{"intent", b.IntentID == rec.LaunchIntent},
		{"epoch", b.Epoch == rec.RoleEpoch},
		{"unit", b.UnitName == rec.Unit.Name},
		{"profile_digest", b.ProfileDigest == rec.ProfileDigest},
		{"parent_epoch", b.ParentEpoch == parentEpoch},
		{"boot_id", b.BootID == rec.BootID},
	} {
		if !c.ok {
			return fmt.Errorf("%s is not the binding's", c.name)
		}
	}
	b.rec, b.line, b.workload = rec, line, workload
	return nil
}

// checkMode: an outcome of version 3 only has the outcome expired-unsent and a
// reason.
func (o *outcomePayload) checkMode(v3 bool) error {
	if !v3 && (o.Outcome == OutcomeExpiredUnsent || o.Reason != "") {
		return fmt.Errorf("the outcome %q or a reason in a journal of version 1 or 2", string(o.Outcome))
	}
	return nil
}

// newBoundBegin is the launch-begin payload of a binding that
// [Registry.admitBound] has passed: every member is derived from the record.
func newBoundBegin(role leadrole.Role, rec launchrec.Record, line []byte) *beginPayload {
	b := &beginPayload{
		IntentID:      rec.LaunchIntent,
		Epoch:         rec.RoleEpoch,
		UnitName:      rec.Unit.Name,
		ProfileDigest: rec.ProfileDigest,
		BootID:        rec.BootID,
		Binding:       base64.StdEncoding.EncodeToString(line),
	}
	if role.Kind() == leadrole.KindCoordinator && rec.Parent != nil {
		b.ParentEpoch = rec.Parent.RoleEpoch
		b.Identity = role.Identity(b.ParentEpoch, b.Epoch)
	}
	return b
}

// intent is the launch intent a launch-begin of version 3 opens.
func (b *beginPayload) boundIntent(at record) *Intent {
	in := &Intent{
		ID:            b.IntentID,
		Epoch:         b.Epoch,
		UnitName:      b.UnitName,
		ProfileDigest: b.ProfileDigest,
		At:            at.at,
		Outcome:       OutcomePending,
		ParentEpoch:   b.ParentEpoch,
		Identity:      b.Identity,
		BootIdentity:  b.BootID,
		LaunchSeq:     b.rec.Sequence,
		TupleDigest:   b.rec.Unit.TupleDigest,
		WorkloadUnit:  b.workload,
		Binding:       bytes.Clone(b.line),
	}
	if b.rec.Parent != nil {
		in.ParentIntent = b.rec.Parent.LaunchIntent
	}
	return in
}
