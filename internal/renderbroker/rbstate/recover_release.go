package rbstate

import (
	"bytes"
)

// The pending release at startup (formats.md section 7.4, "Startup with a
// pending release"). A release that crashed between the phases of its
// commit (commitRelease) leaves the witness holding a pending release: the
// owner-record digest, the plan digest, the frozen state the release was
// planned from and the planned final state. Startup resolves it before any
// other check, in one of three ways:
//   - completed: the store's recomputed state (ReleaseStateOf) equals the
//     planned final state, the store's quarantine copy is cleared, the
//     stored plan of the owner record re-hashes (PlanDigest) to both its
//     stored digest and the pending digest, and the entry passes full
//     verification against the final summary. The witness commit (phase 3)
//     is then finished: the final summary becomes the current one,
//     committed, the summary before it the previous one, and the quarantine
//     and the pending release are cleared (vectors 59i, 59m, 66j);
//   - dropped: the store's recomputed state equals the frozen state, the
//     store still holds its quarantine copy, and the entry passes full
//     verification against the witness's current summary, so the release
//     never reached the store. The pending release is cleared and the
//     quarantine stays in force, so the release can be applied again (vector
//     59h);
//   - kept: in any other case the pending evidence stays as it is and the
//     envelope stays frozen: the witnessed quarantine, still in force since
//     phase 1, or RELEASE_PENDING decides (vectors 37h, 59ad, 59n, 59o, 59t,
//     59x, 59y). A kept release is decided again at every startup, so
//     restoring the genuine committed store later completes it (vector 59m).
//
// Every digest is recomputed from the store; nothing the store holds is
// trusted. The committed flag is not part of a release state: the states
// are compared with it aside, as SameSummary compares summaries. Damaged
// durable evidence, in the store or in the pending states, keeps the
// release; it never panics and never fails the startup.

// pendingOutcome is how a startup resolves a pending release.
type pendingOutcome int

const (
	pendingKept pendingOutcome = iota
	pendingCompleted
	pendingDropped
)

// resolvePending resolves the pending release of the store entry e of id,
// whose witness entry is we, at startup: completed, dropped or kept,
// changing we in place. A kept release leaves we as it is: its quarantine
// stays in force, which the startup then holds. It changes no store value;
// the startup rewrites the store's copies from the witness afterwards.
func (b *Broker) resolvePending(id string, e *Entry, we *WitnessEntry) error {
	switch b.pendingOutcome(id, e, we) {
	case pendingCompleted:
		final, _ := pendingState(we.PendingRelease.Final) // read by pendingOutcome
		summary := final.Summary
		summary.Committed = true
		we.Previous, we.Current = we.Current, &summary
		we.Quarantine, we.PendingRelease = nil, nil
	case pendingDropped:
		we.PendingRelease = nil
	}
	return nil
}

// pendingOutcome decides the pending release of we against the store entry
// e of id. Completion is tried first: a store equal to the final state is
// the release having reached the store, whatever the frozen state holds.
func (b *Broker) pendingOutcome(id string, e *Entry, we *WitnessEntry) pendingOutcome {
	pr := we.PendingRelease
	if pr == nil || e == nil {
		return pendingKept
	}
	state, err := ReleaseStateOf(id, e)
	if err != nil {
		return pendingKept
	}
	if b.releaseCompleted(id, e, state, pr) {
		return pendingCompleted
	}
	if b.releaseDropped(id, e, state, we) {
		return pendingDropped
	}
	return pendingKept
}

// releaseCompleted tells whether the store entry e of id, whose recomputed
// release state is state, holds the planned final state of the pending
// release pr.
func (b *Broker) releaseCompleted(id string, e *Entry, state ReleaseState, pr *PendingRelease) bool {
	final, err := pendingState(pr.Final)
	if err != nil || e.Quarantined != nil || !sameReleaseState(state, final) {
		return false
	}
	plan, ok := e.ReleasePlans[pr.OwnerRecord]
	if !ok {
		return false
	}
	digest, err := PlanDigest(plan)
	if err != nil || digest != plan.Digest || digest != pr.PlanDigest {
		return false
	}
	return FullVerify(b.deps.Signer, id, e, &final.Summary) == nil
}

// releaseDropped tells whether the store entry e of id, whose recomputed
// release state is state, holds the frozen state of the pending release of
// we and verifies against the witness's current summary: the release never
// reached the store.
func (b *Broker) releaseDropped(id string, e *Entry, state ReleaseState, we *WitnessEntry) bool {
	frozen, err := pendingState(we.PendingRelease.Frozen)
	if err != nil || e.Quarantined == nil || we.Current == nil || !sameReleaseState(state, frozen) {
		return false
	}
	return FullVerify(b.deps.Signer, id, e, we.Current) == nil
}

// pendingState reads a release state a pending release commits to, strictly.
func pendingState(raw []byte) (ReleaseState, error) {
	var st ReleaseState
	if err := decodeStrict(raw, &st); err != nil {
		return ReleaseState{}, err
	}
	return st, nil
}

// sameReleaseState compares two release states by their canonical bytes,
// the committed flag of their summaries aside.
func sameReleaseState(a, b ReleaseState) bool {
	a.Summary.Committed, b.Summary.Committed = false, false
	x, err1 := canonical(a)
	y, err2 := canonical(b)
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}
