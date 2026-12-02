package assignment

import "slices"

// Reason names why Admit refused an effect start. It is the error Admit
// returns, so a caller can match it with errors.Is or compare it directly.
type Reason string

const (
	// ReasonHeadChanged: the row's head differs from the head the request
	// was submitted against, in any field.
	ReasonHeadChanged Reason = "assignment: head changed since submission"
	// ReasonPhase: the heads match but the phase does not admit effects.
	ReasonPhase Reason = "assignment: phase does not admit effects"
	// ReasonHolder: the submitting binding is not the row's holder, or is of
	// a kind Admit does not know.
	ReasonHolder Reason = "assignment: submitter is not the holder"
	// ReasonDigest: the submitted public digest is not the row's.
	ReasonDigest Reason = "assignment: public digest mismatch"
	// ReasonActivationOff: the live activation is not on.
	ReasonActivationOff Reason = "assignment: activation is off"
	// ReasonSessionLost: no live session or witness fence is held.
	ReasonSessionLost Reason = "assignment: no live session or witness fence"
	// ReasonSessionChanged: the live session or witness fence is not the one
	// the request was bound to, even at the same head.
	ReasonSessionChanged Reason = "assignment: session or witness fence replaced"
	// ReasonRoleEpoch: the request's launch is not the role's current launch,
	// a managed request names no launch, or a holder or a legacy request
	// carries launch members.
	ReasonRoleEpoch Reason = "assignment: role epoch changed"
	// ReasonLaunchStale: the current launch was bound under another key,
	// generation or binding than the row's.
	ReasonLaunchStale Reason = "assignment: launch bound under another generation"
	// ReasonRouteMissing: a required route has no live fence.
	ReasonRouteMissing Reason = "assignment: required route not live"
)

func (r Reason) Error() string { return string(r) }

// LaunchID names one launch of a role at its executing instance: the role
// epoch and the 128-bit intent the home allocated in its launch log. The role
// epoch alone never names a launch: a re-enrolled home restarts role epochs.
type LaunchID struct {
	Epoch  uint64 `json:"epoch,string"`
	Intent string `json:"intent"`
}

func (l LaunchID) valid() bool { return l.Epoch != 0 && validIntent(l.Intent) }

// LiveFacts are the facts the caller observes at the moment of the start,
// under its own admission gate. Admit never reads them from the ledger.
type LiveFacts struct {
	// Activation is true while the enrollment is activated.
	Activation bool
	// Session identifies the live session and witness fence now held, empty
	// when none is held. BoundSession is the one the request was bound to.
	// A release that replaces the session leaves the head unchanged, so the
	// two must match exactly. A caller takes Session from the live read and
	// BoundSession from the request, never both from the live read: the
	// comparison is vacuous when one source sets both.
	Session, BoundSession string
	// Launch is the role's current launch, from the live read of the home's
	// launch log, with the key, generation and binding ID of the head it was
	// issued under. BoundLaunch is the launch the request was made for. The
	// caller takes Launch from the live read and BoundLaunch from the
	// request, never both from the live read: the comparison is vacuous when
	// one source sets both.
	Launch, BoundLaunch LaunchID
	LaunchKey           Key
	LaunchGeneration    uint64
	LaunchBindingID     string
	// RequiredRoutes are the routes the effect needs, taken from the request.
	// LiveRoutes are the routes with a live fence now. Every required route
	// must be live; an empty list requires none, so a caller that needs a
	// route must refuse an empty list itself.
	RequiredRoutes, LiveRoutes []string
}

// Admit is a pure predicate: nil admits one effect start, anything else is a
// Reason. It checks the row's recorded admission against the head the request
// was submitted at (expected), never against the row's own head, then the
// holder, the public digest and the live facts, in that order. The first
// failing check decides the reason. A nil result is no permit: the caller
// must repeat the check under its gate at each actual start.
func Admit(row Row, expected Head, holder Binding, publicDigest string, live LiveFacts) error {
	if row.Head != expected {
		return ReasonHeadChanged
	}
	if !row.Permits(expected) {
		return ReasonPhase
	}
	if holder != row.Holder || holder.ID != expected.BindingID || !holder.knownKind() {
		return ReasonHolder
	}
	if publicDigest == "" || publicDigest != row.PublicDigest {
		return ReasonDigest
	}
	if !live.Activation {
		return ReasonActivationOff
	}
	if live.Session == "" {
		return ReasonSessionLost
	}
	if live.Session != live.BoundSession {
		return ReasonSessionChanged
	}
	if holder.RoleEpoch != 0 || holder.LaunchIntent != "" {
		return ReasonRoleEpoch
	}
	if holder.Kind == "managed" {
		if !live.BoundLaunch.valid() || live.Launch != live.BoundLaunch {
			return ReasonRoleEpoch
		}
		// The revision is not compared: hold events raise it while the phase
		// stays open. The request's own head is compared in full above.
		if live.LaunchKey != row.Head.Key || live.LaunchGeneration != row.Head.Generation ||
			live.LaunchBindingID != row.Head.BindingID {
			return ReasonLaunchStale
		}
	} else if live.Launch != (LaunchID{}) || live.BoundLaunch != (LaunchID{}) {
		return ReasonRoleEpoch
	}
	for _, route := range live.RequiredRoutes {
		if !slices.Contains(live.LiveRoutes, route) {
			return ReasonRouteMissing
		}
	}
	return nil
}
