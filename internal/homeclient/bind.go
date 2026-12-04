package homeclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/homegate"
	"ataniq/internal/homegate/frame"
)

// BindRequest is a bind-launch the caller asks for. The home allocates the
// role epoch, the intent and the unit; the caller names what to bind.
type BindRequest struct {
	// RequestID is 32 lower-case hex digits: the caller's idempotency name.
	RequestID string
	Key       assignment.Key
	Head      assignment.Head
	// PublicDigest is the public digest of the head's row.
	PublicDigest string
	Role         string
	// Parent is the lead launch of a coordinator, nil for a lead.
	Parent *assignment.LaunchID
	// Decision is the seat-start object, or null.
	Decision      json.RawMessage
	ProfileDigest string
}

// bindArgs is a request turned into what the reply is checked against.
type bindArgs struct {
	req        BindRequest
	decision   *launchrec.Decision
	supersedes *launchrec.Supersedes
	regSeq     uint64
	regChain   string // "" when the registry holds no launch
	digest     string
}

func isHex32(s string) bool {
	if len(s) != 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !(s[i] >= '0' && s[i] <= '9' || s[i] >= 'a' && s[i] <= 'f') {
			return false
		}
	}
	return true
}

func rawJSON(v any) (homegate.Raw, error) {
	b, err := json.Marshal(v)
	return homegate.Raw(b), err
}

// parseDecision reads the seat-start object as the record carries it.
func parseDecision(raw json.RawMessage) (*launchrec.Decision, error) {
	if len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return nil, nil
	}
	var d launchrec.Decision
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil || dec.More() {
		return nil, ErrBadRequest
	}
	return &d, nil
}

// body builds the bind-launch body and the digest the record must carry.
func (a *bindArgs) body(bootID string) (homegate.BindLaunchBody, error) {
	req := a.req
	var b homegate.BindLaunchBody
	var err error
	b.RequestID, b.PublicDigest, b.Role, b.ProfileDigest, b.BootID = req.RequestID, req.PublicDigest, req.Role, req.ProfileDigest, bootID
	b.RegistryLaunchSeq = frame.Counter(a.regSeq)
	if b.Key, err = rawJSON(req.Key); err != nil {
		return b, err
	}
	if b.Head, err = rawJSON(req.Head); err != nil {
		return b, err
	}
	if req.Parent != nil {
		if b.Parent, err = rawJSON(launchrec.Parent{LaunchIntent: req.Parent.Intent, RoleEpoch: req.Parent.Epoch}); err != nil {
			return b, err
		}
	}
	b.Decision = homegate.Raw("null")
	if a.decision != nil {
		if b.Decision, err = rawJSON(a.decision); err != nil {
			return b, err
		}
	}
	// The unit is null: the home derives it (N1-02 option a).
	b.Unit = homegate.Raw("null")
	b.Supersedes = homegate.Raw("null")
	if a.supersedes != nil {
		if b.Supersedes, err = rawJSON(a.supersedes); err != nil {
			return b, err
		}
	}
	sent, err := frame.Marshal(b, frame.MaxFrame)
	if err != nil {
		return b, err
	}
	a.digest, err = launchrec.RequestDigest(sent)
	return b, err
}

// mismatch names the first member of the record that is not what was asked
// for, or returns "".
func (a *bindArgs) mismatch(r launchrec.Record, id homegate.Identity, bootID string) string {
	req := a.req
	switch {
	case r.RequestID != req.RequestID:
		return "request_id"
	case r.RequestDigest != a.digest:
		return "request_digest"
	case r.Key != req.Key:
		return "key"
	case r.Head != req.Head:
		return "head"
	case r.PublicDigest != req.PublicDigest:
		return "public_digest"
	case r.Role != req.Role:
		return "role"
	case (r.Parent == nil) != (req.Parent == nil) ||
		(r.Parent != nil && (r.Parent.LaunchIntent != req.Parent.Intent || r.Parent.RoleEpoch != req.Parent.Epoch)):
		return "parent"
	case (r.Decision == nil) != (a.decision == nil) || (r.Decision != nil && *r.Decision != *a.decision):
		return "decision"
	case r.ProfileDigest != req.ProfileDigest:
		return "profile_digest"
	case (r.Supersedes == nil) != (a.supersedes == nil) || (r.Supersedes != nil && *r.Supersedes != *a.supersedes):
		return "supersedes"
	case r.Holder.Authority != id.Authority || r.Holder.Incarnation != id.Incarnation || r.Holder.Store != id.Store:
		return "holder"
	case r.BootID != bootID:
		return "boot_id"
	case r.Sequence != a.regSeq+1:
		return "sequence"
	case a.regChain != "" && r.PreviousHash != a.regChain:
		return "previous_hash"
	}
	return ""
}

// Bind asks the home for a launch binding and checks what comes back. It sends
// nothing unless StartAllowed passes, and takes the one bind lane: a second
// Bind while an earlier bound record is not in the registry is refused
// launch-pending at once. supersedes is the registry's latest launch of the
// key's role; a pending one is refused predecessor-open with nothing sent.
//
// A request that times out, is superseded or loses its connection is sent
// again, with the same request id and body, on a new connection that is not
// caught up (a catch-up between the attempts would take the in-flight record
// for a never-sent one), after each of Config.RetryWaits; after the last,
// home-unreachable. A refusal of the home is returned as refused with its code
// and never retried here.
// With a [WithBindDeadline] command, a possibly delivered frame is only
// looked up by request ID on retry. An absent record leaves delivery uncertain.
//
// A valid record is returned only when it names the home session whose
// snapshot, witness view and activation the launch check judged: a retry that
// lands on a new session gets a record no check judged, which is refused
// session-replaced with nothing written and nothing pending (the next launch
// check catches it up as never-sent).
//
// A valid record is returned and kept as the pending record until the registry
// holds its sequence; Bind never writes its launch-begin, which is the caller's
// after recheck (b). The caller must write that launch-begin in both branches
// of its recheck, with the outcome when the start does not go on (N6 "One
// start"): until the registry holds it, every start is refused
// launch-pending and every catch-up stops before it. A record that came back
// after its start window is written here as a launch-begin with the outcome
// expired-unsent.
func (c *Client) Bind(ctx context.Context, req BindRequest) (launchrec.Verified, error) {
	if !isHex32(req.RequestID) || req.Role == "" {
		return launchrec.Verified{}, ErrBadRequest
	}
	decision, err := parseDecision(req.Decision)
	if err != nil {
		return launchrec.Verified{}, err
	}
	if e := c.acquire(ctx, true); e != nil {
		return launchrec.Verified{}, e
	}
	defer c.release(true)
	if err := c.StartAllowed(req.Key); err != nil {
		return launchrec.Verified{}, err
	}
	c.mu.Lock()
	judged := c.session // the session the passed launch check judged
	c.mu.Unlock()
	entries, err := c.loadEntries()
	if err != nil {
		return launchrec.Verified{}, registryRefusal(err)
	}
	a := &bindArgs{req: req, decision: decision}
	a.regSeq, a.regChain = lastOf(entries)
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		if e.v.Key != req.Key || e.v.Role != req.Role {
			continue
		}
		if e.outcome == "" {
			return launchrec.Verified{}, fail(ReasonPredecessorOpen, "the role's latest launch has no outcome")
		}
		a.supersedes = &launchrec.Supersedes{LaunchIntent: e.v.LaunchIntent, Outcome: e.outcome, RoleEpoch: e.v.RoleEpoch}
		break
	}
	body, err := a.body(c.cfg.BootID)
	if err != nil {
		return launchrec.Verified{}, ErrBadRequest
	}
	raw, e := c.send(ctx, body)
	if e != nil {
		if e.Reason == ReasonUnreachable || e.Reason == ReasonUnauthenticated {
			c.setFailed(e)
		}
		return launchrec.Verified{}, e
	}
	return c.accept(a, raw, judged)
}

// send sends the request, again after a lost connection, and returns the raw
// record.
func (c *Client) send(ctx context.Context, body homegate.BindLaunchBody) (homegate.Raw, *Error) {
	c.mu.Lock()
	conn := c.conn
	c.mu.Unlock()
	var write *bindWrite
	if limit, ok := ctx.Value(bindDeadlineKey{}).(bindDeadline); ok {
		write = &bindWrite{bindDeadline: limit}
	}
	for attempt := 0; ; {
		if write.expiredUnsent() {
			return nil, fail(ReasonBindDeadline, "the command expired before the bind was sent")
		}
		if conn == nil {
			var e *Error
			if conn, e = c.redial(ctx); e != nil {
				if write.expiredUnsent() {
					// Keep the failed home check independently of this
					// command's known-unsent delivery outcome.
					c.setFailed(e)
					return nil, fail(ReasonBindDeadline, "the command expired before the bind was sent")
				}
				if e.Reason == ReasonUnauthenticated {
					return nil, e
				}
			}
		}
		if conn != nil {
			raw, err := conn.bindOrLookup(ctx, body, write)
			if err == nil {
				return raw, nil
			}
			var ref *homegate.Refusal
			if errors.As(err, &ref) {
				return nil, refusedBy(ref)
			}
			if write != nil && !write.wrote && (errors.Is(err, ErrBindDeadline) || write.expiredUnsent()) {
				c.dropConn(conn)
				return nil, fail(ReasonBindDeadline, "the command expired before the bind was sent")
			}
			if ctx.Err() != nil {
				return nil, fail(ReasonUnreachable, "the bind-launch was cut short: %v", ctx.Err())
			}
			c.dropConn(conn)
			conn = nil
		}
		if attempt >= len(c.cfg.RetryWaits) {
			return nil, fail(ReasonUnreachable, "no answer to bind-launch after %d attempts", attempt+1)
		}
		t := time.NewTimer(c.cfg.RetryWaits[attempt])
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			return nil, fail(ReasonUnreachable, "the bind-launch was cut short: %v", ctx.Err())
		}
		attempt++
	}
}

// redial makes a new connection for a retry. It takes no catch-up. A new
// session means the launch check's findings no longer hold.
func (c *Client) redial(ctx context.Context) (*homeConn, *Error) {
	conn, sess, e := c.dialHandshake(ctx)
	if e != nil {
		return nil, e
	}
	c.mu.Lock()
	changed := !c.haveSess || c.session != sess
	c.conn, c.session, c.haveSess = conn, sess, true
	if changed {
		c.viewOK, c.viewWhy, c.caughtUp = false, "the home's session changed", false
		c.failed = fail(ReasonUnreachable, "the home's session changed: the launch check must run again")
	}
	c.mu.Unlock()
	return conn, nil
}

// accept checks the home's reply. judged is the home session the launch check
// judged before the send.
func (c *Client) accept(a *bindArgs, raw homegate.Raw, judged WitnessSession) (launchrec.Verified, error) {
	line := append(bytes.Clone(raw), '\n')
	now := c.cfg.Clock.BoottimeNS()
	v, err := launchrec.VerifyForStart(line, c.bindExpect(), now)
	if err != nil {
		if errors.Is(err, launchrec.ErrExpired) {
			return c.expired(a, line, now)
		}
		return launchrec.Verified{}, c.mismatched(a, "the record does not verify: "+reasonOf(err))
	}
	if m := a.mismatch(v.Record, c.cfg.Gate.Identity, c.cfg.BootID); m != "" {
		return launchrec.Verified{}, c.mismatched(a, "member "+m+" is not what was asked for")
	}
	sess := WitnessSession{SessionKeyID: v.Session.SessionKeyID, Fence: v.Session.Fence}
	c.mu.Lock()
	cur, have := c.session, c.haveSess
	ok := have && cur == sess && sess == judged
	if ok {
		c.pending = &pendingBind{v: v, seq: v.Sequence}
	}
	c.mu.Unlock()
	switch {
	case !have || cur != sess:
		return launchrec.Verified{}, fail(ReasonSessionReplaced, "the record names another home session than the current one")
	case !ok:
		return launchrec.Verified{}, fail(ReasonSessionReplaced, "the record names a home session no launch check judged")
	}
	return cloneVerified(v), nil
}

func (c *Client) bindExpect() launchrec.Expect {
	e := c.expect
	e.BootID = c.cfg.BootID
	return e
}

// mismatched raises the owner notice for a record unlike its request and
// returns the refusal. Nothing is written.
func (c *Client) mismatched(a *bindArgs, why string) *Error {
	key := a.req.Key
	detail := "request " + a.req.RequestID + ": " + why
	c.cfg.Notices.Raise(Disposition{Kind: DispositionBindingMismatch, Key: &key, Detail: bound(detail)})
	return fail(ReasonBindingMismatch, "%s", why)
}

// expired handles a record that came back after its start window (C31): it
// is the one case where this package writes the launch-begin of a bind, with
// the outcome expired-unsent, and refuses; the next bind supersedes it.
func (c *Client) expired(a *bindArgs, line []byte, now uint64) (launchrec.Verified, error) {
	v, err := launchrec.VerifyForStop(line, c.bindExpect())
	if err != nil {
		return launchrec.Verified{}, c.mismatched(a, "the record does not verify: "+reasonOf(err))
	}
	if v.IssuedBoottimeNS > now {
		return launchrec.Verified{}, c.mismatched(a, "the record was issued after now")
	}
	if m := a.mismatch(v.Record, c.cfg.Gate.Identity, c.cfg.BootID); m != "" {
		return launchrec.Verified{}, c.mismatched(a, "member "+m+" is not what was asked for")
	}
	if err := c.cfg.Registry.BeginLaunchBound(v.Line); err != nil {
		return launchrec.Verified{}, fail(ReasonRegistryWrite, "launch-begin of sequence %d was not written", v.Sequence)
	}
	err = c.cfg.Registry.RecordOutcome(Outcome{Key: v.Key, Role: v.Role, Launch: v.LaunchID, Outcome: "expired-unsent"})
	if err != nil {
		return launchrec.Verified{}, fail(ReasonRegistryWrite, "the outcome of sequence %d was not written", v.Sequence)
	}
	return launchrec.Verified{}, fail(ReasonExpiredUnsent, "the record came back after its start window")
}

// StillValid is the lifecycle's check just before the launcher: the record's
// start window is open on the clock, and the client has not seen another home
// session since the bind (a binding issued just before a yield cannot start
// once the daemon has seen the new session, C26).
func (c *Client) StillValid(v launchrec.Verified) error {
	c.mu.Lock()
	cur, have := c.session, c.haveSess
	c.mu.Unlock()
	if have && cur != (WitnessSession{SessionKeyID: v.Session.SessionKeyID, Fence: v.Session.Fence}) {
		return fail(ReasonSessionReplaced, "the home's session changed since the bind")
	}
	if c.cfg.Clock.BoottimeNS() > v.NotAfterBoottimeNS {
		return fail(ReasonExpired, "the record's start window is over")
	}
	return nil
}
