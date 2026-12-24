package homeclient

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/dispatch/admission"
	"ataniq/internal/homegate"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/unitid"
)

// RouteHome is the one route the live source vouches for: the home gate
// connection the launch check judged. A start's Request.Routes names it.
const RouteHome = "home"

// maxSessionText is the longest string of [SessionText], the control
// journal's longest identifier.
const maxSessionText = 256

// Target is what a live read is for: the ledger row's key, the canonical role
// of the launch (a lead or a coordinator under it), and the launch-log
// sequence the read must reach. The lifecycle puts it in the context of a
// start with [WithTarget], beside admission.WithRequest, because the
// admission request's key is not readable by a source.
type Target struct {
	Key  assignment.Key
	Role string
	// AtLeast is the launch-log sequence the snapshot must reach: the
	// sequence of the record a start is for, or 0 for a send to a running
	// launch.
	AtLeast uint64
}

// TargetOf is the target of a start of the record v.
func TargetOf(v launchrec.Verified) Target {
	return Target{Key: v.Key, Role: v.Role, AtLeast: v.Sequence}
}

type targetKey struct{}

// WithTarget returns a context whose live reads are for t.
func WithTarget(ctx context.Context, t Target) context.Context {
	return context.WithValue(ctx, targetKey{}, t)
}

// valid says that the role is a lead or a coordinator and belongs to the
// project of the key.
func (t Target) valid() bool {
	kind, err := unitid.ClassifyRole(t.Role)
	if err != nil || (kind != unitid.RoleLead && kind != unitid.RoleCoordinator) {
		return false
	}
	// The role has the form <project>/..., which the classification checked.
	return t.Role[:strings.IndexByte(t.Role, '/')] == t.Key.Project
}

// SessionText is the daemon's one string form of a home session, for
// assignment.LiveFacts.Session, admission.Request.Session and
// deskcontrol.Session: the decimal fence, a colon and the session key id. The
// fence comes first, which makes the form injective, since a key id may
// itself hold a colon. It is "" for a zero fence, an empty key id, a key id
// with a byte outside 0x21 to 0x7e or a quote or a backslash, and a form over
// 256 bytes, so it always fits the control journal's identifier grammar; ""
// is no session, and assignment.Admit refuses it.
func SessionText(s WitnessSession) string {
	if s.Fence == 0 || s.SessionKeyID == "" {
		return ""
	}
	for i := 0; i < len(s.SessionKeyID); i++ {
		if c := s.SessionKeyID[i]; c < 0x21 || c > 0x7e || c == '"' || c == '\\' {
			return ""
		}
	}
	text := strconv.FormatUint(s.Fence, 10) + ":" + s.SessionKeyID
	if len(text) > maxSessionText {
		return ""
	}
	return text
}

// RecordSession is the home session a launch record names. A start's
// Request.Session is SessionText of it, so a record bound under a session
// that was since replaced is refused by assignment.Admit (N1 3.6).
func RecordSession(v launchrec.Verified) WitnessSession {
	return WitnessSession{SessionKeyID: v.Session.SessionKeyID, Fence: v.Session.Fence}
}

// ErrNoTarget is the refusal of a live read whose context carries no valid
// [Target]. Nothing is read.
var ErrNoTarget = errors.New("homeclient: the live read has no valid target")

// LiveSource returns the admission live source over this client's latest
// verified snapshot. It reads: the only call it can make to the home is
// [Client.Refresh] on the connection that is already open, and it writes
// nothing to the registry itself. A fork that it finds is recorded in the
// client and reported to the owner, as the catch-up does. It never starts
// anything and never dials. It sets none of
// the bound members of the live facts: the caller takes BoundLaunch and
// BoundSession from the request, and the boundary overwrites them. A stop
// never calls it. Its Snapshot method documents what it reads and in what
// order.
func (c *Client) LiveSource() admission.LiveSource { return liveSource{c: c} }

type liveSource struct{ c *Client }

// Snapshot reads the live facts of the context's [Target]:
//
//   - the ledger row of the target's key, from the snapshot;
//   - Launch, LaunchKey, LaunchGeneration and LaunchBindingID from the latest
//     verified launch of the target's role in the registry, which is the home's
//     launch log caught up to the snapshot's head;
//   - Session from the connection whose ready the witness view was judged
//     against;
//   - Activation and the one route [RouteHome].
//
// When the snapshot is behind the larger of the target's AtLeast and the
// registry's last sequence, one Refresh fetches a new one. Then the refusals
// of [Client.StartAllowed] apply in its order, for a send as for a start, with
// the age of the witness view judged against the clock now; a stale view is
// not a reason to refresh. A snapshot still behind is [ErrSnapshotBehind]. A
// snapshot whose catch-up has not completed is [ErrRegistryBehind], and one at
// the registry's last sequence with another chain hash is [ErrRegistryAhead]:
// the read then records the fork and tells the owner, as the catch-up does.
//
// It sets none of BoundSession, BoundLaunch and RequiredRoutes: the caller
// takes BoundLaunch and BoundSession from the request, and the admission
// boundary overwrites all three.
func (s liveSource) Snapshot(ctx context.Context) (admission.Snapshot, error) {
	t, ok := ctx.Value(targetKey{}).(Target)
	if !ok || !t.valid() {
		return admission.Snapshot{}, ErrNoTarget
	}
	c := s.c
	entries, err := c.loadEntries()
	if err != nil {
		return admission.Snapshot{}, registryRefusal(err)
	}
	if need := needOf(t, entries); c.snapshotSeq() < need {
		if c.hasSnapshot() {
			if err := c.Refresh(ctx); err != nil {
				return admission.Snapshot{}, err
			}
			if entries, err = c.loadEntries(); err != nil {
				return admission.Snapshot{}, registryRefusal(err)
			}
		}
	}
	inh, inhErr := c.cfg.Registry.Inhibitions()
	now := c.cfg.Clock.BoottimeNS()
	var untold *Error // a fork the owner has not been told of
	defer func() {
		// Runs after the unlock below.
		if untold != nil {
			c.raiseAhead(untold)
		}
	}()
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.refusalLocked(entries, now, &t.Key, inh, inhErr); e != nil {
		return admission.Snapshot{}, e
	}
	if c.snap == nil {
		return admission.Snapshot{}, fail(ReasonSnapshotBehind, "there is no snapshot")
	}
	seq := uint64(c.snap.LaunchLog.Sequence)
	if seq < needOf(t, entries) {
		return admission.Snapshot{}, fail(ReasonSnapshotBehind, "the snapshot's launch log is at %d, below %d", seq, needOf(t, entries))
	}
	last, hash := lastOf(entries)
	if seq > last {
		// A refresh of another caller took a newer snapshot after the
		// registry was read: try again.
		return admission.Snapshot{}, fail(ReasonRegistryBehind, "the snapshot is above the registry")
	}
	if seq == last && last > 0 && hash != c.snap.LaunchLog.ChainHash {
		// The registry's last record is not the one at the snapshot's head:
		// the two are forks. That is no race, although the entries were read
		// before the lock, because the registry's log only grows within a
		// process. So the read leaves the evidence the catch-up would: every
		// start is refused until the next launch check on a new connection.
		e, tell := c.aheadLocked(last, seq, whyForked)
		if tell {
			untold = e
		}
		return admission.Snapshot{}, e
	}
	row, e := rowOf(c.snap, t.Key)
	if e != nil {
		return admission.Snapshot{}, e
	}
	live := assignment.LiveFacts{
		Activation: true,
		Session:    SessionText(c.session),
		LiveRoutes: []string{RouteHome},
	}
	for i := len(entries) - 1; i >= 0; i-- {
		if v := entries[i].v; v.Key == t.Key && v.Role == t.Role {
			live.Launch, live.LaunchKey = v.LaunchID, v.Key
			live.LaunchGeneration, live.LaunchBindingID = v.Record.Head.Generation, v.Record.Head.BindingID
			break
		}
	}
	return admission.Snapshot{Row: row, Live: live}, nil
}

// needOf is the launch-log sequence a snapshot must reach for t: the larger of
// the target's and the registry's last verified one.
func needOf(t Target, entries []entry) uint64 {
	last, _ := lastOf(entries)
	return max(t.AtLeast, last)
}

func (c *Client) hasSnapshot() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snap != nil
}

// snapshotSeq is the launch-log sequence of the latest snapshot, 0 with none.
func (c *Client) snapshotSeq() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.snap == nil {
		return 0
	}
	return uint64(c.snap.LaunchLog.Sequence)
}

// rowOf is the one ledger row of key in the snapshot: the head and the holder
// decode strictly, the holder is a valid binding of a known kind, and the
// public digest is copied. No row, two rows, a row that does not decode or a
// holder that is not valid is row-missing. The envelope is not read.
func rowOf(snap *homegate.SnapshotBody, key assignment.Key) (assignment.Row, *Error) {
	var found *homegate.SnapshotRow
	var head assignment.Head
	for i := range snap.Rows {
		var h assignment.Head
		if err := frame.Unmarshal(snap.Rows[i].Head, &h, frame.MaxFrame); err != nil {
			return assignment.Row{}, fail(ReasonRowMissing, "a row of the snapshot does not decode")
		}
		if h.Key != key {
			continue
		}
		if found != nil {
			return assignment.Row{}, fail(ReasonRowMissing, "the snapshot has two rows for the key")
		}
		found, head = &snap.Rows[i], h
	}
	if found == nil {
		return assignment.Row{}, fail(ReasonRowMissing, "the snapshot has no row for the key")
	}
	return decodeRow(head, *found)
}

func decodeRow(head assignment.Head, found homegate.SnapshotRow) (assignment.Row, *Error) {
	var holder assignment.Binding
	if err := frame.Unmarshal(found.Holder, &holder, frame.MaxFrame); err != nil {
		return assignment.Row{}, fail(ReasonRowMissing, "the row's holder does not decode")
	}
	if !holder.Valid() {
		// A kind this build does not know, or a binding missing a member,
		// is no holder admission can judge.
		return assignment.Row{}, fail(ReasonRowMissing, "the row's holder is not a valid binding")
	}
	return assignment.Row{Head: head, Holder: holder, PublicDigest: found.PublicDigest}, nil
}
