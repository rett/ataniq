package launchrec

import (
	"bytes"
	"crypto/ed25519"

	"ataniq/internal/assignment"
	"ataniq/internal/unitid"
)

// Expect is what the launcher knows without reading the record: the home key
// pinned in root's trust root, and the log, the daemon and the boot it serves,
// from root's instance file. A member left empty matches no record, so an
// Expect that is not filled in refuses everything.
type Expect struct {
	// HomeKey is the home's public key, pinned independently of the record.
	HomeKey ed25519.PublicKey
	// LogID is the launch log's ID: 32 lower-case hex digits.
	LogID string
	// Authority and Incarnation are the executing daemon's instance
	// authority and store incarnation. A daemon restored from a backup has
	// another incarnation, so the records of the old one are foreign.
	Authority, Incarnation string
	// BootID is the current boot's identity.
	BootID string
}

// Verified is a record that passed a launcher check, with what the launcher
// goes on to use. Nothing in it is a claim: each member was recomputed.
type Verified struct {
	Record
	// Line is the record's line, as checked.
	Line []byte
	// LaunchID is the launch the record binds: role epoch and intent.
	LaunchID assignment.LaunchID
	// TupleDigest is the digest the unit names derive from.
	TupleDigest string
	// HolderUnit and WorkloadUnit are the names of the launch's two units,
	// recomputed from the tuple.
	HolderUnit, WorkloadUnit string
}

// bound checks what both launcher checks share: the signature under the
// pinned key, the log, the daemon instance and the boot.
func bound(line []byte, e Expect) (Record, error) {
	r, err := VerifySignature(e.HomeKey, line)
	if err != nil {
		return Record{}, err
	}
	switch {
	case r.LogID != e.LogID:
		return Record{}, fail(ReasonForeignLog, "log_id: is not this log's")
	case r.Holder.Authority != e.Authority:
		return Record{}, fail(ReasonForeignInstance, "holder.authority: is not this daemon's")
	case r.Holder.Incarnation != e.Incarnation:
		return Record{}, fail(ReasonForeignInstance, "holder.incarnation: is not this daemon's store incarnation")
	case r.BootID != e.BootID:
		return Record{}, fail(ReasonOtherBoot, "boot_id: was issued on another boot")
	}
	return r, nil
}

func verified(r Record, line []byte) (Verified, error) {
	workload, err := r.WorkloadName()
	if err != nil {
		return Verified{}, err
	}
	return Verified{
		Record:       r.clone(),
		Line:         bytes.Clone(line),
		LaunchID:     r.LaunchID(),
		TupleDigest:  r.Unit.TupleDigest,
		HolderUnit:   r.Unit.Name,
		WorkloadUnit: workload,
	}, nil
}

// VerifyForStart is the launcher's check before it makes the units of a
// launch. It checks, in order: the signature under e.HomeKey in the launch
// namespace (bad-signature); log_id (foreign-log); the holder's authority and
// incarnation (foreign-instance: a restored daemon has a new incarnation, so
// every name it derives differs and an old record is refused); boot_id
// (other-boot); that issued_boottime_ns <= now <= not_after_boottime_ns, with
// now in nanoseconds of CLOCK_BOOTTIME as the caller read it (expired: a now
// equal to not_after passes, one more is refused, and so is one before the
// issue); that unit derives from the tuple (name-mismatch); and that a lead
// record has a decision (decision-missing), the home's condition 9 checked
// again where the unit is made. A coordinator runs under its lead's approved
// launch and may have none.
//
// It reads no clock and no file. It does not say that the unit name is still
// unused: the consumed-name record, which refuses a name that was already
// used, and the go-file fence belong to the launcher (svc-launcher), which
// must apply them as well.
func VerifyForStart(line []byte, e Expect, nowBoottimeNS uint64) (Verified, error) {
	r, err := bound(line, e)
	if err != nil {
		return Verified{}, err
	}
	if nowBoottimeNS < r.IssuedBoottimeNS || nowBoottimeNS > r.NotAfterBoottimeNS {
		return Verified{}, fail(ReasonExpired, "not_after_boottime_ns: now is outside the record's start window")
	}
	if err := CheckUnit(r); err != nil {
		return Verified{}, err
	}
	if kind, err := unitid.ClassifyRole(r.Role); err == nil && kind == unitid.RoleLead && r.Decision == nil {
		return Verified{}, fail(ReasonDecisionMissing, "decision: a lead launch needs a seat decision")
	}
	return verified(r, line)
}

// VerifyForStop is the launcher's check before it stops the units of a
// launch. It checks the signature, the log, the instance, the boot and the
// unit derivation, as VerifyForStart does, and nothing more: no expiry, since
// a record may be long past its start window when its units are stopped, and
// no decision, since a stop is never an effect start. It reads no clock and no
// file.
func VerifyForStop(line []byte, e Expect) (Verified, error) {
	r, err := bound(line, e)
	if err != nil {
		return Verified{}, err
	}
	if err := CheckUnit(r); err != nil {
		return Verified{}, err
	}
	return verified(r, line)
}
