package clientapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"sync"
	"time"
)

// AttachOptions configure an [Attach].
type AttachOptions struct {
	// Backend supplies the channel facts and the authorization. Required.
	Backend AttachBackend
	// Now is the clock; nil means time.Now. The expiry of an unredeemed
	// ticket reads only this clock.
	Now func() time.Time
	// TTL is how long an unredeemed ticket holds its slot; zero means
	// [DefaultTicketTTL].
	TTL time.Duration
	// Rand supplies the token and the redemption ID; nil means crypto/rand.
	Rand io.Reader
	// Redeem receives the ticket of a redemption that passed every check,
	// before the acknowledgement is answered. It is the holder side's entry,
	// and it must not block for long. A non-nil error means that the holder
	// refused and started nothing: the ticket is dropped, its slot released,
	// and the peer is answered "forbidden". Nil accepts.
	Redeem func(ctx context.Context, t Ticket) error
}

// Attach is the issuer of attach tickets: it serves [OpAttachIssue] and
// [OpAttachOpen], and holds the reservations. Its methods are safe for
// concurrent use.
//
// A launch has one slot. The first owner device that asks reserves it, and
// another asker is "attach-busy" until the ticket is redeemed and drained,
// replaced by the same connection, released when its connection ends, or
// expired unredeemed. A ticket whose redemption started stays held by its
// redemption ID until [Attach.Drain]: an unknown outcome is not released by
// a timer.
type Attach struct {
	backend AttachBackend
	now     func() time.Time
	ttl     time.Duration
	rand    io.Reader
	redeem  func(context.Context, Ticket) error

	mu      sync.Mutex
	epoch   uint64                  // advanced by Revoke
	tickets map[string]*attachEntry // by redemption
	slots   map[string]string       // launch to redemption
	byConn  map[ConnHash]string     // the one unredeemed ticket of a connection
}

type attachEntry struct {
	t     Ticket
	spent bool
}

// NewAttach returns an issuer. It fails without a backend.
func NewAttach(opts AttachOptions) (*Attach, error) {
	if opts.Backend == nil {
		return nil, errors.New("clientapi: attach needs a backend")
	}
	a := &Attach{
		backend: opts.Backend, now: opts.Now, ttl: opts.TTL, rand: opts.Rand, redeem: opts.Redeem,
		tickets: map[string]*attachEntry{}, slots: map[string]string{}, byConn: map[ConnHash]string{},
	}
	if a.now == nil {
		a.now = time.Now
	}
	if a.ttl <= 0 {
		a.ttl = DefaultTicketTTL
	}
	if a.rand == nil {
		a.rand = rand.Reader
	}
	return a, nil
}

// Operations returns the two operation names, for a handler's capabilities.
func (a *Attach) Operations() []string { return []string{OpAttachIssue, OpAttachOpen} }

// Wrap returns a [ManagedHandler] that serves the attach operations with a
// and every other operation with h. The capabilities are h's: an attach
// operation is served only for a target whose capabilities list it, as any
// operation is.
func (a *Attach) Wrap(h ManagedHandler) ManagedHandler { return attachHandler{ManagedHandler: h, a: a} }

type attachHandler struct {
	ManagedHandler
	a *Attach
}

func (h attachHandler) HandleManaged(ctx context.Context, target, op string, params json.RawMessage) (any, *ErrorBody) {
	if op == OpAttachIssue || op == OpAttachOpen {
		return h.a.Handle(ctx, target, op, params)
	}
	return h.ManagedHandler.HandleManaged(ctx, target, op, params)
}

// Handle serves op, one of [OpAttachIssue] and [OpAttachOpen], for target. The
// context must carry the principal and the connection ID, as every call of a
// [ManagedServer] does. Any other op is "unsupported-operation".
func (a *Attach) Handle(ctx context.Context, target, op string, params json.RawMessage) (any, *ErrorBody) {
	p, ok := PrincipalFromContext(ctx)
	id, haveConn := ConnFromContext(ctx)
	if !ok || !haveConn || target == "" {
		return nil, attachForbidden()
	}
	switch op {
	case OpAttachIssue:
		return a.issue(ctx, p, id.Hash(), target, params)
	case OpAttachOpen:
		return a.open(ctx, p, id.Hash(), target, params)
	}
	return nil, &ErrorBody{Code: CodeUnsupportedOperation, Message: msgUnsupportedOperation}
}

// check runs the caller's side: the channel, the owner rule and the
// authorization. It is called without the lock; the epoch read before it
// lets the commit notice a Revoke that ran meanwhile.
func (a *Attach) check(ctx context.Context, p Principal, target, launch, mode string) (AttachChannel, uint64, bool) {
	a.mu.Lock()
	epoch := a.epoch
	a.mu.Unlock()
	if mode != ModeViewer {
		return AttachChannel{}, 0, false
	}
	ch, err := a.backend.Channel(ctx, p)
	if err != nil || !ch.valid() || !ch.Owner {
		return AttachChannel{}, 0, false
	}
	if a.backend.Authorize(ctx, ch, target, launch, mode) != nil {
		return AttachChannel{}, 0, false
	}
	return ch, epoch, true
}

func (a *Attach) issue(ctx context.Context, p Principal, conn ConnHash, target string, raw json.RawMessage) (any, *ErrorBody) {
	params, err := DecodeAttachIssue(raw)
	if err != nil {
		return nil, attachInvalid()
	}
	ch, epoch, ok := a.check(ctx, p, target, params.Launch, params.Mode)
	if !ok {
		return nil, attachForbidden()
	}
	var tokenBytes [32]byte
	var redemptionBytes [16]byte
	if _, err := io.ReadFull(a.rand, tokenBytes[:]); err != nil {
		return nil, &ErrorBody{Code: CodeInternal, Message: msgInternal}
	}
	if _, err := io.ReadFull(a.rand, redemptionBytes[:]); err != nil {
		return nil, &ErrorBody{Code: CodeInternal, Message: msgInternal}
	}
	token := base64.RawURLEncoding.EncodeToString(tokenBytes[:])
	now := a.now()
	t := Ticket{
		Redemption: hex.EncodeToString(redemptionBytes[:]), Principal: p,
		Device: ch.Device, Session: ch.Session, EnrollmentRev: ch.EnrollmentRev, PolicyRev: ch.PolicyRev,
		Target: target, Launch: params.Launch, Mode: params.Mode, Conn: conn,
		ExpiresAt: now.Add(a.ttl), TokenHash: sha256.Sum256([]byte(token)),
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.sweepLocked(now)
	if a.epoch != epoch {
		return nil, attachForbidden()
	}
	if held, ok := a.slots[t.Launch]; ok {
		if e := a.tickets[held]; e == nil || e.spent || e.t.Conn != conn {
			return nil, &ErrorBody{Code: CodeAttachBusy, Message: msgAttachBusy}
		}
		a.dropLocked(held)
	}
	if prev, ok := a.byConn[conn]; ok {
		a.dropLocked(prev)
	}
	a.tickets[t.Redemption] = &attachEntry{t: t}
	a.slots[t.Launch] = t.Redemption
	a.byConn[conn] = t.Redemption
	return issuedReply{
		AttachIssueResult: AttachIssueResult{V: AttachVersion, Redemption: t.Redemption, Token: token, ExpiresAt: t.ExpiresAt.UTC()},
		release:           func() { a.release(t.Redemption) },
	}, nil
}

// issuedReply is the result of a reservation. It marshals as the
// [AttachIssueResult] it embeds. A server that cannot deliver it (the
// principal or the capability changed, or the stream ended, while the call
// ran) calls withheld, so that a token its peer never saw does not hold the
// slot until the expiry.
type issuedReply struct {
	AttachIssueResult
	release func()
}

func (r issuedReply) withheld() { r.release() }

// openedReply is the result of a redemption that started: the ticket is
// spent and the holder was told. It marshals as the [AttachOpenResult] it
// embeds. A server releases it without the capability recheck that turns an
// ordinary result into "forbidden", as it does for [Admitted]: the effect has
// happened and is reported.
type openedReply struct{ AttachOpenResult }

func (openedReply) settled() {}

// replyWithholder is implemented by a result that must be told when the
// server does not deliver it.
type replyWithholder interface{ withheld() }

// replySettled is implemented by a result whose effect is already done.
type replySettled interface{ settled() }

// release drops the unredeemed ticket of redemption, if it is still
// unredeemed.
func (a *Attach) release(redemption string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if e := a.tickets[redemption]; e != nil && !e.spent {
		a.dropLocked(redemption)
	}
}

func (a *Attach) open(ctx context.Context, p Principal, conn ConnHash, target string, raw json.RawMessage) (any, *ErrorBody) {
	params, err := DecodeAttachOpen(raw)
	if err != nil {
		return nil, attachInvalid()
	}
	ch, epoch, ok := a.check(ctx, p, target, params.Launch, params.Mode)
	if !ok {
		return nil, attachForbidden()
	}
	tokenHash := sha256.Sum256([]byte(params.Token))

	a.mu.Lock()
	a.sweepLocked(a.now())
	e := a.tickets[params.Redemption]
	// Every mismatch is the same refusal and spends nothing, so a copied
	// ticket on another connection neither opens nor burns the original.
	if a.epoch != epoch || e == nil || e.spent ||
		subtle.ConstantTimeCompare(e.t.TokenHash[:], tokenHash[:]) != 1 ||
		e.t.Conn != conn || e.t.Principal != p || e.t.Device != ch.Device || e.t.Session != ch.Session ||
		e.t.EnrollmentRev != ch.EnrollmentRev || e.t.PolicyRev != ch.PolicyRev ||
		e.t.Target != target || e.t.Launch != params.Launch || e.t.Mode != params.Mode {
		a.mu.Unlock()
		return nil, attachForbidden()
	}
	e.spent = true
	delete(a.byConn, conn)
	t := e.t
	a.mu.Unlock()

	if a.redeem != nil {
		if a.redeem(ctx, t) != nil {
			a.Drain(t.Redemption)
			return nil, attachForbidden()
		}
	}
	return openedReply{AttachOpenResult{V: AttachVersion, Redemption: t.Redemption, Launch: t.Launch, Mode: t.Mode}}, nil
}

// sweepLocked drops every unredeemed ticket that has expired at now.
func (a *Attach) sweepLocked(now time.Time) {
	for r, e := range a.tickets {
		if !e.spent && !now.Before(e.t.ExpiresAt) {
			a.dropLocked(r)
		}
	}
}

// dropLocked removes the ticket and what indexes it.
func (a *Attach) dropLocked(redemption string) {
	e := a.tickets[redemption]
	if e == nil {
		return
	}
	delete(a.tickets, redemption)
	if a.slots[e.t.Launch] == redemption {
		delete(a.slots, e.t.Launch)
	}
	if a.byConn[e.t.Conn] == redemption {
		delete(a.byConn, e.t.Conn)
	}
}

// ConnClosed releases the unredeemed ticket of the connection id, if any. It
// is the body of [ManagedOptions].OnClose for the attach stream. A ticket
// whose redemption started stays held until [Attach.Drain].
func (a *Attach) ConnClosed(id ConnID) {
	conn := id.Hash()
	a.mu.Lock()
	defer a.mu.Unlock()
	if r, ok := a.byConn[conn]; ok {
		a.dropLocked(r)
	}
}

// Drain releases the slot held by redemption, once the holder reports that
// the viewer it opened is gone. It reports whether the redemption was held.
func (a *Attach) Drain(redemption string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, ok := a.tickets[redemption]
	a.dropLocked(redemption)
	return ok
}

// Revoke drops every unredeemed ticket for which match is true, frees their
// slots, and invalidates every issue or redemption that is in flight, which
// is then refused. It returns the number dropped and the redemptions that
// match but were already spent: those stay held for the caller to fence and
// [Attach.Drain].
func (a *Attach) Revoke(match func(Ticket) bool) (released int, held []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.epoch++
	for r, e := range a.tickets {
		if !match(e.t) {
			continue
		}
		if e.spent {
			held = append(held, r)
			continue
		}
		a.dropLocked(r)
		released++
	}
	slices.Sort(held)
	return released, held
}

// AttachIssue asks for a ticket for launch of target in mode. The stream
// must be the one the ticket will be redeemed on.
func (m *ManagedClient) AttachIssue(ctx context.Context, target, launch, mode string) (AttachIssueResult, error) {
	var r AttachIssueResult
	err := m.Call(ctx, target, OpAttachIssue, AttachIssueParams{V: AttachVersion, Launch: launch, Mode: mode}, &r)
	return r, err
}

// AttachOpen redeems a ticket that [ManagedClient.AttachIssue] returned on
// this stream.
func (m *ManagedClient) AttachOpen(ctx context.Context, target string, issued AttachIssueResult, launch, mode string) (AttachOpenResult, error) {
	var r AttachOpenResult
	err := m.Call(ctx, target, OpAttachOpen, AttachOpenParams{
		V: AttachVersion, Redemption: issued.Redemption, Token: issued.Token, Launch: launch, Mode: mode,
	}, &r)
	return r, err
}
