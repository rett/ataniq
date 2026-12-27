package seatlink

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/approval/credkind"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
	"ataniq/internal/seatapp"
	"ataniq/internal/seatgate"
)

// The desk's control cards (N4, sections 2.4 and 2.5) over the seat gate.
//
// The link speaks one operation, [OpControl] ("seat.control"), only when the
// gate's hello lists [CapControl]: a union of verbs tagged by the
// "verb" of its params, in the form of the wire types below. The gate's side
// of it is the daemon's gate-control-cards row (internal/seatgate and
// internal/leaddaemon); this package holds the seat's side and the checks it
// makes on whatever the gate answers.
//
//	state      the desks, the control cards waiting and the paired credentials
//	show       one control card: its canonical bytes, their digest, its
//	           expiry and its state
//	act        close a window (by epoch), lock a desk, switch its brake off,
//	           or ask for its unlock card
//
// A control card is built from the bytes the gate sent and nothing else: the
// bytes must be their digest's, must decode with package controlcard, must be
// that package's canonical form of the card (so the digest the passkey signs
// is the digest of the bytes), must be the card asked for, and must name the
// gate the link is pinned to. A lead's text never reaches a card, but every
// count and time in one is the AI host's claim, and the app labels it so.
//
// The state is read at most once in [controlFresh], which the link answers
// from its memory in between, and the read, the act and the show calls take
// the reads' room; the codes:
//
//	key-revoked, key-unknown                    seatapp.ErrKeyRevoked
//	key-probation                               seatapp.ErrKeyProbation
//	clock-back                                  seatapp.ErrClockBack
//	removal-target-unavailable                  seatapp.ErrRemovalTargetUnavailable
//	window-changed                              seatapp.ErrControlStale
//	approval-void                               seatapp.ErrNoCard
//	unknown-op                                  seatapp.ErrNotOffered
//	rate-limited, busy, too-many-refusals       seatapp.ErrBusy
const (
	// CapControl is the capability of seat.control, in a hello.
	CapControl = "control"
	// OpControl is the operation of the desk's control cards.
	OpControl = "seat.control"
)

// controlFresh is how long the link answers a read of the control state from
// its memory of the last one. The banner of every page asks the app for the
// state, and the app asks the link at most every 5 seconds; the gate is asked
// at most once in this time, and not at all by an idle seat.
const controlFresh = 20 * time.Second

// maxShownControl bounds the control cards the link remembers.
const maxShownControl = 32

// The verbs of seat.control.
const (
	ctlVerbState = "state"
	ctlVerbShow  = "show"
	ctlVerbAct   = "act"
)

// ctlState is the params of verb state, and the others follow: each is one
// object with its verb first.
type (
	ctlState struct {
		Verb string `json:"verb"`
	}
	ctlShow struct {
		Verb string `json:"verb"`
		Card string `json:"card"`
	}
	ctlAct struct {
		RemoveKeyID string `json:"remove_key_id,omitempty"`
		Credential  string `json:"credential"`
		Verb        string `json:"verb"`
		Act         string `json:"act"`
		Principal   string `json:"principal"`
		Epoch       int    `json:"epoch"`
	}
)

// The results of seat.control.
type (
	ctlStateResult struct {
		Desks       []ctlDesk    `json:"desks"`
		Pending     []ctlPending `json:"pending"`
		Credentials []ctlKey     `json:"credentials"`
	}
	ctlDesk struct {
		Principal string     `json:"principal"`
		Account   string     `json:"account"`
		Locked    bool       `json:"locked"`
		BrakeOff  bool       `json:"brake_off"`
		Window    *ctlWindow `json:"window"`
	}
	ctlWindow struct {
		Epoch      int    `json:"epoch"`
		Opened     string `json:"opened"`
		Leads      int    `json:"leads"`
		Operations int    `json:"operations"`
	}
	ctlPending struct {
		ID        string `json:"id"`
		Kind      string `json:"kind"`
		Code      string `json:"code"`
		Principal string `json:"principal"`
		Asked     string `json:"asked"`
		ExpiresAt string `json:"expires_at"`
	}
	ctlKey struct {
		ID     string `json:"id"`
		Kind   string `json:"kind"`
		Paired string `json:"paired"`
		New    bool   `json:"new"`
	}
	ctlShowResult struct {
		Card      []byte `json:"card"`
		SHA256    string `json:"sha256"`
		ExpiresAt string `json:"expires_at"`
		State     string `json:"state"`
	}
	ctlActResult struct {
		Card string `json:"card"`
	}
)

// The caps of what the link takes from the gate, so that an answer cannot
// make the app draw more than the pages show.
const (
	maxCtlDesks    = 8
	maxCtlPending  = 16
	maxCtlKeys     = 16
	maxCtlLine     = 1024
	maxCtlStateLen = 64
)

// errControlAnswer is the error of an answer of the gate that is not of its
// form, or not the answer to the call: bytes that are not their digest's, a
// card of another id or gate, a state with a count out of range. It holds
// nothing of the answer.
var errControlAnswer = errors.New("seatlink: the gate's answer to the control call is not of its form")

// errControlCall is the error of a call the link does not send: an act or an
// id of a form the wire does not take.
var errControlCall = errors.New("seatlink: the control call is not of the wire's form")

// controlCodes are the codes of the gate that seat.control maps to the app's
// errors, on the reads and the acts.
var controlCodes = map[string]error{
	ownerwire.CodeKeyRevoked:               seatapp.ErrKeyRevoked,
	ownerwire.CodeKeyProbation:             seatapp.ErrKeyProbation,
	ownerwire.CodeClockBack:                seatapp.ErrClockBack,
	codeKeyUnknown:                         seatapp.ErrKeyRevoked,
	ownerwire.CodeRemovalTargetUnavailable: seatapp.ErrRemovalTargetUnavailable,
	ownerwire.CodeWindowChanged:            seatapp.ErrControlStale,
	codeApprovalVoid:                       seatapp.ErrNoCard,
	seatgate.CodeTooLarge:                  seatapp.ErrTooLarge,
	codeUnknownOp:                          seatapp.ErrNotOffered,
	seatgate.CodeRateLimited:               seatapp.ErrBusy,
	seatgate.CodeBusy:                      seatapp.ErrBusy,
	codeTooManyRefusals:                    seatapp.ErrBusy,
}

// shownControl is a control card the link showed, kept so that a decision is
// built from the card the phone was shown and never from what a browser sent.
type shownControl struct {
	card    controlcard.Card
	digest  string
	expires time.Time
}

// controlMemory is the link's memory of the control calls: the state of the
// last read, and the cards it showed.
type controlMemory struct {
	mu         sync.Mutex
	connection time.Time
	at         time.Time
	state      *seatapp.ControlState
	shown      map[string]shownControl
}

var _ seatapp.Control = (*Daemon)(nil)

// ControlOffered says the gate offers control on the current connection.
func (d *Daemon) ControlOffered() bool {
	_, connected := d.c.Connected()
	return connected && d.offers(CapControl)
}

// controlReady checks what every control call needs before anything is sent:
// a context that has not ended, a connected gate that lists "control".
func (d *Daemon) controlReady(ctx context.Context) error {
	if _, ok := d.c.Connected(); !ok || ctx.Err() != nil {
		return seatapp.ErrDaemonUnavailable
	}
	if !d.offers(CapControl) {
		return seatapp.ErrNotOffered
	}
	return nil
}

// callControl sends one seat.control call, with the reads' room, and decodes
// the answer strictly into dst.
func (d *Daemon) callControl(ctx context.Context, params any, dst any, codes map[string]error) error {
	b, err := json.Marshal(params)
	if err != nil {
		return errControlCall
	}
	if !d.budget.take(kindRead) {
		return seatapp.ErrBusy
	}
	var raw json.RawMessage
	if err := d.c.Call(ctx, OpControl, json.RawMessage(b), &raw); err != nil {
		return mapCall(ctx, OpControl, err, codes)
	}
	if seatgate.DecodeStrict(raw, dst) != nil {
		return errControlAnswer
	}
	return nil
}

// ControlState reads where the desks stand (seat.control, verb state), at
// most once in [controlFresh]: the answer is kept, and dropped by an act, a
// new connection, or an answer the link does not take.
func (d *Daemon) ControlState(ctx context.Context) (seatapp.ControlState, error) {
	if err := d.controlReady(ctx); err != nil {
		return seatapp.ControlState{}, err
	}
	connection, _ := d.c.Connected()
	m := &d.ctl
	m.mu.Lock()
	if m.connection != connection {
		m.state, m.shown, m.connection = nil, nil, connection
	}
	if m.state != nil && d.gnow().Sub(m.at) < controlFresh && !d.gnow().Before(m.at) {
		st := *m.state
		m.mu.Unlock()
		return st, nil
	}
	m.mu.Unlock()
	var res ctlStateResult
	if err := d.callControl(ctx, ctlState{Verb: ctlVerbState}, &res, controlCodes); err != nil {
		d.forgetControlState()
		return seatapp.ControlState{}, err
	}
	st, err := controlStateOf(res)
	if err != nil {
		d.forgetControlState()
		return seatapp.ControlState{}, err
	}
	m.mu.Lock()
	if m.connection == connection {
		m.state, m.at = &st, d.gnow()
	}
	m.mu.Unlock()
	return st, nil
}

func (d *Daemon) forgetControlState() {
	d.ctl.mu.Lock()
	d.ctl.state = nil
	d.ctl.mu.Unlock()
}

// controlStateOf maps the gate's state to the app's, checking each count,
// each time and each name again. A waiting card whose short code is missing or
// of another form is listed without one: the card's own page has the code that
// is compared, and the list must still lead there.
func controlStateOf(r ctlStateResult) (seatapp.ControlState, error) {
	if len(r.Desks) > maxCtlDesks || len(r.Pending) > maxCtlPending || len(r.Credentials) > maxCtlKeys {
		return seatapp.ControlState{}, errControlAnswer
	}
	out := seatapp.ControlState{}
	for _, dk := range r.Desks {
		if !validCtlWord(dk.Principal, 64, ':') || !validCtlWord(dk.Account, 32, '_') {
			return seatapp.ControlState{}, errControlAnswer
		}
		d := seatapp.ControlDesk{Principal: dk.Principal, Account: dk.Account, Locked: dk.Locked, BrakeOff: dk.BrakeOff}
		if w := dk.Window; w != nil {
			opened, err := record.ParseTime(w.Opened)
			if err != nil || w.Epoch < 1 || !ctlCount(w.Epoch) || !ctlCount(w.Leads) || !ctlCount(w.Operations) {
				return seatapp.ControlState{}, errControlAnswer
			}
			d.Window = &seatapp.ControlWindow{Epoch: w.Epoch, Opened: opened, Leads: w.Leads, Operations: w.Operations}
		}
		out.Desks = append(out.Desks, d)
	}
	for _, p := range r.Pending {
		asked, err1 := record.ParseTime(p.Asked)
		expires, err2 := record.ParseTime(p.ExpiresAt)
		keyChange := p.Kind == controlcard.KindKeyAdd || p.Kind == controlcard.KindKeyRemove
		if !ownerwire.ValidControlCardID(p.ID) || err1 != nil || err2 != nil || !validCtlWord(p.Kind, maxCtlStateLen, 0) ||
			(keyChange && p.Principal != "") || (!keyChange && !validCtlWord(p.Principal, 64, ':')) {
			return seatapp.ControlState{}, errControlAnswer
		}
		code := p.Code
		if !controlcard.ValidCode(code) {
			code = ""
		}
		out.Pending = append(out.Pending, seatapp.ControlItem{ID: p.ID, Kind: p.Kind, Code: code, Principal: p.Principal, Asked: asked, Expires: expires})
	}
	for _, k := range r.Credentials {
		paired, err := record.ParseTime(k.Paired)
		if !record.IsLowerHex(k.ID, ownerwire.KeyIDLength) || err != nil || !validCtlWord(k.Kind, maxCtlStateLen, 0) {
			return seatapp.ControlState{}, errControlAnswer
		}
		out.Credentials = append(out.Credentials, seatapp.ControlCredential{ID: k.ID, Kind: k.Kind, Paired: paired, New: k.New})
	}
	return out, nil
}

func ctlCount(n int) bool { return n >= 0 && n <= controlcard.MaxCount }

// validCtlWord reports whether s is 1 to max bytes of lower-case letters,
// digits and dashes, and the byte extra when it is not 0.
func validCtlWord(s string, max int, extra byte) bool {
	if len(s) < 1 || len(s) > max {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || (extra != 0 && c == extra)) {
			return false
		}
	}
	return true
}

// ControlCard reads one control card (seat.control, verb show) and builds
// what the phone shows from the card's canonical bytes. An id that is not a
// control card's is not sent.
func (d *Daemon) ControlCard(ctx context.Context, id string) (seatapp.ControlCard, error) {
	if !ownerwire.ValidControlCardID(id) {
		return seatapp.ControlCard{}, seatapp.ErrNoCard
	}
	if err := d.controlReady(ctx); err != nil {
		return seatapp.ControlCard{}, err
	}
	var res ctlShowResult
	if err := d.callControl(ctx, ctlShow{Verb: ctlVerbShow, Card: id}, &res, controlCodes); err != nil {
		return seatapp.ControlCard{}, err
	}
	card, expires, state, err := d.controlCardOf(id, res)
	if err != nil {
		return seatapp.ControlCard{}, err
	}
	d.rememberControl(id, shownControl{card: card, digest: res.SHA256, expires: expires})
	return viewOfControl(card, res.SHA256, expires, state), nil
}

// controlCardOf checks the gate's answer to a show and decodes the card.
func (d *Daemon) controlCardOf(id string, res ctlShowResult) (controlcard.Card, time.Time, string, error) {
	expires, err := record.ParseTime(res.ExpiresAt)
	if err != nil || record.Digest(res.Card) != res.SHA256 || !validCtlWord(res.State, maxCtlStateLen, 0) {
		return controlcard.Card{}, time.Time{}, "", errControlAnswer
	}
	card, err := controlcard.Decode(res.Card)
	if err != nil || card.ID != id {
		return controlcard.Card{}, time.Time{}, "", errControlAnswer
	}
	// The digest the passkey signs is the digest of the card's canonical
	// bytes: bytes in another spelling are another record.
	if canon, err := controlcard.Encode(card); err != nil || !bytes.Equal(canon, res.Card) {
		return controlcard.Card{}, time.Time{}, "", errControlAnswer
	}
	// A card names the gate it is for, and the challenge is drawn from the
	// gate's own fingerprint: a card of another gate is no card here.
	if d.pin != "" && card.Home.Gate != d.pin {
		return controlcard.Card{}, time.Time{}, "", errControlAnswer
	}
	return card, expires, res.State, nil
}

func (d *Daemon) rememberControl(id string, s shownControl) {
	m := &d.ctl
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.shown == nil || len(m.shown) >= maxShownControl {
		m.shown = map[string]shownControl{}
	}
	m.shown[id] = s
}

func (d *Daemon) shownControl(id string) (shownControl, bool) {
	m := &d.ctl
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.shown[id]
	return s, ok
}

// viewOfControl is the card as the phone shows it.
func viewOfControl(c controlcard.Card, digest string, expires time.Time, state string) seatapp.ControlCard {
	requested, _ := record.ParseTime(c.Requested)
	v := seatapp.ControlCard{
		ID: c.ID, Kind: c.Kind, Code: c.Code, BindingSHA256: digest, Requested: requested, Expires: expires,
		HomeName: c.Home.Name, Gate: c.Home.Gate, Account: c.Desk.Account, Principal: c.Desk.Principal,
		SeatKeys: c.SeatKeys,
	}
	if state != "pending" {
		v.State, v.Ended = state, true
	}
	if cn := c.Desk.Conn; cn != nil {
		opened, _ := record.ParseTime(cn.Opened)
		v.Conn = &seatapp.ControlConn{Opened: opened, Count: cn.Count}
	}
	if w := c.Window; w != nil {
		closes, _ := record.ParseTime(w.ClosesBy)
		vw := &seatapp.ControlWindowCard{Ops: append([]string(nil), w.Ops...), IdleSeconds: w.IdleSeconds,
			AbsoluteSeconds: w.AbsoluteSeconds, ClosesBy: closes, OtherWindowOpen: w.OtherWindowOpen, Held: w.Held}
		if lc := w.LastClosed; lc != nil {
			vw.LastClosed, _ = record.ParseTime(lc.At)
			vw.LastClosedReason = lc.Reason
		}
		for _, t := range w.Targets {
			var launch string
			if t.Launch != nil {
				launch = t.Launch.Short()
			}
			vw.Leads = append(vw.Leads, seatapp.ControlLead{Project: t.Lead.Project, Role: t.Lead.Role,
				Authority: t.Lead.Authority, Launch: launch})
		}
		v.Window = vw
	}
	if r := c.Renew; r != nil {
		opened, _ := record.ParseTime(r.Opened)
		vr := &seatapp.ControlRenewCard{Epoch: r.Epoch, Opened: opened, Operations: r.Operations}
		for _, q := range r.Queued {
			vr.Queued = append(vr.Queued, seatapp.ControlQueued{Project: q.Lead.Project, Role: q.Lead.Role, Authority: q.Lead.Authority, Count: q.Count})
		}
		v.Renew = vr
	}
	if s := c.Start; s != nil {
		opened, _ := record.ParseTime(s.WindowOpened)
		vs := &seatapp.ControlStartCard{
			WindowOpened: opened, WindowEpoch: s.WindowEpoch,
			Project: s.Key.Project, Role: s.Role, Authority: s.Key.Home,
			Generation: s.Head.Generation, BindingID: s.Head.BindingID, ProfileDigest: s.ProfileDigest,
			DefinitionRevision: s.Definition.Revision, DefinitionSHA256: s.Definition.SHA256,
			Provider: s.Provider.Name, Build: s.Provider.Build, PermissionMode: s.Provider.PermissionMode, Class: s.Provider.Class,
			RemoteControlOff: s.Provider.RemoteControlOff, WorkspaceHooksOff: s.Provider.WorkspaceHooksOff,
			HookSettingsReadOnly: s.Provider.HookSettingsReadOnly,
			Sandbox:              s.Sandbox.Profile, SandboxRevision: s.Sandbox.Revision, Egress: s.Sandbox.Egress, EgressRevision: s.Sandbox.EgressRevision,
			Workspace: s.Workspace, Budget: s.Budget,
		}
		if sk := s.Skills; sk != nil {
			vs.SkillsPinned = true
			vs.InstructionSHA256 = sk.InstructionSHA256
			vs.SkillsMore = sk.More
			for _, p := range sk.Packs {
				vs.Skills = append(vs.Skills, seatapp.ControlSkillPack{Name: p.Name, SHA256: p.SHA256})
			}
		}
		if sup := s.Supersedes; sup != nil {
			vs.Supersedes = controlcard.Launch{RoleEpoch: sup.RoleEpoch, Intent: sup.Intent}.Short()
			vs.Outcome = sup.Outcome
		}
		v.Start = vs
	}
	v.RemoveKeyID = c.RemoveKeyID
	if k := c.AddKey; k != nil {
		signedExpiry, _ := record.ParseTime(k.Expires)
		v.AddKey = &seatapp.ControlAddKeyCard{
			Principal: k.Principal, ID: k.ID, CredentialSHA256: k.CredentialSHA256, KeySHA256: k.KeySHA256,
			Kind: k.Kind, Model: claimedModel(k.AAGUID), AAGUID: k.AAGUID,
			BackupEligible: k.BackupEligible, BackupState: k.BackupState,
			Words: append([]string(nil), k.Words...), Expires: signedExpiry,
		}
	}
	if u := c.Unlock; u != nil {
		at, _ := record.ParseTime(u.LockedAt)
		v.Unlock = &seatapp.ControlUnlockCard{LockedAt: at, LockedBy: u.LockedBy, Held: u.Held, BrakeRestored: u.BrakeRestored}
	}
	return v
}

// claimedModel uses the local table for the label only. The card supplies
// the kind and the checked AAGUID, which can be absent.
func claimedModel(aaguid string) string {
	raw, err := hex.DecodeString(strings.ReplaceAll(aaguid, "-", ""))
	if err == nil && len(raw) == 16 {
		if model := credkind.Lookup([16]byte(raw)).Provider; model != "" {
			return model
		}
	}
	return "unknown"
}

// ControlAct sends one of the seat's acts on a desk (seat.control, verb act)
// and drops the link's memory of the state: the next read asks the gate. An
// act or a principal of a form the wire does not take is not sent.
func (d *Daemon) ControlAct(ctx context.Context, a seatapp.ControlActRequest) (seatapp.ControlActResult, error) {
	switch a.Act {
	case seatapp.ControlActKeyRemove:
		if !record.IsLowerHex(a.RemoveKeyID, ownerwire.KeyIDLength) || a.Principal != "" || a.Epoch != 0 {
			return seatapp.ControlActResult{}, errControlCall
		}
	case seatapp.ControlActClose:
		if a.Epoch < 1 || !ctlCount(a.Epoch) {
			return seatapp.ControlActResult{}, errControlCall
		}
	case seatapp.ControlActLock, seatapp.ControlActBrakeOff, seatapp.ControlActUnlock:
		if a.Epoch != 0 {
			return seatapp.ControlActResult{}, errControlCall
		}
	default:
		return seatapp.ControlActResult{}, errControlCall
	}
	if !record.IsLowerHex(a.Credential, ownerwire.KeyIDLength) || (a.Act != seatapp.ControlActKeyRemove && (!validCtlWord(a.Principal, 64, ':') || a.RemoveKeyID != "")) {
		return seatapp.ControlActResult{}, errControlCall
	}
	if err := d.controlReady(ctx); err != nil {
		return seatapp.ControlActResult{}, err
	}
	// Whatever the answer, the state is not what the link kept.
	defer d.forgetControlState()
	var res ctlActResult
	if err := d.callControl(ctx, ctlAct{RemoveKeyID: a.RemoveKeyID, Credential: a.Credential, Verb: ctlVerbAct, Act: a.Act, Principal: a.Principal, Epoch: a.Epoch}, &res, controlCodes); err != nil {
		return seatapp.ControlActResult{}, err
	}
	if a.Act == seatapp.ControlActUnlock || a.Act == seatapp.ControlActKeyRemove {
		if !ownerwire.ValidControlCardID(res.Card) {
			return seatapp.ControlActResult{}, errControlAnswer
		}
		return seatapp.ControlActResult{Card: res.Card}, nil
	}
	if res.Card != "" {
		return seatapp.ControlActResult{}, errControlAnswer
	}
	return seatapp.ControlActResult{}, nil
}
