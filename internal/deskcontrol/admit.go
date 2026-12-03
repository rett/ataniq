package deskcontrol

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"ataniq/internal/clientapi"
)

// The refusals of [Desk.Admit], and the errors of a config without its
// admission parts.
var (
	// ErrAlreadyAdmitted answers an admission request whose command ID this
	// process admitted for the principal before, with the same binding. The
	// earlier [Admission] comes with it.
	ErrAlreadyAdmitted = errors.New("deskcontrol: the command was already admitted")
	// ErrCommandConflict: the command ID was admitted before with another
	// binding (target, launch, operation, payload digest or window epoch).
	ErrCommandConflict = errors.New("deskcontrol: the command ID was admitted with another binding")
	// ErrNoHomeSession: start, send and interrupt need a home session at
	// admission, and the home has none (it is down or not ready).
	ErrNoHomeSession = errors.New("deskcontrol: the home has no session")
	// ErrJournal: the admission could not be recorded, so nothing was
	// admitted. It wraps the error of the [AdmissionLog], so that errors.Is
	// still finds that log's own sentinels.
	ErrJournal       = errors.New("deskcontrol: the admission could not be recorded")
	errNilHome       = errors.New("deskcontrol: Config.Home is required")
	errNilAdmissions = errors.New("deskcontrol: Config.Admissions is required")
)

// Session is the home session as the daemon names it (the key ID and the
// fence of the home gate's ready frame, in the daemon's one string form). The
// package holds it as an opaque value and compares it for equality. The empty
// Session means no session: the home is down or not ready.
type Session string

// HomeView is what the daemon knows of the home right now.
type HomeView struct {
	// Session is the home's current session, or empty.
	Session Session
	// ViewFresh says that the witness view is no older than the limit F.
	ViewFresh bool
}

// Home answers from the daemon's cached state of the home. It is called with
// the package's lock held: it must never call the home (a desk operation
// causes no home read) and never call back into the [Desk].
type Home interface {
	Current() HomeView
}

// Turn is the turn state of a lead at admission, as the daemon's per-launch
// turn sequence has it: how many turns completed and whether one is running.
type Turn struct {
	Completed  uint64
	InProgress bool
}

// AdmittedRecord is what the [AdmissionLog] gets for one control admission:
// the `admitted` record of the control journal. It holds the connection by
// its hash, and no text, no short code and no nonce.
type AdmittedRecord struct {
	// AdmissionID is the admission's ID, 32 lower-case hexadecimal digits.
	AdmissionID string
	// Seq is the admission's place among the events of the [Desk]: the same
	// counter, so that a journal orders the record among them.
	Seq       uint64
	CommandID string
	Principal Principal
	// ConnHash is [HashConn] of the control connection. The ID itself never
	// leaves the daemon.
	ConnHash string
	// Epoch is the window epoch the operation was admitted under.
	Epoch  uint64
	Target Target
	// Launch is the full launch ID the console named and the directory
	// showed, whole.
	Launch        LaunchID
	Op            Op
	PayloadDigest string
	// ExpectedTurn is set for a send and nil for every other operation.
	ExpectedTurn *Turn
	// BoundSession is the home session at admission, empty for a stop that
	// the home being down did not refuse.
	BoundSession Session
	At           time.Time
}

// AdmissionLog appends one `admitted` record durably (written and synced)
// before it returns nil. It is called with the package's lock held and must
// not call back into the [Desk]. The package defines no encoding and does no
// file I/O: an adapter over the control journal implements it.
type AdmissionLog interface {
	AppendAdmitted(AdmittedRecord) error
}

// AdmitRequest is what a control operation asks admission for.
type AdmitRequest struct {
	// CommandID is the console's stable ID of the command: 1 to 64 bytes in
	// 0x21 to 0x7e except the quote and the backslash, so that it is also a
	// valid [clientapi.Admitted] command ID and one that the control journal
	// can encode.
	CommandID string
	// Epoch is the window epoch the console's operation names; not zero.
	Epoch uint64
	// Ref is the target at the full launch ID the console read.
	Ref TargetRef
	Op  Op
	// PayloadDigest is the digest of the operation's payload: 64 lower-case
	// hexadecimal digits.
	PayloadDigest string
	// ExpectedTurn is required for a send and absent for the other
	// operations.
	ExpectedTurn *Turn
}

// journalSafe reports whether s is 1 to limit bytes of printable ASCII (0x21 to
// 0x7e) without a quote or a backslash: what the control journal can encode
// as an identifier. The package does not import the journal, so the rule is
// written here, and a test through the journal's own encoder holds the two
// together. A value that fails it is refused as a malformed request before
// admission, because the journal would refuse it after.
func journalSafe(s string, limit int) bool {
	if len(s) < 1 || len(s) > limit {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 0x21 || c > 0x7e || c == '"' || c == '\\' {
			return false
		}
	}
	return true
}

func validCommandID(s string) bool { return journalSafe(s, 64) }

// validPrincipal reports whether p can be written to the journal: both of its
// parts are identifiers of the journal's grammar.
func validPrincipal(p Principal) bool {
	return journalSafe(p.Issuer, maxIDLen) && journalSafe(p.ClientID, maxIDLen)
}

func validDigest(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func (r AdmitRequest) valid() bool {
	if !validCommandID(r.CommandID) || r.Epoch == 0 || !validDigest(r.PayloadDigest) ||
		!validTarget(r.Ref.Target) || !validLaunch(r.Ref.Launch, r.Op == OpStart) ||
		!slices.Contains(opOrder, r.Op) {
		return false
	}
	return (r.ExpectedTurn != nil) == (r.Op == OpSend)
}

// binding is what a command ID is bound to, besides the principal.
type binding struct {
	ref    TargetRef
	op     Op
	digest string
	epoch  uint64
}

func (r AdmitRequest) binding() binding {
	return binding{ref: r.Ref, op: r.Op, digest: r.PayloadDigest, epoch: r.Epoch}
}

// Admission is what the caller holds of an admitted operation: the record
// that was appended and the authorization under the window epoch. Pass
// Authorization to [Desk.Effected] and [Desk.StartRebind].
type Admission struct {
	Record AdmittedRecord
	Authorization
}

// Receipt builds the reply to an admitted command: the command ID, the
// admission ID and the receipt r. The managed server releases it as a receipt
// without rechecking capabilities.
func (a Admission) Receipt(r any) clientapi.Admitted {
	return clientapi.Admitted{CommandID: a.Record.CommandID, Admission: a.Record.AdmissionID, Receipt: r}
}

func (a Admission) clone() Admission {
	if t := a.Record.ExpectedTurn; t != nil {
		c := *t
		a.Record.ExpectedTurn = &c
	}
	return a
}

// commandEntry is an admitted command ID and what it was bound to.
type commandEntry struct {
	bind binding
	adm  Admission
}

// commands is the bounded memory of the command IDs admitted for one
// principal. Past its bound the oldest ID is forgotten; the durable lookup of
// an ID after that, or after a restart, is the journal's.
type commands struct {
	byID  map[string]commandEntry
	order []string
}

func (c *commands) get(id string) (commandEntry, bool) {
	e, ok := c.byID[id]
	return e, ok
}

func (c *commands) put(id string, e commandEntry, limit int) {
	if c.byID == nil {
		c.byID = map[string]commandEntry{}
	}
	for len(c.order) >= limit {
		delete(c.byID, c.order[0])
		c.order = c.order[1:]
	}
	c.byID[id] = e
	c.order = append(c.order, id)
}

// Admit is control admission: the one place a control operation becomes
// admitted. It runs under the control mutex, after the deadlines are checked,
// and the first check that fails refuses, with nothing written or spent:
//
//  1. the request is well formed, and the principal and every identifier of it
//     are within what the control journal can encode ([ErrBadRequest]);
//  2. the command ID was admitted before for the principal: with the same
//     binding (principal, target, launch, operation, payload digest and
//     window epoch) it returns the earlier [Admission] and
//     [ErrAlreadyAdmitted], whatever the window's state now, because an
//     admitted effect is answered with its receipt and never "forbidden"; with
//     another binding it is [ErrCommandConflict];
//  3. the principal is not locked ([ErrLocked]);
//  4. conn is the principal's live control connection ([ErrNoConnection]);
//  5. a window is open on conn at the epoch the request names ([ErrNoWindow]);
//  6. the window holds the target at the launch ID the request names, and the
//     directory's current launch of it is that one ([ErrTargetNotHeld]; a
//     target that is not the principal's is this same error);
//  7. the window allows the operation ([ErrOpNotAllowed]);
//  8. start, send and interrupt need a home session ([ErrNoHomeSession]); a
//     stop does not, so a stop is admitted with the home down, and records
//     whatever session there is, possibly none;
//  9. the rate: at most [Limits].StopsPerMinute stops per principal in any
//     minute, and one interrupt per target (across the desk) in each
//     [Limits].InterruptSpacing ([ErrRate]);
//  10. after the directory, home and random ID reads, the same window is
//     still live at the record's timestamp (an uncounted [ErrNoWindow]);
//  11. the [AdmissionLog] appends the record ([ErrJournal], wrapping the log's
//     error).
//
// On a pass the admission gets a random ID and the next sequence number of
// the events, the rate is spent, the command ID is remembered (the last
// [Limits].MaxCommandIDs of the principal), and the mutex is released before
// the effect runs. Admit does not move the idle deadline: only
// [Desk.Effected] and [Desk.StartRebind] do. The launch ID and the home
// session are opaque values stored whole; the package never reads either
// again for this admission.
func (d *Desk) Admit(p Principal, conn ConnID, req AdmitRequest) (Admission, error) {
	d.lock()
	defer d.unlock()
	ps := d.pr[p]
	if ps != nil {
		d.expire(ps)
	}
	// counted is a refusal that is the principal's own and counts toward the
	// close of its window; the others are about the host, not the principal.
	counted := func(err error) (Admission, error) { return Admission{}, d.refuse(ps, conn, err) }
	if !validPrincipal(p) || !req.valid() {
		return counted(ErrBadRequest)
	}
	if ps != nil {
		if e, ok := ps.cmds.get(req.CommandID); ok {
			if e.bind == req.binding() {
				return e.adm.clone(), ErrAlreadyAdmitted
			}
			return counted(ErrCommandConflict)
		}
	}
	switch {
	case ps != nil && ps.locked:
		return Admission{}, ErrLocked
	case ps == nil || ps.conn == nil || ps.conn.id != conn:
		return Admission{}, ErrNoConnection
	}
	w := ps.window
	if w == nil || w.conn != conn || w.epoch != req.Epoch {
		return counted(ErrNoWindow)
	}
	if held := w.holds(req.Ref.Target); held == nil || held.Launch != req.Ref.Launch {
		return counted(ErrTargetNotHeld)
	}
	if cur, ok := d.dir.Launch(p, req.Ref.Target); !ok || cur != req.Ref.Launch {
		return counted(ErrTargetNotHeld)
	}
	if !slices.Contains(w.ops, req.Op) {
		return counted(ErrOpNotAllowed)
	}
	session := d.home.Current().Session
	if req.Op != OpStop && session == "" {
		return Admission{}, ErrNoHomeSession
	}
	now := d.now()
	switch req.Op {
	case OpStop:
		ps.stops = pruneBefore(ps.stops, now.Add(-time.Minute))
		if len(ps.stops) >= d.lim.StopsPerMinute {
			return counted(ErrRate)
		}
	case OpInterrupt:
		if d.soon(d.interruptLast, req.Ref.Target, now, d.lim.InterruptSpacing) {
			return counted(ErrRate)
		}
	}
	id, err := d.random(16)
	if err != nil {
		return Admission{}, err
	}
	// Directory, home and randomness reads may outlast the window.
	now = d.now()
	d.expireAt(ps, now)
	if ps.window != w {
		return Admission{}, ErrNoWindow
	}
	rec := AdmittedRecord{
		AdmissionID: id, Seq: d.seq + 1, CommandID: req.CommandID, Principal: p, ConnHash: HashConn(conn),
		Epoch: w.epoch, Target: req.Ref.Target, Launch: req.Ref.Launch, Op: req.Op, PayloadDigest: req.PayloadDigest,
		BoundSession: session, At: now,
	}
	if t := req.ExpectedTurn; t != nil {
		c := *t
		rec.ExpectedTurn = &c
	}
	if err := d.admissions.AppendAdmitted(rec); err != nil {
		return Admission{}, fmt.Errorf("%w: %w", ErrJournal, err)
	}
	d.seq++
	if req.Op == OpStart {
		if w.starts == nil {
			w.starts = map[string]Target{}
		}
		w.starts[id] = req.Ref.Target
	}
	switch req.Op {
	case OpStop:
		ps.stops = append(ps.stops, now)
	case OpInterrupt:
		d.interruptLast[req.Ref.Target] = now
	}
	adm := Admission{
		Record:        rec,
		Authorization: Authorization{Principal: p, Conn: conn, Epoch: w.epoch, Ref: req.Ref, Op: req.Op},
	}
	ps.cmds.put(req.CommandID, commandEntry{bind: req.binding(), adm: adm.clone()}, d.lim.MaxCommandIDs)
	return adm.clone(), nil
}

// soon reports whether the target t was entered in last less than spacing
// ago, and forgets the entries that are older.
func (d *Desk) soon(last map[Target]time.Time, t Target, now time.Time, spacing time.Duration) bool {
	for k, at := range last {
		if now.Sub(at) >= spacing {
			delete(last, k)
		}
	}
	_, soon := last[t]
	return soon
}

// OpBrakeStop is a view-tier admission. It is never a window operation.
const OpBrakeStop Op = "brake-stop"

// AdmitBrake checks the exact launch under the brake's mutex and records
// the command durably before spending either brake limit or issuing a notice.
func (d *Desk) AdmitBrake(p Principal, conn ConnID, req AdmitRequest) (adm Admission, err error) {
	if !validPrincipal(p) || !validCommandID(req.CommandID) || !validLaunch(req.Ref.Launch, false) ||
		req.Op != OpBrakeStop || req.Epoch != 0 || req.ExpectedTurn != nil || !validDigest(req.PayloadDigest) {
		return Admission{}, ErrBadRequest
	}
	_, err = d.brake(p, conn, req.Ref.Target, req.Ref.Launch, func() error {
		id, err := d.random(16)
		if err != nil {
			return err
		}
		rec := AdmittedRecord{AdmissionID: id, Seq: d.seq + 1, CommandID: req.CommandID, Principal: p, ConnHash: HashConn(conn),
			Target: req.Ref.Target, Launch: req.Ref.Launch, Op: OpBrakeStop, PayloadDigest: req.PayloadDigest, At: d.now()}
		if err := d.admissions.AppendAdmitted(rec); err != nil {
			return fmt.Errorf("%w: %w", ErrJournal, err)
		}
		d.seq++
		adm = Admission{Record: rec, Authorization: Authorization{Principal: p, Conn: conn, Ref: req.Ref, Op: OpBrakeStop}}
		return nil
	})
	return adm, err
}
