package launcher

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"

	"ataniq/internal/activation"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/launcher/brokerwire"
)

// maxExeBytes is the most bytes of an executable the launcher hashes for the
// activation record's builds. A real build is far smaller; a file over it is
// not any build the record could name.
const maxExeBytes = 512 << 20

// errTooLarge is returned by hashExe for a file over maxExeBytes.
var errTooLarge = errors.New("launcher: the executable is over the size limit")

// seenActivation is the highest activation epoch the launcher accepted and the
// digest that carried it, as the consumed record replays them: the zero Seen
// while it holds none, or while it cannot be trusted (the degraded mode, whose
// starts the policy refuses with record-rollback in any case).
func (c *consumedStore) seenActivation() activation.Seen {
	if c.st == nil {
		return activation.Seen{}
	}
	return activation.Seen{Epoch: c.st.seenEpoch, Digest: c.st.seenDigest}
}

// activationText is the detail of a refusal by a rule of internal/activation:
// the package's own member-and-rule text after its reason word ("invalid:
// signature: ...", "rollback: ..."). The text never holds file contents.
func activationText(err error) string {
	var ae *activation.Error
	switch {
	case !errors.As(err, &ae):
		return string(activation.ReasonInvalid)
	case ae.Detail == "":
		return string(ae.Reason)
	}
	return string(ae.Reason) + ": " + ae.Detail
}

// buildsRefusal is the refusal of a build that is not the record's: the detail
// is the package's member-and-rule text ("builds.ataniqd: differs from the
// record").
func buildsRefusal(err error) *Refusal {
	var ae *activation.Error
	if !errors.As(err, &ae) || ae.Detail == "" {
		return refuse(brokerwire.CodeBuildMismatch, "builds: differs from the record")
	}
	return refuse(brokerwire.CodeBuildMismatch, "%s", ae.Detail)
}

// gate is the record half of an activation check (N6 3.3), step 2 of both
// starts: it runs right after the launch record was verified and before
// anything is read or written, and the first failure refuses the start with no
// unit, no append, no folder and no go-file. In this order:
//
//  1. the layout names the activation package's record, signature and pin
//     (in a dev launch build the waiver's path and no signature or pin), as
//     both the release and the dev layouts do; a layout that does not is
//     activation-off;
//  2. the installed record is read, once, through Config.Activation, which
//     verifies its signature against the root-owned pin: absent is
//     activation-off, an untrusted or damaged one activation-invalid;
//  3. its epoch is not lower than the highest the launcher accepted, and does
//     not reuse it with another digest: activation-invalid, "rollback";
//  4. its instance is the one of the connection's instance file, and its scope
//     lists the launch's home and project: activation-mismatch;
//  5. the launch record binds exactly its digest (N1 1.2): activation-mismatch;
//  6. the launcher's own executable is its build: build-mismatch;
//  7. in a dev launch build, the waiver-uses record is usable, the host shows no
//     production marker and the clock is not behind the record's last line:
//     record-rollback or unavailable, trust-root, activation-invalid. A release
//     build has no such step.
//
// Its phase is not checked: both phases allow start, and send and interrupt
// never reach the launcher. It returns the verified record, which policy
// compares the executables with and start-holder records the epoch of.
func (rc *reqCtx) gate(v launchrec.Verified) (*activation.Verified, *Refusal) {
	l := rc.cfg.Layout
	if l.RecordPath != activation.RecordPath || l.RecordSigPath != activation.SignaturePath || l.RecordSignersPath != activation.SignersPath {
		return nil, refuse(brokerwire.CodeActivationOff, "the layout's record is not the activation record")
	}
	if rc.cfg.Activation == nil {
		return nil, refuse(brokerwire.CodeActivationOff, "no activation reader")
	}
	st := rc.cfg.Activation()
	switch st.Status {
	case activation.Off:
		return nil, refuse(brokerwire.CodeActivationOff, "%s", string(activation.ReasonAbsent))
	case activation.Valid:
		if st.Verified == nil {
			return nil, refuse(brokerwire.CodeActivationInvalid, "%s", string(activation.ReasonInvalid))
		}
	default:
		if st.Reason == nil {
			return nil, refuse(brokerwire.CodeActivationInvalid, "%s", string(activation.ReasonInvalid))
		}
		return nil, refuse(brokerwire.CodeActivationInvalid, "%s", activationText(st.Reason))
	}
	act := st.Verified
	if err := act.CheckEpoch(rc.s.store.seenActivation()); err != nil {
		return nil, refuse(brokerwire.CodeActivationInvalid, "%s", activationText(err))
	}
	if err := act.Record.CheckInstance(rc.inst.Authority, rc.inst.Incarnation); err != nil {
		return nil, refuse(brokerwire.CodeActivationMismatch, "%s", activationText(err))
	}
	if err := act.Record.CheckScope(v.Key.Home, v.Key.Project); err != nil {
		return nil, refuse(brokerwire.CodeActivationMismatch, "%s", activationText(err))
	}
	if v.ActivationDigest != act.Digest {
		return nil, refuse(brokerwire.CodeActivationMismatch, "activation_digest: differs from the installed record")
	}
	if !isLowerHex(rc.cfg.SelfSHA256, 64) {
		return nil, refuse(brokerwire.CodeBuildMismatch, "builds.%s: own executable not hashed", activation.ExeLauncher)
	}
	if err := act.Record.Builds.Check(activation.ExeLauncher, rc.cfg.SelfSHA256); err != nil {
		return nil, buildsRefusal(err)
	}
	if ref := rc.s.uses.check(rc, act); ref != nil {
		return nil, ref
	}
	return act, nil
}

// hashExe returns the SHA-256 of the executable f, read through the descriptor
// from its first byte, and errTooLarge for one over maxExeBytes.
func hashExe(f *os.File) (string, error) {
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(io.NewSectionReader(f, 0, 1<<62), maxExeBytes+1))
	if err != nil {
		return "", err
	}
	if n > maxExeBytes {
		return "", errTooLarge
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
