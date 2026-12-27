package seatapp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// ControlID is the prefix of the id of a control card: the daemon's own
// record family (schema ataniq.control-card/1), which is no Qargi approval
// request. The Card page serves both families, each by its id.
const ControlID = "cc-"

// The kinds of a control card, as the port names them.
const (
	ControlKindWindow = "window"
	ControlKindRenew  = "renew"
	ControlKindStart  = "start"
	ControlKindUnlock = "unlock"
	ControlKindKeyAdd = "key-add"
)

// The acts the seat itself takes on a desk, with no card: each reduces what
// the desk can do (a seat login is the whole authority they need), and
// "unlock" raises the unlock card, which the owner then decides like any
// control card.
const (
	ControlActClose     = "close"
	ControlActLock      = "lock"
	ControlActBrakeOff  = "brake-off"
	ControlActUnlock    = "unlock"
	ControlActKeyRemove = "key-remove"
)

// maxControl is the most characters of any one text of a control card the
// page shows. A card that the daemon wrote holds nothing longer (its longest
// field is 128 bytes), so a text longer than this is not a card the phone
// can show whole, and Approve is withheld for it.
const maxControl = 128

// maxControlRows is the most rows of a card's lists (the window's leads, the
// renewal's queue) and of the state's lists the page shows. A longer list
// is cut, and a card whose list was cut is not shown whole.
const maxControlRows = 16

// Control is the port of the desk's control cards, which package seatlink
// implements over the seat gate when its hello lists "control", and which a
// Daemon may have beside the interface of [Daemon] (the app asks it with a
// type assertion, as it does [Genesis] and [Chat]). Without it, or while
// ControlOffered is false, the seat shows no banner, no desk page and no
// control card, and sends nothing.
//
// ControlState reads where the desks stand (windows, locks, the brake), the
// control cards waiting for a decision and the paired credentials.
// ControlCard reads one control card. Every count and time in either is the
// AI host's claim, and the pages say so. A control card is decided on the
// Card page, with the same calls as any card ([Daemon].Offer,
// DecideChallenge and Decide, named by the card's "cc-" id): this port reads
// and acts, and decides nothing. ControlAct takes one of the seat's own acts.
//
// The errors are those of the reads ([ErrNoCard], [ErrNotOffered], [ErrBusy],
// [ErrDaemonUnavailable], [ErrTooLarge]) and [ErrControlStale], for an act on
// a window or a desk that is no longer as the page showed it.
type Control interface {
	ControlOffered() bool
	ControlState(ctx context.Context) (ControlState, error)
	ControlCard(ctx context.Context, id string) (ControlCard, error)
	ControlAct(ctx context.Context, a ControlActRequest) (ControlActResult, error)
}

// ErrControlStale says that the window or the desk an act named is no longer
// as the page showed it: the window closed, or another one opened. Nothing
// was done.
var ErrControlStale = errors.New("seatapp: the window or the desk changed")

// ErrRemovalTargetUnavailable says the target of a key removal is no longer
// available. It is a stale act and leaves the caller's sessions usable.
var ErrRemovalTargetUnavailable = fmt.Errorf("%w: removal target unavailable", ErrControlStale)

// ControlState is where the desk control stands, as the daemon reports it.
type ControlState struct {
	// Desks are the desk principals, at most [maxControlDesks] shown.
	Desks []ControlDesk
	// Pending are the control cards waiting for a decision.
	Pending []ControlItem
	// Credentials are the paired credentials of the seat.
	Credentials []ControlCredential
}

// ControlDesk is one desk principal: its account, whether it is locked, and
// its open control window, if any.
type ControlDesk struct {
	Principal, Account string
	// Locked says the desk is locked: no request is taken from it.
	Locked bool
	// BrakeOff says the brake is switched off for this desk.
	BrakeOff bool
	// Window is the open control window, or nil.
	Window *ControlWindow
}

// ControlWindow is an open control window.
type ControlWindow struct {
	// Epoch is the window epoch; an act that names it is void for another.
	Epoch  int
	Opened time.Time
	// Leads is the number of targets, and Operations the number of
	// operations admitted: both are reported by the AI host.
	Leads, Operations int
}

// ControlItem is one control card waiting in the list. Code is the card's own
// short code as the daemon lists it, or empty when it gave none: the app never
// makes one, and a row does without.
type ControlItem struct {
	ID, Kind, Code, Principal string
	Asked, Expires            time.Time
}

// ControlCredential is one paired credential of the seat. Kind is what the
// authenticator claims (nothing is attested). New says the credential was
// paired since the owner last looked at the list.
type ControlCredential struct {
	ID, Kind string
	Paired   time.Time
	New      bool
}

// ControlActRequest is one of the seat's acts: Act is one of the
// ControlAct words, Principal the desk, and Epoch the window epoch of a
// close.
type ControlActRequest struct {
	Act, Principal, Credential, RemoveKeyID string
	Epoch                                   int
}

// ControlActResult is the daemon's answer to an act. Card is the id of the
// unlock card an unlock raised, and empty for the other acts.
type ControlActResult struct {
	Card string
}

// ControlCard is a control card as the phone shows it, built by the port from
// the daemon's record with package controlcard: the kind, the common fields
// and the block of the kind. Strings are the host's, and the app shows them
// with [Text]. Every count and every time in it is reported by the AI host.
type ControlCard struct {
	ID, Kind, Code string
	// BindingSHA256 is the digest of the card's canonical bytes, which the
	// passkey's assertion covers. It plays the binding's part for the
	// decision's machinery.
	BindingSHA256 string
	Requested     time.Time
	// Expires is when the request ends unused.
	Expires time.Time
	// State is empty while the card is pending; Ended says it can no longer
	// be decided.
	State string
	Ended bool
	// HomeName is the home's display name, Gate the gate's key fingerprint
	// (shown in full for a key addition), Account and Principal the desk's.
	HomeName, Gate     string
	Account, Principal string
	// Conn is the control connection of the request, nil for an unlock.
	Conn *ControlConn
	// SeatKeys is the number of paired credentials, as the card says.
	SeatKeys    int
	RemoveKeyID string
	AddKey      *ControlAddKeyCard
	// Window is the window block of a window and a renewal, Renew the
	// renewal's, Start the start's, Unlock the unlock's.
	Window *ControlWindowCard
	Renew  *ControlRenewCard
	Start  *ControlStartCard
	Unlock *ControlUnlockCard
	// Cut says the port itself could not show a part whole.
	Cut bool
}

// HoldToApprove reports whether the card's page takes Approve as one press and
// hold: the cards that only allow a desk operation, which are a window, its
// renewal, a start and an unlock. A card that adds or removes a passkey, and one
// of a kind the app does not know, is approved in two steps.
func (c ControlCard) HoldToApprove() bool {
	if c.AddKey != nil || c.RemoveKeyID != "" {
		return false
	}
	switch c.Kind {
	case ControlKindWindow, ControlKindRenew, ControlKindStart, ControlKindUnlock:
		return true
	}
	return false
}

// ControlAddKeyCard is the proposed passkey. Model labels the claimed
// AAGUID. Expires is the deadline covered by the assertion.
type ControlAddKeyCard struct {
	Principal, ID, CredentialSHA256, KeySHA256 string
	Kind, Model, AAGUID                        string
	BackupEligible, BackupState                bool
	Words                                      []string
	Expires                                    time.Time
}

// ControlConn is what a card says of the desk's control connection.
type ControlConn struct {
	// Opened is when the desk session opened, Count the number of control
	// connections.
	Opened time.Time
	Count  int
}

// ControlLead is one lead of a window: its project and role, the first
// digits of its authority, and the launch as the card draws it, "12·a3f09c".
// Launch is empty for a lead awaiting its first launch.
type ControlLead struct {
	Project, Role, Authority, Launch string
}

// ControlWindowCard is the window block.
type ControlWindowCard struct {
	Leads []ControlLead
	// Ops are the operations allowed, in the card's order.
	Ops []string
	// IdleSeconds and AbsoluteSeconds are the window's two limits, ClosesBy
	// the time of the last one.
	IdleSeconds, AbsoluteSeconds int
	ClosesBy                     time.Time
	// OtherWindowOpen says that another window of the desk is open.
	OtherWindowOpen bool
	// LastClosed is when the desk's last window closed and why, or zero
	// and empty.
	LastClosed       time.Time
	LastClosedReason string
	// Held is the number of held sends waiting.
	Held int
}

// AllowsStart reports whether the window's operations list start. The card
// then says that a window starts nothing and that each start needs its own
// card.
func (w ControlWindowCard) AllowsStart() bool {
	for _, op := range w.Ops {
		if op == "start" {
			return true
		}
	}
	return false
}

// AllowsSend reports whether the window's operations list send. The card
// then says in plain words what a send may do and that it approves nothing.
func (w ControlWindowCard) AllowsSend() bool {
	for _, op := range w.Ops {
		if op == "send" {
			return true
		}
	}
	return false
}

// AllowsInterrupt reports whether the window's operations list interrupt.
// The card then says in plain words what an interrupt may do and that it
// approves nothing.
func (w ControlWindowCard) AllowsInterrupt() bool {
	for _, op := range w.Ops {
		if op == "interrupt" {
			return true
		}
	}
	return false
}

// ControlQueued is the sends one lead has queued.
type ControlQueued struct {
	Project, Role, Authority string
	Count                    int
}

// ControlRenewCard is the renewal block.
type ControlRenewCard struct {
	Epoch      int
	Opened     time.Time
	Operations int
	Queued     []ControlQueued
}

// ControlStartCard is the start block: the launch it follows and the values
// the request and the launch policy cover.
type ControlStartCard struct {
	WindowOpened time.Time
	WindowEpoch  int
	// Lead names the lead; Supersedes is the launch the start follows,
	// "12·a3f09c", with its outcome, or empty for the role's first launch.
	Project, Role, Authority string
	Supersedes, Outcome      string
	// Generation and BindingID are the head's.
	Generation, BindingID string
	// ProfileDigest is the profile digest, 64 hexadecimal digits.
	ProfileDigest string
	// Definition is the lead definition's revision and digest.
	DefinitionRevision, DefinitionSHA256 string
	// The provider and the three launch rules, which the card holds true.
	Provider, Build, PermissionMode, Class                    string
	RemoteControlOff, WorkspaceHooksOff, HookSettingsReadOnly bool
	// The sandbox profile and the egress policy with their revisions.
	Sandbox, SandboxRevision, Egress, EgressRevision string
	Workspace, Budget                                string
	SkillsPinned                                     bool
	InstructionSHA256                                string
	Skills                                           []ControlSkillPack
	SkillsMore                                       int
}

type ControlSkillPack struct{ Name, SHA256 string }

// ControlUnlockCard is the unlock block.
type ControlUnlockCard struct {
	LockedAt time.Time
	// LockedBy is "console" or "seat".
	LockedBy string
	Held     int
	// BrakeRestored says approving brings the brake back.
	BrakeRestored bool
}

// strs are the texts of the card the page shows, for the check that every
// one of them fits.
func (c ControlCard) strs() []string {
	out := []string{c.ID, c.Kind, c.Code, c.State, c.HomeName, c.Gate, c.Account, c.Principal, c.RemoveKeyID}
	if k := c.AddKey; k != nil {
		out = append(out, k.Principal, k.ID, k.CredentialSHA256, k.KeySHA256, k.Kind, k.Model, k.AAGUID)
		out = append(out, k.Words...)
	}
	if w := c.Window; w != nil {
		out = append(out, w.Ops...)
		out = append(out, w.LastClosedReason)
		for _, l := range w.Leads {
			out = append(out, l.Project, l.Role, l.Authority, l.Launch)
		}
	}
	if r := c.Renew; r != nil {
		for _, q := range r.Queued {
			out = append(out, q.Project, q.Role, q.Authority)
		}
	}
	if s := c.Start; s != nil {
		out = append(out, s.Project, s.Role, s.Authority, s.Supersedes, s.Outcome, s.Generation, s.BindingID, s.ProfileDigest,
			s.DefinitionRevision, s.DefinitionSHA256, s.Provider, s.Build, s.PermissionMode, s.Class,
			s.Sandbox, s.SandboxRevision, s.Egress, s.EgressRevision, s.Workspace, s.Budget, s.InstructionSHA256)
		for _, p := range s.Skills {
			out = append(out, p.Name, p.SHA256)
		}
	}
	if u := c.Unlock; u != nil {
		out = append(out, u.LockedBy)
	}
	return out
}

// hasKeyDetails checks for missing fields before the usual length checks.
// The signed deadline must agree with the gate's decision deadline.
func (c ControlCard) hasKeyDetails() bool {
	k := c.AddKey
	if k == nil || c.Kind != ControlKindKeyAdd || c.SeatKeys < 1 || c.Requested.IsZero() ||
		k.Expires.IsZero() || !k.Expires.Equal(c.Expires) || len(k.Words) != WordCount {
		return false
	}
	if !validDisplayID(k.ID) || len(c.Gate) != 64 || len(c.BindingSHA256) != 64 ||
		len(k.CredentialSHA256) != 64 || len(k.KeySHA256) != 64 {
		return false
	}
	if c.ID == "" || c.Code == "" || strings.TrimSpace(c.HomeName) == "" ||
		k.Kind == "" || strings.TrimSpace(k.Model) == "" {
		return false
	}
	// The wire represents an all-zero AAGUID by the empty string.
	if id := k.AAGUID; id != "" {
		if len(id) != 36 || id[8] != '-' || id[13] != '-' || id[18] != '-' || id[23] != '-' {
			return false
		}
		digits := strings.ReplaceAll(id, "-", "")
		if len(digits) != 32 || !validHex(digits, 32) || digits == strings.Repeat("0", 32) {
			return false
		}
	}
	// A named seat principal, unlike a desk principal, cannot contain a colon.
	if k.Principal != "" && (!validPrincipal(k.Principal) || strings.Contains(k.Principal, ":")) {
		return false
	}
	for _, word := range k.Words {
		if strings.TrimSpace(word) == "" {
			return false
		}
	}
	return true
}

// Whole says whether the page shows every part of the card whole: no text
// is cut by [Text] at [maxControl], no list is longer than the rows shown,
// and the port cut nothing. Approve is not offered for a card that is not
// whole, since the owner would sign what the phone did not show.
func (c ControlCard) Whole() bool {
	if c.Cut || (c.Start != nil && (c.Start.SkillsMore != 0 || len(c.Start.Skills) > maxControlRows)) {
		return false
	}
	if (c.Kind == ControlKindKeyAdd || c.AddKey != nil) && !c.hasKeyDetails() {
		return false
	}
	for _, s := range c.strs() {
		if utf8.RuneCountInString(s) > maxControl {
			return false
		}
	}
	if c.Window != nil && (len(c.Window.Leads) > maxControlRows || len(c.Window.Ops) > 4) {
		return false
	}
	return c.Renew == nil || len(c.Renew.Queued) <= maxControlRows
}

// asCard is the card as the decision's machinery keeps it: the id, the
// digest and the expiry, and the parts of it the page shows whole. A control
// card has no part of a Qargi card, so its Whole is all or none.
func (c ControlCard) asCard() Card {
	w := Whole{}
	if c.Whole() {
		w = AllWhole
	}
	return Card{ID: c.ID, Verb: c.Kind, BindingSHA256: c.BindingSHA256, Asked: c.Requested, Expires: c.Expires,
		State: c.State, Ended: c.Ended, controlWhole: &w}
}

// validControlID reports whether s is a control card's id: "cc-" and 1 to 48
// lower-case letters, digits and dashes, starting with a letter or digit.
func validControlID(s string) bool {
	if len(s) < 4 || len(s) > maxCardID || s[:3] != ControlID || s[3] == '-' {
		return false
	}
	for i := 3; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// controlPort returns the port, when the daemon has one and the gate offers
// it now.
func (a *app) controlPort() (Control, bool) {
	c, ok := a.cfg.Daemon.(Control)
	if !ok || !c.ControlOffered() {
		return nil, false
	}
	return c, true
}

// controlCardPage answers GET /cards/{id} for the id of a control card: the
// card as the port built it, with the decide form of the Card page when it
// is pending and the port offers approve or deny. The decision itself is the
// Card page's own machinery (decide.go), whose calls the port takes by the
// card's id.
func (a *app) controlCardPage(w http.ResponseWriter, r *http.Request, s Session, id string) {
	c, ok := a.controlPort()
	if !ok {
		a.problem(w, r, problemNotOffered)
		return
	}
	ctx, cancel, ok := a.read(w, r, s)
	if !ok {
		return
	}
	defer cancel()
	since := a.sess.begin()
	cc, err := c.ControlCard(ctx, id)
	if err != nil {
		a.problem(w, r, readProblem(err))
		return
	}
	if cc.ID != id || !validControlCardDigest(cc.BindingSHA256) {
		a.problem(w, r, problemFailed)
		return
	}
	now := a.cfg.Now()
	card := cc.asCard()
	d := controlCardData{Title: pageTitles["controlcard"], Now: now, Card: cc, Whole: cc.Whole(), RPID: a.cfg.RPID,
		Watch: a.watchVersion().still(), Nav: a.cardsNav()}
	reading, fresh := a.sess.peek(s.key, card, now, since)
	d.Unsettled = !fresh
	if fresh && !cc.Ended && (cc.State == "" || cc.State == "pending") {
		d.Offer = a.cfg.Daemon.Offer(id, cc.BindingSHA256, reading, now)
		if !d.Whole {
			// The owner would sign what the phone did not show whole: the
			// port says so too, and the page does not rest on that alone.
			d.Offer.Approve, d.Offer.ApproveWhy = false, reasonControlCut
			if cc.Kind == ControlKindKeyAdd {
				d.Offer.ApproveWhy = "a key detail is missing or cannot be shown in full"
			}
		}
		d.Decide = (d.Offer.Approve || d.Offer.Deny) && !d.Offer.Inhibited
		d.Past = !d.Decide && !cc.Expires.IsZero() && !now.Before(cc.Expires)
	}
	var form pageForm
	if d.Decide {
		fid, err := newFormID(a.cfg.Random)
		if err != nil {
			d.Decide = false
		} else {
			form = pageForm{id: fid, binding: cc.BindingSHA256}
			d.Form = fid
		}
	}
	if d.Decide {
		w.Header().Set("Permissions-Policy", permissionsPolicy("(self)"))
	}
	if a.render(w, "controlcard", http.StatusOK, d) && fresh {
		a.sess.opened(s.key, card, now, since, form)
	}
}

// validControlCardDigest reports whether s is a card's digest: 64 lower-case
// hexadecimal digits.
func validControlCardDigest(s string) bool { return validHex(s, 64) }

// reasonControlCut is the line for a control card the page did not show
// whole: Approve is not offered, and is not taken. Deny stays.
const reasonControlCut = "a part of the card is too long to show whole on the phone; read it at the desk"

// controlCardData is the data of the control card page.
type controlCardData struct {
	Title string
	Now   time.Time
	Card  ControlCard
	// Whole says the page shows every part of the card whole.
	Whole bool
	RPID  string
	// Offer, Decide, Form and Unsettled are as in the Card page's data.
	Offer     Offer
	Decide    bool
	Form      string
	Unsettled bool
	// Past says the card was read as pending and nothing is offered for it,
	// since its time ran out by the seat's clock. The page then says that the
	// request expired and when, as it does for a card of state "expired", but
	// names no state and does not say that nothing was approved: the host has
	// not said what became of the card.
	Past  bool
	Watch watchPage
	Nav   *navView
}

// codeParts are the parts of a short code between which a line may break when
// the text is very large: after the hyphen of a code such as "K7M-4QP". Any
// other text is one part. The page writes each part through [Text].
func codeParts(code string) []string {
	if i := strings.IndexByte(code, '-'); i > 0 && len(code) <= 16 && strings.Count(code, "-") == 1 {
		return []string{code[:i+1], code[i+1:]}
	}
	return []string{code}
}

// ListCode is the short code a list shows for a card: the daemon's when it has
// the form of one, two groups of three capitals and digits with a dash between
// and none of I, L, O and U, or else none. The app imports only the standard
// library, so the form is written again here, and the tests package holds it to
// the wire's (ownerwire.ValidControlCode).
func ListCode(code string) string {
	if len(code) != 7 || code[3] != '-' {
		return ""
	}
	for i := 0; i < len(code); i++ {
		c := code[i]
		if i != 3 && (!(c >= '0' && c <= '9' || c >= 'A' && c <= 'Z') || strings.IndexByte("ILOU", c) >= 0) {
			return ""
		}
	}
	return code
}

// span writes a number of seconds as the card draws a limit: "30 min", "8 h".
func span(seconds int) string {
	switch {
	case seconds%3600 == 0 && seconds >= 3600:
		return strconv.Itoa(seconds/3600) + " h"
	case seconds%60 == 0:
		return strconv.Itoa(seconds/60) + " min"
	}
	return strconv.Itoa(seconds) + " s"
}

// gateShort writes a gate's fingerprint as the card draws it: the first 6
// digits and the last 2.
func gateShort(s string) string {
	if len(s) < 12 {
		return Text(s, 12)
	}
	return Text(s[:6], 6) + "…" + Text(s[len(s)-2:], 2)
}

// headDigits writes the first n characters of s through Text, and an
// ellipsis when more follows.
func headDigits(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return Text(s, n)
	}
	return Text(string(r[:n]), n) + "…"
}

// digestShort writes a digest as the card draws it: the first 4 digits and
// the last 2.
func digestShort(s string) string {
	if len(s) < 8 {
		return Text(s, 8)
	}
	return Text(s[:4], 4) + "…" + Text(s[len(s)-2:], 2)
}

// opsLine writes the operations a window allows, in the card's order.
func opsLine(ops []string) string {
	out := ""
	for i, op := range ops {
		if i > 0 {
			out += " · "
		}
		out += Text(op, 16)
		if op == "start" {
			out += " (each start needs its own card)"
		}
	}
	return out
}

// hhmm writes a time of day in UTC, as the card draws a deadline.
func hhmm(t time.Time) string {
	if t.IsZero() {
		return "unknown"
	}
	return t.UTC().Format("15:04:05") + " UTC"
}
