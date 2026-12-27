package seatapp

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"
)

// maxControlDesks, maxControlPending and maxControlKeys bound the state's
// lists the pages draw.
const (
	maxControlDesks   = 8
	maxControlPending = 16
	maxControlKeys    = 16
)

// validPrincipal reports whether s is a desk principal's name as the card
// writes it: 1 to 64 lower-case letters, digits, dashes and colons.
func validPrincipal(s string) bool {
	if len(s) < 1 || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == ':') {
			return false
		}
	}
	return true
}

// controlOffered says the seat shows the desk's pages: for the navigation.
func (a *app) controlOffered() bool {
	_, ok := a.controlPort()
	return ok
}

const (
	// controlPath is the desk page and controlActPath its one post.
	controlPath    = "/control/"
	controlActPath = "/control/act"
	// controlFresh is how long the banner's state is kept: every page of
	// the app asks for it, and the gate is not asked for each one.
	controlFresh = 5 * time.Second
	// controlRequests and controlWindow bound the acts of a credential.
	controlRequests = 12
	controlWindow   = time.Minute
)

// controlMemory is the banner's state, or the error of its read, kept
// controlFresh.
type controlMemory struct {
	mu    sync.Mutex
	at    time.Time
	have  bool
	state ControlState
	err   error
}

// controlBanner is what the banner shows: one row for each open window.
type controlBanner struct {
	Windows []bannerWindow
	// NewKeys is how many paired credentials the owner has not seen since
	// they were paired: each is a notice on every page behind a session but a
	// problem page (which has no banner), since a credential is what decides,
	// and one the owner did not pair is the first sign that the pairing was
	// taken.
	NewKeys int
}

type bannerWindow struct {
	Principal, Account string
	Epoch              int
	Opened             time.Time
	Leads, Operations  int
	// BrakeOff says the brake is already off for this desk: the banner then
	// does not offer to switch it off.
	BrakeOff bool
}

// controlStateNow returns the state for the banner and the Now page: the one
// kept, while it is fresh, else a read. A read that fails is kept as its error,
// so a gate that does not answer is asked once in controlFresh and not for each
// page, and no failure is taken for an empty state.
func (a *app) controlStateNow(c Control) (ControlState, error) {
	now := a.cfg.Now()
	a.ctl.mu.Lock()
	if a.ctl.have && now.Sub(a.ctl.at) < controlFresh && !now.Before(a.ctl.at) {
		st, err := a.ctl.state, a.ctl.err
		a.ctl.mu.Unlock()
		return st, err
	}
	a.ctl.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), daemonTimeout)
	defer cancel()
	st, err := c.ControlState(ctx)
	a.ctl.mu.Lock()
	defer a.ctl.mu.Unlock()
	if err != nil {
		st = ControlState{}
	}
	a.ctl.at, a.ctl.have, a.ctl.state, a.ctl.err = now, true, st, err
	return st, err
}

// controlForget drops the state kept for the banner and the Now page, after an
// act or the decision of a control card: the next page asks again.
func (a *app) controlForget() {
	a.ctl.mu.Lock()
	a.ctl.have = false
	a.ctl.mu.Unlock()
}

// banner returns the banner every page behind a session but a problem page
// (which has the navigation without the banner) shows while a control window
// is open or a paired passkey is new, or nil.
func (a *app) banner() *controlBanner {
	c, ok := a.controlPort()
	if !ok {
		return nil
	}
	st, err := a.controlStateNow(c)
	if err != nil {
		return nil
	}
	return bannerOf(st)
}

// bannerOf is the banner of a state, or nil when it has nothing to show.
func bannerOf(st ControlState) *controlBanner {
	var b controlBanner
	for i, d := range st.Desks {
		if i >= maxControlDesks {
			break
		}
		if d.Window == nil || !validPrincipal(d.Principal) {
			continue
		}
		b.Windows = append(b.Windows, bannerWindow{Principal: d.Principal, Account: d.Account, Epoch: d.Window.Epoch,
			Opened: d.Window.Opened, Leads: d.Window.Leads, Operations: d.Window.Operations, BrakeOff: d.BrakeOff})
	}
	for i, k := range st.Credentials {
		if i < maxControlKeys && k.New {
			b.NewKeys++
		}
	}
	if len(b.Windows) == 0 && b.NewKeys == 0 {
		return nil
	}
	return &b
}

// GateOffers is the last hello of a single pinned gate. These flags select
// links only. Each page and act still checks its own live port.
type GateOffers struct {
	Known, Control, Projects, Leads bool
}

func (o GateOffers) showDesk() bool { return !o.Known || o.Control }

func (o GateOffers) links(current string) *navView {
	return &navView{Current: current, Control: o.showDesk(), Projects: o.Projects, Leads: o.Leads}
}

// newNav is a page's navigation: its section, the offers learned so far,
// and the banner of an open control window.
func (a *app) newNav(current string, projects bool) *navView {
	return a.navWith(current, projects, a.banner)
}

// navWith is newNav for a page that has read the desk's state itself: banner
// gives the banner, and is asked only where the page may have one.
func (a *app) navWith(current string, projects bool, banner func() *controlBanner) *navView {
	if a.cfg.GateOffers != nil {
		offers := a.cfg.GateOffers()
		nav := offers.links(current)
		if offers.Known && offers.Control {
			nav.Banner = banner()
		}
		return nav
	}
	return &navView{Current: current, Projects: projects, Leads: current == navLeads || a.chatOffered(),
		Control: current == navControl || a.controlOffered(), Banner: banner()}
}

// controlData is the data of the desk page.
type controlData struct {
	Title string
	Now   time.Time
	// Note is one of the fixed words of controlNotes, or empty.
	Note  string
	State ControlState
	// Asks are the rows of the control cards that wait.
	Asks []askRow
	// Attention says the state holds something the owner should look at: a
	// desk that is locked or whose brake is off, or a new passkey.
	Attention bool
	Nav       *navView
}

// needsAttention reports whether a state holds something the owner should
// look at, beside the cards that wait.
func needsAttention(st ControlState) bool {
	return slices.ContainsFunc(st.Desks, func(d ControlDesk) bool { return d.Locked || d.BrakeOff }) ||
		slices.ContainsFunc(st.Credentials, func(c ControlCredential) bool { return c.New })
}

// controlNotes are the fixed words the desk page shows after an act, by the
// note the redirect carries.
var controlNotes = map[string]string{
	"closed":             "The window was closed.",
	"locked":             "The desk was locked. Its connections were ended.",
	"brake-off":          "The brake was switched off for this desk.",
	"target-unavailable": "That passkey is no longer available for removal.",
	"key-probation":      sayProbation,
	"stale":              "The window had changed. Nothing was done. Look at the desk again.",
	"busy":               "The desk is busy. Try again in a minute.",
	"unavailable":        "The desk cannot be reached. Nothing was done.",
	"failed":             "That could not be done. Look at the desk again.",
	"too-many":           "Too many acts in a minute. Wait a minute, then try again.",
}

// controlPage answers GET /control/: the control cards waiting, what needs the
// owner's attention, the desks and their windows, and the paired credentials
// with a notice for each new one.
func (a *app) controlPage(w http.ResponseWriter, r *http.Request, s Session) {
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
	st, err := c.ControlState(ctx)
	if err != nil {
		a.problem(w, r, readProblem(err))
		return
	}
	a.ctl.mu.Lock()
	a.ctl.at, a.ctl.have, a.ctl.state, a.ctl.err = a.cfg.Now(), true, st, nil
	a.ctl.mu.Unlock()
	// A desk whose name the app cannot draw is a desk the page cannot act on.
	desks := st.Desks[:0:0]
	for _, d := range st.Desks {
		if validPrincipal(d.Principal) {
			desks = append(desks, d)
		}
	}
	st.Desks = capRows(desks, maxControlDesks)
	st.Credentials = capRows(st.Credentials, maxControlKeys)
	now := a.cfg.Now()
	d := controlData{Title: pageTitles["control"], Now: now, State: st, Asks: askRows(st.Pending, now), Attention: needsAttention(st),
		Nav: a.newNav(navControl, a.projectsOffered.Load())}
	if !d.Nav.Control {
		a.problem(w, r, problemNotOffered)
		return
	}
	if n, ok := controlNotes[r.URL.Query().Get("note")]; ok {
		d.Note = n
	}
	a.render(w, "control", http.StatusOK, d)
}

// askRow is one control request that waits, as a list draws it: with the time
// of the page, from which "in 10 min" counts.
type askRow struct {
	ControlItem
	Now time.Time
}

// askRows are the rows of the control requests a page lists, each with its
// short code or, when the daemon gave none of that form, without.
func askRows(items []ControlItem, now time.Time) []askRow {
	var out []askRow
	for _, c := range capRows(items, maxControlPending) {
		c.Code = listCode(c.Code)
		out = append(out, askRow{c, now})
	}
	return out
}

func capRows[T any](rows []T, max int) []T {
	if len(rows) > max {
		return rows[:max]
	}
	return rows
}

// controlAct answers POST /control/act: one of the seat's acts on a desk.
// Each reduces what the desk can do, and needs the seat's login and nothing
// more; an unlock raises the unlock card, which is then decided as a card.
// The answer is a redirect, so that a reload never repeats the act.
func (a *app) controlAct(w http.ResponseWriter, r *http.Request, s Session) {
	c, ok := a.controlPort()
	if !ok {
		a.seeOther(w, controlPath, "unavailable")
		return
	}
	req := ControlActRequest{Credential: s.Credential, Act: r.PostForm.Get("act"), Principal: r.PostForm.Get("principal")}
	if req.Act != ControlActKeyRemove && !validPrincipal(req.Principal) {
		a.seeOther(w, controlPath, "failed")
		return
	}
	switch req.Act {
	case ControlActKeyRemove:
		req.RemoveKeyID = r.PostForm.Get("remove_key_id")
		if !validDisplayID(req.RemoveKeyID) || req.Principal != "" {
			a.seeOther(w, controlPath, "failed")
			return
		}
	case ControlActClose:
		n, err := strconv.Atoi(r.PostForm.Get("epoch"))
		if err != nil || n < 1 || n > maxControlCount || strconv.Itoa(n) != r.PostForm.Get("epoch") {
			a.seeOther(w, controlPath, "failed")
			return
		}
		req.Epoch = n
	case ControlActLock, ControlActBrakeOff, ControlActUnlock:
		// The epoch the banner's form carries is the close's; these name a
		// desk, not a window.
	default:
		a.seeOther(w, controlPath, "failed")
		return
	}
	if !a.controls.allow(s.Credential, a.cfg.Now()) {
		a.seeOther(w, controlPath, "too-many")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), daemonTimeout)
	defer cancel()
	res, err := c.ControlAct(ctx, req)
	a.controlForget()
	switch {
	case err == nil:
	case errors.Is(err, ErrKeyRevoked):
		a.endRevokedSessions(w, s)
		a.problem(w, r, problem{http.StatusForbidden, "Passkey revoked", sayRevoked})
		return
	case errors.Is(err, ErrControlStale) && req.Act == ControlActKeyRemove:
		a.seeOther(w, controlPath, "target-unavailable")
		return
	case errors.Is(err, ErrKeyProbation) && req.Act == ControlActKeyRemove:
		a.seeOther(w, controlPath, "key-probation")
		return
	case errors.Is(err, ErrControlStale):
		a.seeOther(w, controlPath, "stale")
		return
	case errors.Is(err, ErrBusy):
		a.seeOther(w, controlPath, "busy")
		return
	case errors.Is(err, ErrDaemonUnavailable), errors.Is(err, ErrNotOffered):
		a.seeOther(w, controlPath, "unavailable")
		return
	default:
		a.seeOther(w, controlPath, "failed")
		return
	}
	if req.Act == ControlActUnlock || req.Act == ControlActKeyRemove {
		if validControlID(res.Card) {
			a.seeOther(w, cardHref(res.Card), "")
			return
		}
		a.seeOther(w, controlPath, "failed")
		return
	}
	a.seeOther(w, controlPath, controlDone[req.Act])
}

// controlDone is the note of each act that ends in the desk page.
var controlDone = map[string]string{ControlActClose: "closed", ControlActLock: "locked", ControlActBrakeOff: "brake-off"}

// maxControlCount is the most any count the control pages take from a form.
const maxControlCount = 1 << 20
