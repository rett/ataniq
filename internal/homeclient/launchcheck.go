package homeclient

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/homegate"
	"ataniq/internal/homegate/frame"
)

// dialHandshake dials the home, checks its user id before a byte is written to
// the connection, and runs the handshake. It touches no state of the client.
func (c *Client) dialHandshake(ctx context.Context) (*homeConn, WitnessSession, *Error) {
	dial := c.cfg.Dial
	if dial == nil {
		dial = DialHome
	}
	nc, err := dial(ctx)
	if err != nil {
		return nil, WitnessSession{}, fail(ReasonUnreachable, "dial: %v", err)
	}
	peer, err := c.cfg.Peers.Read(nc)
	if err != nil {
		nc.Close()
		return nil, WitnessSession{}, fail(ReasonUnauthenticated, "the home's credentials are unreadable")
	}
	uid := peer.UID()
	peer.Close()
	if uid != c.cfg.HomeUID {
		nc.Close()
		return nil, WitnessSession{}, fail(ReasonUnauthenticated, "the socket's peer is not the home's user")
	}
	transport := &bindTransport{Conn: nc}
	conn, err := c.gate.Handshake(ctx, transport)
	if err != nil {
		if errors.Is(err, homegate.ErrUnauthenticated) {
			return nil, WitnessSession{}, fail(ReasonUnauthenticated, "the handshake did not verify")
		}
		return nil, WitnessSession{}, fail(ReasonUnreachable, "the handshake failed: %v", err)
	}
	rd := conn.Ready()
	return &homeConn{conn, transport}, WitnessSession{SessionKeyID: rd.SessionKeyID, Fence: uint64(rd.Fence)}, nil
}

// setFailed records the reason the last attempt did not get through, and
// returns it.
func (c *Client) setFailed(e *Error) *Error {
	c.mu.Lock()
	c.failed = e
	c.mu.Unlock()
	return e
}

// dropConn closes conn and forgets it if it is the current one.
func (c *Client) dropConn(conn *homeConn) {
	conn.Close()
	c.mu.Lock()
	if c.conn == conn {
		c.conn = nil
	}
	c.mu.Unlock()
}

// LaunchCheck is the launch check, one attempt (the retry loop is the
// composition's): the pins, the dial, the home's user id, the handshake, a
// snapshot with a fresh nonce, the witness view, the catch-up of launch
// records whatever the view's age, and the activation digest. It holds the
// bind lane, so a catch-up never interleaves with a bind. It passes when every
// step passed with no registry-ahead; the connection then stays open for Bind
// and Refresh, and when it ends the check fails again, home-unreachable, until
// the next call.
func (c *Client) LaunchCheck(ctx context.Context) error {
	if e := c.acquire(ctx, false); e != nil {
		return e
	}
	defer c.release(false)
	c.mu.Lock()
	serving, closed := c.serving, c.closed
	old := c.conn
	c.conn = nil
	c.mu.Unlock()
	if old != nil {
		old.Close()
	}
	switch {
	case closed:
		return fail(ReasonUnreachable, "the client is closed")
	case !serving:
		return fail(ReasonServeCheck, "the serve check has not passed")
	case c.gate == nil:
		return c.setFailed(fail(ReasonPinIncomplete, "the home has not made its launch log yet"))
	}
	conn, sess, e := c.dialHandshake(ctx)
	if e != nil {
		return c.setFailed(e)
	}
	c.mu.Lock()
	c.conn, c.session, c.haveSess = conn, sess, true
	c.failed, c.ahead, c.caughtUp, c.snap, c.viewOK = nil, false, false, nil, false
	c.mu.Unlock()
	return c.check(ctx, conn, sess)
}

// Refresh repeats the snapshot, the catch-up and the activation check (steps 5
// to 7) on the open connection. The composition calls it when the home's watch
// reports a change.
func (c *Client) Refresh(ctx context.Context) error {
	if e := c.acquire(ctx, false); e != nil {
		return e
	}
	defer c.release(false)
	c.mu.Lock()
	conn, sess := c.conn, c.session
	c.mu.Unlock()
	if conn == nil || ended(conn) {
		return c.setFailed(fail(ReasonUnreachable, "there is no open connection to the home"))
	}
	return c.check(ctx, conn, sess)
}

// check runs steps 5 to 7 of the launch check on conn, whose ready named sess.
func (c *Client) check(ctx context.Context, conn *homeConn, sess WitnessSession) error {
	snap, e := c.snapshot(ctx, conn, sess)
	if e != nil {
		return c.setFailed(e)
	}
	if e := c.catchUp(ctx, conn, snap.LaunchLog); e != nil {
		if e.Reason == ReasonRegistryAhead {
			return e
		}
		return c.setFailed(e)
	}
	now := c.cfg.Clock.BoottimeNS()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failed, c.aheadRaised = nil, ""
	if e := c.activationLocked(); e != nil {
		return e
	}
	if e := c.witnessLocked(now); e != nil {
		return e
	}
	if !c.caughtUp {
		return fail(ReasonRegistryBehind, "the launch log holds records above a bound launch the registry lacks")
	}
	return nil
}

// snapshot takes a snapshot with a fresh nonce and judges its witness view.
func (c *Client) snapshot(ctx context.Context, conn *homeConn, sess WitnessSession) (homegate.SnapshotBody, *Error) {
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return homegate.SnapshotBody{}, fail(ReasonUnreachable, "no random nonce")
	}
	body, err := conn.Snapshot(ctx, homegate.Raw(`"all"`), hex.EncodeToString(nonce[:]))
	if err != nil {
		var ref *homegate.Refusal
		if errors.As(err, &ref) {
			return homegate.SnapshotBody{}, refusedBy(ref)
		}
		c.dropConn(conn)
		return homegate.SnapshotBody{}, fail(ReasonUnreachable, "the snapshot failed: %v", err)
	}
	ok, why := c.judgeView(conn, sess, body.Witness, nonce[:])
	c.mu.Lock()
	s := body
	// The snapshot is published not caught up: until the catch-up has
	// compared its head with the registry's, a start or a live read is
	// refused registry-behind rather than judged against a head no one
	// checked.
	c.snap, c.caughtUp = &s, false
	c.viewOK, c.viewWhy = ok, why
	c.viewSentNS = uint64(body.Witness.SentBoottimeNS)
	c.mu.Unlock()
	return body, nil
}

// judgeView checks a witness view's receipt, session and boot; its age is
// judged at every start, against the clock.
func (c *Client) judgeView(conn *homeConn, sess WitnessSession, view homegate.WitnessView, nonce []byte) (bool, string) {
	if view.BootID != c.cfg.BootID {
		return false, "the view is from another boot"
	}
	if c.cfg.Witness == nil {
		return false, "there is no witness verifier"
	}
	var challenge *[32]byte
	if view.NonceBound {
		ch := conn.Transcript().Challenge(nonce)
		challenge = &ch
	}
	got, err := c.cfg.Witness.Verify(view, challenge)
	if err != nil {
		if c.cfg.WitnessKeyID != "" {
			return false, "the receipt does not verify under the pinned witness key " + c.cfg.WitnessKeyID
		}
		return false, "the receipt does not verify under the pinned witness key"
	}
	if got != sess {
		return false, "the receipt names another witness session than the home's ready"
	}
	return true, ""
}

// evidenceAhead records the registry-ahead evidence and raises its owner
// notice. Nothing is written to the registry.
func (c *Client) evidenceAhead(r, h uint64, why string) *Error {
	c.mu.Lock()
	e, tell := c.aheadLocked(r, h, why)
	c.mu.Unlock()
	if tell {
		c.raiseAhead(e)
	}
	return e
}

// whyForked is the evidence of two chain hashes at one sequence. The catch-up
// and a live read both use it: the owner is told once of one text.
const whyForked = "the chain hash at the head differs"

// aheadLocked records the registry-ahead evidence and returns its refusal, and
// whether the owner has not been told of it yet: then the caller calls
// raiseAhead once it has released c.mu. The state refuses every start until
// the next launch check on a new connection; a Refresh does not clear it.
func (c *Client) aheadLocked(r, h uint64, why string) (e *Error, tell bool) {
	note := bound("the registry holds launch " + itoa(r) + " but the home's log head is " + itoa(h) + ": " + why)
	tell = c.aheadRaised != note
	c.ahead, c.aheadNote, c.caughtUp, c.aheadRaised = true, note, false, note
	return &Error{Reason: ReasonRegistryAhead, Detail: note}, tell
}

// raiseAhead raises the owner notice of e. c.mu is not held.
func (c *Client) raiseAhead(e *Error) {
	c.cfg.Notices.Raise(Disposition{Kind: DispositionRegistryAhead, Detail: e.Detail})
}

// catchUp compares the registry's last launch with the home's head and, when
// the registry is behind, fetches, verifies and writes every record above it.
// It runs whatever the view's age or the activation.
//
// The evidence of a record is written before its launch-begin: the
// registry-behind inhibitions of every key of the gap first, then, record by
// record, the unit-without-record inhibition before the launch-begin. So a
// write that fails part way leaves every record already written judged and
// its key inhibited. A record found unused owes its abandoned outcome, which
// can only follow its launch-begin: the client keeps it owed until written and
// settles it at the next catch-up, re-asking the inspector and the launcher.
//
// The registry refuses the launch-begin of a role's launch while the role's
// previous launch is pending. So a record whose supersedes names a launch the
// registry holds as pending, from before the catch-up or written by it, gets
// that launch's outcome written from its supersedes first (the outcome-only
// rollback, N1 section 1.4), then its own launch-begin.
func (c *Client) catchUp(ctx context.Context, conn *homeConn, head homegate.LaunchHead) *Error {
	c.mu.Lock()
	for i := range c.owed {
		c.owed[i].fresh = false // judged by an earlier attempt: ask again
	}
	c.mu.Unlock()
	entries, err := c.loadEntries()
	if err != nil {
		return registryRefusal(err)
	}
	r, chain := lastOf(entries)
	h := uint64(head.Sequence)
	c.mu.Lock()
	pend := c.pending
	if pend != nil && !c.pendingHeldLocked(entries) {
		pend = nil
	}
	c.mu.Unlock()
	switch {
	case r > h:
		return c.evidenceAhead(r, h, "the registry is above the head")
	case r == h && r > 0 && chain != head.ChainHash:
		return c.evidenceAhead(r, h, whyForked)
	case r == h:
		if e := c.settle(ctx); e != nil {
			return e
		}
		c.setCaughtUp(true)
		return nil
	}
	if pend != nil {
		// The pending record is the registry's next: its launch-begin is the
		// caller's, after the caller's recheck. Catch-up stops before it.
		if h == pend.seq && launchrec.ChainHash(pend.v.Line) != head.ChainHash {
			return c.evidenceAhead(r, h, "the home's record at the head is not the bound one")
		}
		if e := c.settle(ctx); e != nil {
			return e
		}
		c.setCaughtUp(h <= pend.seq)
		return nil
	}

	fetched, e := c.fetch(ctx, conn, entries, h, head.ChainHash)
	if e != nil {
		if e.Reason == ReasonRegistryAhead {
			return c.evidenceAhead(r, h, e.Detail)
		}
		return e
	}
	inh, inhErr := c.cfg.Registry.Inhibitions()
	if inhErr != nil {
		inh = nil // write every inhibition again rather than miss one
	}
	if h-r >= 2 {
		if e := c.inhibitBehind(fetched, r, h, inh); e != nil {
			return e
		}
	}
	closed := closedInLog(fetched)
	known := append([]entry(nil), entries...) // the registry's launches as written so far
	for _, v := range fetched {
		used := false
		if !closed[v.Sequence] {
			if used = c.used(ctx, v); used {
				if e := c.inhibitUnit(v, inh); e != nil {
					return e
				}
			}
		}
		if e := c.recoverPredecessor(known, v); e != nil {
			return e
		}
		if err := c.cfg.Registry.BeginLaunchBound(v.Line); err != nil {
			return fail(ReasonRegistryWrite, "launch-begin of sequence %d was not written", v.Sequence)
		}
		known = append(known, entry{v: v})
		if !closed[v.Sequence] && !used {
			c.mu.Lock()
			c.owed = append(c.owed, owedOutcome{v: v, fresh: true})
			c.mu.Unlock()
		}
	}
	if e := c.settle(ctx); e != nil {
		return e
	}
	c.setCaughtUp(true)
	return nil
}

// owedOutcome is a caught-up record found unused whose abandoned outcome is not
// written yet. fresh is true while the judgement is from this attempt.
type owedOutcome struct {
	v     launchrec.Verified
	fresh bool
}

// closedInLog names the fetched records a later fetched record supersedes:
// the rollback writes their outcome from the log, so they are not judged.
func closedInLog(fetched []launchrec.Verified) map[uint64]bool {
	closed := map[uint64]bool{}
	for i, v := range fetched {
		sup := v.Record.Supersedes
		if sup == nil {
			continue
		}
		id := assignment.LaunchID{Epoch: sup.RoleEpoch, Intent: sup.LaunchIntent}
		for j := 0; j < i; j++ {
			if sameLaunch(fetched[j], v.Key, v.Role, id) {
				closed[fetched[j].Sequence] = true
			}
		}
	}
	return closed
}

// settle runs the outcome-only rollback over the whole registry and writes the
// owed outcomes. It runs at every catch-up, so a write that failed before is
// done at the next.
func (c *Client) settle(ctx context.Context) *Error {
	if e := c.rollback(); e != nil {
		return e
	}
	return c.settleOwed(ctx)
}

func (c *Client) setCaughtUp(v bool) {
	c.mu.Lock()
	c.caughtUp = v
	c.mu.Unlock()
}

// fetch pages through lookup-launch for every record above the registry's
// last, up to the snapshot's head h. Each record is verified as a stop would,
// must chain from the previous, and the chain must end at the snapshot's and
// the reply's hash. A failure of any is registry-ahead evidence (the detail
// names the member). Nothing is written here.
func (c *Client) fetch(ctx context.Context, conn *homeConn, held []entry, h uint64, hHash string) ([]launchrec.Verified, *Error) {
	last, prev := lastOf(held)
	var out []launchrec.Verified
	pageSize := frame.Counter(homegate.MaxLookupLimit)
	for last < h {
		since, limit := frame.Counter(last), pageSize
		page, err := conn.LookupLaunch(ctx, homegate.LookupLaunchRequest{Since: &since, Limit: &limit})
		if err != nil {
			var ref *homegate.Refusal
			if errors.As(err, &ref) {
				if ref.Code == homegate.CodeTooLarge && pageSize > 1 {
					// A page of 64 signed records can exceed a frame: ask for less.
					pageSize /= 2
					continue
				}
				return nil, refusedBy(ref)
			}
			c.dropConn(conn)
			return nil, fail(ReasonUnreachable, "lookup-launch failed: %v", err)
		}
		progressed := false
		for _, raw := range page.Records {
			line := append(bytes.Clone(raw), '\n')
			v, err := c.verifyLine(line)
			if err != nil {
				return nil, fail(ReasonRegistryAhead, "a record of the home does not verify: %s", reasonOf(err))
			}
			if v.Sequence != last+1 {
				return nil, fail(ReasonRegistryAhead, "a record of the home is not the next sequence")
			}
			if last > 0 && v.PreviousHash != prev {
				return nil, fail(ReasonRegistryAhead, "a record of the home does not chain from the registry's last line")
			}
			out = append(out, v)
			last, prev, progressed = v.Sequence, launchrec.ChainHash(line), true
			if last == h {
				if prev != hHash {
					return nil, fail(ReasonRegistryAhead, "the chain hash at the snapshot's head differs")
				}
				break
			}
		}
		if !progressed {
			return nil, fail(ReasonUnreachable, "the home returned no record above %d though its head is %d", last, h)
		}
		if uint64(page.Head.Sequence) == last && prev != page.Head.ChainHash {
			return nil, fail(ReasonRegistryAhead, "the chain hash of the reply's head differs")
		}
	}
	return out, nil
}

// rollback is the outcome-only rollback (N1 section 1.4): a binding whose
// supersedes names a launch the registry holds as pending gets that outcome
// written from the log, marked recovered-from-log. It runs over the whole
// registry, not only over what was fetched.
func (c *Client) rollback() *Error {
	entries, err := c.loadEntries()
	if err != nil {
		return registryRefusal(err)
	}
	for i, e := range entries {
		sup := e.v.Record.Supersedes
		if sup == nil {
			continue
		}
		id := assignment.LaunchID{Epoch: sup.RoleEpoch, Intent: sup.LaunchIntent}
		for j := 0; j < i; j++ {
			p := entries[j]
			if !sameLaunch(p.v, e.v.Key, e.v.Role, id) {
				continue
			}
			if p.outcome == "" {
				if werr := c.recoverOutcome(p.v, e.v); werr != nil {
					return werr
				}
				entries[j].outcome = sup.Outcome
			}
			break
		}
	}
	return nil
}

// recoverPredecessor is the outcome-only rollback for the record v before its
// launch-begin: when v's supersedes names a launch of known that has no
// outcome, that outcome is written from v first, so that the registry, which
// refuses a successor while the role's launch is pending, takes v. known is
// the registry's launches as far as written; the outcome is noted in it.
func (c *Client) recoverPredecessor(known []entry, v launchrec.Verified) *Error {
	sup := v.Record.Supersedes
	if sup == nil {
		return nil
	}
	id := assignment.LaunchID{Epoch: sup.RoleEpoch, Intent: sup.LaunchIntent}
	for j := len(known) - 1; j >= 0; j-- {
		if !sameLaunch(known[j].v, v.Key, v.Role, id) {
			continue
		}
		if known[j].outcome == "" {
			if e := c.recoverOutcome(known[j].v, v); e != nil {
				return e
			}
			known[j].outcome = sup.Outcome
		}
		return nil
	}
	return nil
}

// recoverOutcome writes the outcome of the launch p as the later record succ
// names it in its supersedes, marked recovered-from-log, and raises the
// owner notice.
func (c *Client) recoverOutcome(p, succ launchrec.Verified) *Error {
	sup := succ.Record.Supersedes
	id := assignment.LaunchID{Epoch: sup.RoleEpoch, Intent: sup.LaunchIntent}
	err := c.cfg.Registry.RecordOutcome(Outcome{Key: p.Key, Role: p.Role, Launch: id,
		Outcome: sup.Outcome, RecoveredFromLog: true})
	if err != nil {
		return fail(ReasonRegistryWrite, "the recovered outcome of sequence %d was not written", p.Sequence)
	}
	key, lid := p.Key, id
	c.cfg.Notices.Raise(Disposition{Kind: DispositionOutcomeRecovered, Key: &key, Launch: &lid,
		Detail: "the outcome of sequence " + itoa(p.Sequence) + " came from the record of sequence " + itoa(succ.Sequence)})
	return nil
}

// settleOwed writes the outcome each owed record still lacks. A record the
// registry closed meanwhile (the rollback) owes nothing more. One judged by an
// earlier attempt is judged again: a unit that exists now, or a name the
// launcher consumed, makes it C7 (inhibited, the launch-begin kept); else the
// unit was never made (C6) and the launch is closed as abandoned, never-sent.
func (c *Client) settleOwed(ctx context.Context) *Error {
	c.mu.Lock()
	owed := append([]owedOutcome(nil), c.owed...)
	c.mu.Unlock()
	if len(owed) == 0 {
		return nil
	}
	entries, err := c.loadEntries()
	if err != nil {
		return registryRefusal(err)
	}
	var inh []Inhibition
	for _, o := range owed {
		v := o.v
		open := false
		for _, e := range entries {
			if sameLaunch(e.v, v.Key, v.Role, v.LaunchID) {
				open = e.outcome == ""
				break
			}
		}
		if open && !o.fresh && c.used(ctx, v) {
			if inh == nil {
				if inh, err = c.cfg.Registry.Inhibitions(); err != nil {
					inh = nil
				}
			}
			if e := c.inhibitUnit(v, inh); e != nil {
				return e
			}
			open = false
		}
		if open {
			err := c.cfg.Registry.RecordOutcome(Outcome{Key: v.Key, Role: v.Role, Launch: v.LaunchID,
				Outcome: "abandoned", Reason: "never-sent"})
			if err != nil {
				return fail(ReasonRegistryWrite, "the outcome of sequence %d was not written", v.Sequence)
			}
		}
		c.mu.Lock()
		for i := range c.owed {
			if c.owed[i].v.Sequence == v.Sequence {
				c.owed = append(c.owed[:i], c.owed[i+1:]...)
				break
			}
		}
		c.mu.Unlock()
	}
	return nil
}

// inhibitUnit inhibits starts of the key of a record whose unit may have been
// made without a registry record (C7) and tells the owner, unless the registry
// already holds that inhibition.
func (c *Client) inhibitUnit(v launchrec.Verified, held []Inhibition) *Error {
	key, id := v.Key, v.LaunchID
	in := Inhibition{Key: key, Reason: InhibitUnitWithoutRecord, Launch: &id,
		Detail: "sequence " + itoa(v.Sequence) + ": a unit or a consumed name without a registry record"}
	if hasInhibition(held, in) {
		return nil
	}
	if err := c.cfg.Registry.Inhibit(in); err != nil {
		return fail(ReasonRegistryWrite, "the inhibition of sequence %d was not written", v.Sequence)
	}
	c.cfg.Notices.Raise(Disposition{Kind: DispositionUnitWithoutRecord, Key: &key, Launch: &id, Detail: in.Detail})
	return nil
}

// hasInhibition says whether held has an inhibition of in's key, reason and
// launch.
func hasInhibition(held []Inhibition, in Inhibition) bool {
	for _, h := range held {
		if h.Key != in.Key || h.Reason != in.Reason || (h.Launch == nil) != (in.Launch == nil) {
			continue
		}
		if h.Launch == nil || *h.Launch == *in.Launch {
			return true
		}
	}
	return false
}

// used says whether the launch's units may have been made.
func (c *Client) used(ctx context.Context, v launchrec.Verified) bool {
	if c.cfg.Units == nil || c.cfg.Consumed == nil {
		return true
	}
	for _, name := range []string{v.HolderUnit, v.WorkloadUnit} {
		if present, err := c.cfg.Units.Present(ctx, v.Line, name); err != nil || present {
			return true
		}
	}
	consumed, err := c.cfg.Consumed.Consumed(ctx, v.HolderUnit)
	return err != nil || consumed
}

// inhibitBehind inhibits starts of every key of the fetched records and raises
// the one registry-behind notice (C9), before any of them is written. A key
// the registry already holds inhibited registry-behind is not inhibited again;
// the notice is raised when an inhibition was written. A gap of one is the
// crash window of C6 and inhibits nothing.
func (c *Client) inhibitBehind(fetched []launchrec.Verified, r, h uint64, held []Inhibition) *Error {
	detail := "the registry held launch " + itoa(r) + " and the home's log head is " + itoa(h)
	seen := map[assignment.Key]bool{}
	wrote := false
	for _, v := range fetched {
		if seen[v.Key] {
			continue
		}
		seen[v.Key] = true
		in := Inhibition{Key: v.Key, Reason: InhibitRegistryBehind, Detail: detail}
		if hasInhibition(held, in) {
			continue
		}
		if err := c.cfg.Registry.Inhibit(in); err != nil {
			return fail(ReasonRegistryWrite, "the inhibition of a key was not written")
		}
		wrote = true
	}
	if wrote {
		c.cfg.Notices.Raise(Disposition{Kind: DispositionRegistryBehind, Detail: detail})
	}
	return nil
}
