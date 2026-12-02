package activation

// The checks below are pure: none reads a file, a clock or the environment,
// and each returns nil or an *Error. They give each consumer's checks as
// functions; which consumer calls which is not decided here. The stop paths
// (stop and the brake) never call this package: they must work with no record
// at all, so a missing, invalid or rolled-back record cannot stop a stop.

// Seen is what a consumer persisted of the records it accepted: the highest
// epoch and the digest of the record that carried it. The zero value means
// nothing was seen yet. The home keeps it beside its launch head and the
// launcher beside its unit ledger; the daemon keeps none. The package has no
// store.
type Seen struct {
	Epoch  uint64
	Digest string
}

// CheckEpoch refuses a record whose epoch is lower than the one seen
// (rollback), and a record that reuses the seen epoch with another digest
// (rollback, "epoch reused": a second record signed with the same epoch). The
// same record again passes, and so does a higher epoch.
//
// What was seen is either the zero value or a whole state: an epoch above 0
// and the 64 lower-hex digest of the record that carried it. Any other stored
// state (an epoch with no digest, a malformed digest, a digest with no epoch)
// is refused as a rollback, whatever the record: with no digest to compare,
// every record of the seen epoch would pass and could not be told apart.
func (v Verified) CheckEpoch(seen Seen) error {
	if seen != (Seen{}) && (seen.Epoch == 0 || !lowerHex(seen.Digest, 64)) {
		return refuse(ReasonRollback, "activation_epoch: the stored epoch or digest is invalid")
	}
	switch e := v.Record.ActivationEpoch; {
	case e < seen.Epoch:
		return refuse(ReasonRollback, "activation_epoch: lower than the highest epoch accepted")
	case e == seen.Epoch && seen.Digest != v.Digest:
		return refuse(ReasonRollback, "activation_epoch: epoch reused")
	}
	return nil
}

func mismatch(member string) error {
	return refuse(ReasonMismatch, "%s: differs from the record", member)
}

// CheckInstance requires the daemon's authority and incarnation to equal the
// record's.
func (r Record) CheckInstance(authority, incarnation string) error {
	switch {
	case r.Instance.Authority != authority:
		return mismatch("instance.authority")
	case r.Instance.Incarnation != incarnation:
		return mismatch("instance.incarnation")
	}
	return nil
}

// CheckHome requires every member of the caller's home to equal the record's.
func (r Record) CheckHome(h Home) error {
	switch {
	case r.Home.KeyID != h.KeyID:
		return mismatch("home.key_id")
	case r.Home.LedgerID != h.LedgerID:
		return mismatch("home.ledger_id")
	case r.Home.Store != h.Store:
		return mismatch("home.store")
	case r.Home.Incarnation != h.Incarnation:
		return mismatch("home.incarnation")
	}
	return nil
}

// CheckWitness requires every member of the caller's witness (its config's
// slot and epoch, and WitnessKeySHA256 of its key) to equal the record's.
func (r Record) CheckWitness(w Witness) error {
	switch {
	case r.Witness.Slot.Witness != w.Slot.Witness:
		return mismatch("witness.slot.witness")
	case r.Witness.Slot.Authority != w.Slot.Authority:
		return mismatch("witness.slot.authority")
	case r.Witness.Slot.Store != w.Slot.Store:
		return mismatch("witness.slot.store")
	case r.Witness.SlotEpoch != w.SlotEpoch:
		return mismatch("witness.slot_epoch")
	case r.Witness.PublicKeySHA256 != w.PublicKeySHA256:
		return mismatch("witness.public_key_sha256")
	}
	return nil
}

// CheckScope refuses, as out-of-scope, a home and project that the record does
// not list.
func (r Record) CheckScope(home, project string) error {
	for _, s := range r.Scope {
		if s.Home == home && s.Project == project {
			return nil
		}
	}
	return refuse(ReasonOutOfScope, "scope: the home and project are not listed")
}

// Op is an operation on a managed lead.
type Op string

// The six operations. Phase 1 allows the first four, phase 2 all six.
const (
	OpView      Op = "view"
	OpStart     Op = "start"
	OpStop      Op = "stop"
	OpBrake     Op = "brake"
	OpSend      Op = "send"
	OpInterrupt Op = "interrupt"
)

// CheckPhase refuses an operation that the record's phase does not allow, and
// an operation it does not know. A stop path does not call it (see the top of
// this file).
func (r Record) CheckPhase(op Op) error {
	switch op {
	case OpView, OpStart, OpStop, OpBrake:
		if r.Phase == 1 || r.Phase == 2 {
			return nil
		}
	case OpSend, OpInterrupt:
		if r.Phase == 2 {
			return nil
		}
	default:
		return refuse(ReasonPhase, "phase: unknown operation")
	}
	return refuse(ReasonPhase, "phase: %d does not allow the operation", r.Phase)
}

// Check refuses an executable whose SHA-256 (64 lower hex) differs from the
// record's build, an executable name the record does not hold and a malformed
// digest. Hashing the executable, through a pidfd or a bound path, is the
// caller's.
func (b Builds) Check(exe Executable, sha256Hex string) error {
	want := b.hash(exe)
	switch {
	case want == "":
		return refuse(ReasonBuildMismatch, "builds: unknown executable")
	case !lowerHex(sha256Hex, 64):
		return refuse(ReasonBuildMismatch, "builds.%s: expected 64 lower hex", exe)
	case sha256Hex != want:
		return refuse(ReasonBuildMismatch, "builds.%s: differs from the record", exe)
	}
	return nil
}
