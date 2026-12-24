package seatapp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Lead is text a lead wrote, or that may hold bytes a lead wrote: a path, a
// ref's name, a line of the plan, the lead's note. It has no exported field;
// a page shows it only through [Text] (the template function "lead"), and
// printing it with the fmt package, as a template does with a value that is
// not a string, gives Text's output too. Make one with [NewLead].
//
// The port fills it with the text as the card model lets it out: escaped by
// the lead-text escaping the desk console uses, so that a path shows the same
// on the phone as at the desk. Text then shows that as plain text.
type Lead struct {
	s *string
}

// NewLead wraps text a lead wrote. Empty text is the zero Lead.
func NewLead(s string) Lead {
	if s == "" {
		return Lead{}
	}
	return Lead{s: &s}
}

func (l Lead) str() string {
	if l.s == nil {
		return ""
	}
	return *l.s
}

// Empty reports whether the text is empty.
func (l Lead) Empty() bool { return l.str() == "" }

// maxLeadShown is how much of a Lead fmt shows, in characters.
const maxLeadShown = 1024

// Format writes the text through [Text], whatever the verb.
func (l Lead) Format(f fmt.State, _ rune) {
	io.WriteString(f, Text(l.str(), maxLeadShown))
}

// Listing is what the card list shows: the daemon's owner.list.
type Listing struct {
	// Pending are the cards that wait for a decision, oldest first.
	Pending []Item
	// Recent are the latest decisions and outcomes, newest first.
	Recent []Recent
	// NotListed is how many pending cards were left out because the list
	// did not fit.
	NotListed int64
}

// Item is one pending card in the list. Every string is the daemon's, and
// the app shows it with [Text].
type Item struct {
	ID, Project, Verb, Feature string
	Asked, Expires             time.Time
	// Held is the mark "decided past the limit".
	Held bool
	// BindingSHA256 is the binding's digest when the daemon's listing
	// carries one, and BindingTag the four display words for it; both are
	// empty when it does not.
	BindingSHA256, BindingTag string
}

// Recent is one decided or ended card in the list.
type Recent struct {
	ID, Project, Verb, Feature string
	// State is the record's state, and Line what happened, in the host's
	// words.
	State, Line string
	At          time.Time
}

// Card is one card as the phone shows it, built by the port from the
// record's bytes with the card model (package seatlink): the app never takes
// a card rendered elsewhere. Strings other than [Lead] are the host's, and
// the app shows them with [Text] all the same.
type Card struct {
	ID, Project, Role string
	// Verb is the verb, Feature the feature's name of a feature finish,
	// Target the branch it merges into, and Class the verb's class.
	Verb, Feature, Target, Class string
	Asked, Expires               time.Time
	// BindingSHA256 is the digest of the binding the card shows.
	BindingSHA256 string
	// BindingTag holds the four display words for the digest, or is empty
	// when the digest has no tag.
	BindingTag string
	// State is the record's state, empty while it is pending; Line is the
	// host's line about what came after; Ended says it can no longer be
	// decided; Held is the mark "decided past the limit"; Refused says the
	// card exists because a run refused.
	State, Line          string
	Ended, Held, Refused bool
	// OnItsWay is the mark of a card whose decision the daemon's journal
	// holds and the door has not taken yet: no other decision of it is
	// taken meanwhile.
	OnItsWay bool
	// Plan is the plan text, line by line.
	Plan []Lead
	// Refs are the refs the approval would move or delete.
	Refs []Ref
	// Diff is the diff summary, nil for a prune.
	Diff *Diff
	// Lists are the four lists of the summary.
	Lists []List
	// Flagged are the paths that each need their own sign-off.
	Flagged []Flagged
	// Evidence are the host's records the approval rests on.
	Evidence []Evidence
	// Note is the lead's note, line by line: lead-stated, not checked.
	Note []Lead
	// Differs is the "differs from an earlier card" block, or nil.
	Differs *Differs
	// DiffersRefused is the host's line when the earlier card could not be
	// compared.
	DiffersRefused string

	// controlWhole is set for the stand-in of a control card in the
	// session's readings (see ControlCard.asCard): the parts shown whole,
	// all or none.
	controlWhole *Whole
}

// Ref is one ref line of a card.
type Ref struct {
	Kind     string
	Ref      Lead
	Old, New string
	Deletes  bool
	// MergedInto says where the commits of a branch a prune deletes stay
	// reachable: the branch and its tip. Only a delete has it.
	MergedInto *MergedInto
}

// MergedInto names the branch, and its tip, that holds the commits of a
// branch a prune deletes.
type MergedInto struct {
	Ref Lead
	Tip string
}

// Diff is a card's diff summary and its rows.
type Diff struct {
	Files, Added, Removed, NewBytes int64
	// Truncated says the rows are only the first part of the path list;
	// the whole list is read in pages.
	Truncated bool
	Rows      []PathRow
}

// PathRow is one changed path.
type PathRow struct {
	Path           Lead
	Status         string
	Added, Removed int64
}

// List is one of the summary's four lists.
type List struct {
	Label string
	Paths []Lead
}

// Flagged is one flagged path.
type Flagged struct {
	Kind, Reason  string
	Path, Pattern Lead
}

// Evidence names one record the approval rests on.
type Evidence struct {
	Kind, RecordID string
}

// Differs is how a card differs from an earlier card the owner read.
type Differs struct {
	EarlierID string
	ReadAt    time.Time
	// Lines are the host's lines on what moved.
	Lines []string
	// PathsAdded and PathsRemoved are the paths this card has and the
	// earlier had not, and the other way round; Partial says that either
	// list may miss paths.
	PathsAdded, PathsRemoved []Lead
	Partial                  bool
	// RefsAdded and RefsRemoved are the same for the refs.
	RefsAdded, RefsRemoved []Lead
}

// PathsPage is one page of a card's whole path list.
type PathsPage struct {
	// N is the page's number, from 0, and Pages how many there are.
	N, Pages int
	// Review is the review digest the page is of, the card's when it was
	// read; the session's reading keeps it with the page.
	Review string
	Rows   []PathRow
}

// The errors of the reads of a Daemon that the app tells apart.
var (
	// ErrNoCard says that the daemon has no card of this id.
	ErrNoCard = errors.New("seatapp: no card of this id")
	// ErrCardChanged says that the card's review changed while it was read.
	ErrCardChanged = errors.New("seatapp: the card changed")
	// ErrTooLarge says that the answer does not fit the gate's frame, or,
	// for a decision, that its words do not fit the gate's cap on them
	// once on the wire; a decision too large is not sent.
	ErrTooLarge = errors.New("seatapp: too large for the phone")
)

// The limits of the reads.
const (
	// readRequests and readWindow bound the reads of one credential's
	// sessions. A read may ask the gate more than once (the first page of a
	// card's path list asks twice when the card was not shown), so they do
	// not bound the gate's calls: the port counts every call it sends, and
	// keeps the reads of all sessions to their own room there (package
	// seatlink: 12 calls in 80 seconds); a read past it is the problem "The
	// desk is busy".
	readRequests = 20
	readWindow   = time.Minute
	// maxPage is the highest page number asked for.
	maxPage = 1<<16 - 1
	// maxCardID is the longest card id: "ap-" and 48 characters.
	maxCardID = 3 + 48
)

// validCardID reports whether s is a card's id: "ap-" (a Qargi approval) or
// "cc-" (a control card of the desk) and 1 to 48 lower-case letters, digits and dashes, starting with a letter or digit, as the record
// package says. An id that is not one is not asked of the daemon.
func validCardID(s string) bool {
	if len(s) < 4 || len(s) > maxCardID || (s[:3] != "ap-" && s[:3] != ControlID) || s[3] == '-' {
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

// cardHref is the address of a card's page.
func cardHref(id string) string {
	if !validCardID(id) {
		return cardsPath
	}
	return cardsPath + id
}

// pathsHref is the address of page n of a card's path list.
func pathsHref(id string, n int) string {
	if !validCardID(id) || n < 0 || n > maxPage {
		return cardsPath
	}
	return cardsPath + id + "/paths/" + strconv.Itoa(n)
}

// cardsPath is the card list.
const cardsPath = "/cards/"

// problem is a page that says why the page asked for cannot be shown, with
// its status.
type problem struct {
	status  int
	title   string
	message string
}

// The problems of the card pages, each with fixed words.
var (
	problemNoCard      = problem{http.StatusNotFound, "No such card", "The desk has no card of this name. It may have ended. Look at the list again."}
	problemChanged     = problem{http.StatusConflict, "The card changed", "The card changed while it was read. Open it again."}
	problemTooLarge    = problem{http.StatusRequestEntityTooLarge, "Too large for the phone", "This is too large for this phone. Read it at the desk."}
	problemUnavailable = problem{http.StatusServiceUnavailable, "The desk cannot be reached", "The desk cannot be reached. Try again in a moment."}
	problemNotOffered  = problem{http.StatusServiceUnavailable, "Cards are not offered", "The desk does not show its cards on the phone now."}
	problemBusy        = problem{http.StatusServiceUnavailable, "The desk is busy", "The desk is busy. Try again in a minute."}
	problemTooMany     = problem{http.StatusTooManyRequests, "Too many reads", "This phone read too many pages in a minute. Wait a minute, then try again."}
	problemFailed      = problem{http.StatusBadGateway, "Something went wrong", "This could not be read. Look at the list again, or read it at the desk."}
	problemNotFound    = problem{http.StatusNotFound, "Not found", "There is no such page."}
)

// readProblem maps an error of the reads to its problem.
func readProblem(err error) problem {
	switch {
	case errors.Is(err, ErrNoCard):
		return problemNoCard
	case errors.Is(err, ErrCardChanged):
		return problemChanged
	case errors.Is(err, ErrTooLarge):
		return problemTooLarge
	case errors.Is(err, ErrNotOffered):
		return problemNotOffered
	case errors.Is(err, ErrBusy):
		return problemBusy
	case errors.Is(err, ErrDaemonUnavailable):
		return problemUnavailable
	}
	return problemFailed
}

// The data of the card pages. Each has the Title the layout shows.
type (
	cardsData struct {
		Title   string
		Now     time.Time
		Listing Listing
		// Watch is the watcher's version taken before the page's read.
		Watch watchPage
		// Push says the app has a PushPort: the page then offers the
		// notices' controls and links the web app manifest.
		Push bool
		// Projects is the part of the new projects, and Genesis says the
		// page shows it: the daemon runs the interview.
		Projects projectsPart
		Genesis  bool
		Nav      *navView
	}
	cardData struct {
		Title string
		Now   time.Time
		Card  Card
		// RPID is the passkey's relying party, for the decide form.
		RPID string
		// Offer is what the decide form offers, and Decide says the page
		// holds the form: the card is pending and approve or deny is
		// offered. Form is the id of this page's form, which a tap names.
		// Unsettled says the page's read was made while a decision of the
		// card was on its way, or began before an unsettled decision of the
		// card was sent or its answer lost: it may show the card as it was
		// before, so it holds no form and asks to look again.
		Offer     Offer
		Decide    bool
		Form      string
		Unsettled bool
		// Watch is the watcher's version taken before the page's read, with
		// the card and binding the page shows.
		Watch watchPage
		Nav   *navView
	}
	pathsData struct {
		Title string
		ID    string
		Page  PathsPage
		// Cut says that a path of the page is too long to be shown whole,
		// so the page does not count as read.
		Cut bool
		// Number is the page's number from 1; Prev, Next and Back are the
		// app's own addresses, empty when there is none.
		Number           int
		Prev, Next, Back string
		Nav              *navView
	}
	// problemData is a problem page's. Nav is the row of links while the
	// session of the request is live, and nil without one (see problemNav).
	problemData struct {
		Title   string
		Message string
		// StandIn is set by the chat pages alone, for a problem of the
		// trial's samples: the page shows the chat's banner (standin-chat).
		StandIn bool
		Retry   bool
		Nav     *navView
	}
)

// read checks a session's bound of reads, and gives the context of a call.
// It answers the problem and returns false when the bound is met.
func (a *app) read(w http.ResponseWriter, r *http.Request, s Session) (context.Context, context.CancelFunc, bool) {
	if !a.reads.allow(s.Credential, a.cfg.Now()) {
		a.problem(w, r, problemTooMany)
		return nil, nil, false
	}
	ctx, cancel := context.WithTimeout(r.Context(), daemonTimeout)
	return ctx, cancel, true
}

// cardList answers GET /cards/: the pending cards and the recent ones.
func (a *app) cardList(w http.ResponseWriter, r *http.Request, s Session) {
	ctx, cancel, ok := a.read(w, r, s)
	if !ok {
		return
	}
	defer cancel()
	// The watcher's version first: a change after it, before the read, is
	// then a page whose first poll says "changed".
	wp := a.watchVersion()
	l, err := a.cfg.Daemon.List(ctx)
	if err != nil {
		a.problem(w, r, readProblem(err))
		return
	}
	d := cardsData{Title: pageTitles["cards"], Now: a.cfg.Now(), Listing: l, Watch: wp, Push: a.push != nil}
	// The new projects, when the daemon runs the interview: a list that
	// cannot be read leaves the start offered and says so.
	d.Projects, d.Genesis = a.listProjects(ctx)
	a.projectsOffered.Store(d.Genesis)
	d.Nav = a.newNav(navCards, d.Genesis)
	a.render(w, "cards", http.StatusOK, d)
}

// cardPage answers GET /cards/{id}: one card, read-only.
func (a *app) cardPage(w http.ResponseWriter, r *http.Request, s Session) {
	id := r.PathValue("id")
	if !validCardID(id) {
		a.problem(w, r, problemNotFound)
		return
	}
	if validControlID(id) {
		a.controlCardPage(w, r, s, id)
		return
	}
	ctx, cancel, ok := a.read(w, r, s)
	if !ok {
		return
	}
	defer cancel()
	since := a.sess.begin()
	wp := a.watchVersion()
	c, err := a.cfg.Daemon.Show(ctx, id)
	if err != nil {
		a.problem(w, r, readProblem(err))
		return
	}
	if c.ID != id {
		a.problem(w, r, problemFailed)
		return
	}
	now := a.cfg.Now()
	d := cardData{Title: pageTitles["card"], Now: now, Card: c, RPID: a.cfg.RPID, Watch: wp.still(), Nav: a.cardsNav()}
	if !c.Ended && (c.State == "" || c.State == "pending") {
		// Only a pending card can change under its page: a decided, ended
		// or expired one is not in the pending set, so a page that named
		// it would be told "gone" for a card that moved long ago, or by
		// this session's own decision.
		d.Watch = wp.withCard(c.ID, c.BindingSHA256)
	}
	// The page is the session's reading of the card: a lost answer is
	// settled by it, once the page was written. The decide form is the
	// page's only when the card is pending and the card model offers
	// approve or deny.
	reading, fresh := a.sess.peek(s.key, c, now, since)
	d.Unsettled = !fresh
	if fresh && !c.Ended && !c.OnItsWay && (c.State == "" || c.State == "pending") {
		d.Offer = a.cfg.Daemon.Offer(id, c.BindingSHA256, reading, now)
		d.Decide = (d.Offer.Approve || d.Offer.Deny) && !d.Offer.Inhibited
	}
	var form pageForm
	if d.Decide {
		// Each page's form has an id of its own, kept with the binding the
		// page shows, so that a tap is taken only for the card its page
		// showed. Without one the page has no form.
		fid, err := newFormID(a.cfg.Random)
		if err != nil {
			d.Decide = false
		} else {
			form = pageForm{id: fid, binding: c.BindingSHA256}
			d.Form = fid
		}
	}
	if d.Decide {
		// The one page that asks the phone for a decision's assertion.
		w.Header().Set("Permissions-Policy", permissionsPolicy("(self)"))
	}
	// Only a page that was written is a read of the card: then the read is
	// noted, with its form, unless a decision of the card was sent or its
	// answer lost since the read began (opened checks again). A page that
	// was not written, or a read that went stale meanwhile, notes nothing,
	// so its form, if it got one, is not taken.
	if a.render(w, "card", http.StatusOK, d) && fresh {
		a.sess.opened(s.key, c, now, since, form)
	}
}

// pathsPage answers GET /cards/{id}/paths/{n}: a page of a card's whole path
// list.
func (a *app) pathsPage(w http.ResponseWriter, r *http.Request, s Session) {
	id := r.PathValue("id")
	n, err := strconv.Atoi(r.PathValue("n"))
	if !validCardID(id) || err != nil || n < 0 || n > maxPage || strconv.Itoa(n) != r.PathValue("n") {
		a.problem(w, r, problemNotFound)
		return
	}
	ctx, cancel, ok := a.read(w, r, s)
	if !ok {
		return
	}
	defer cancel()
	p, err := a.cfg.Daemon.Pages(ctx, id, n)
	if err != nil {
		a.problem(w, r, readProblem(err))
		return
	}
	if p.N != n || p.Pages < 1 || p.N >= p.Pages || p.Review == "" {
		a.problem(w, r, problemFailed)
		return
	}
	// A page counts as read only when it showed every path whole, and
	// only once it was written.
	d := pathsData{Title: pageTitles["paths"], ID: id, Page: p, Number: n + 1, Back: cardHref(id), Cut: !rowsWhole(p.Rows), Nav: a.cardsNav()}
	if n > 0 {
		d.Prev = pathsHref(id, n-1)
	}
	if n+1 < p.Pages {
		d.Next = pathsHref(id, n+1)
	}
	if a.render(w, "paths", http.StatusOK, d) && !d.Cut {
		a.sess.readPage(s.key, id, n, p.Pages, p.Review)
	}
}

// problem answers a problem page.
func (a *app) problem(w http.ResponseWriter, r *http.Request, p problem) {
	a.problemBanner(w, r, p, false)
}

func (a *app) problemBanner(w http.ResponseWriter, r *http.Request, p problem, standIn bool) {
	d := p.view(r)
	d.StandIn = standIn
	d.Nav = a.problemNav(r)
	a.render(w, "problem", p.status, d)
}

// problemNav is the row of links of a problem page: nil without a live
// session, or for an address of no section. It is built from what the app
// already knows, the gate's last hello or the ports' offers, so a problem
// page calls no port for it and has no banner (newNav may read the desk's
// state for one). The session is only looked at: a page that failed does not
// extend it. The section comes from the address and not from the route's
// pattern, which is empty for an address the guard refuses before the mux.
func (a *app) problemNav(r *http.Request) *navView {
	if _, _, live := a.sess.look(cookieValue(r, SessionCookie+a.cookieSuffix)); !live {
		return nil
	}
	var section string
	switch p := r.URL.Path; {
	case strings.HasPrefix(p, cardsPath):
		section = navCards
	case strings.HasPrefix(p, projectsPath):
		section = navProjects
	case strings.HasPrefix(p, "/leads/"):
		section = navLeads
	case strings.HasPrefix(p, controlPath):
		section = navControl
	default:
		return nil
	}
	if a.cfg.GateOffers != nil {
		return a.cfg.GateOffers().links(section)
	}
	return &navView{Current: section, Projects: a.projectsOffered.Load(), Leads: a.chatOffered(), Control: a.controlOffered()}
}

func (p problem) view(r *http.Request) problemData {
	retry := r.Method == http.MethodGet && (p == problemChanged || p == problemChatChanged || p == problemBusy || p == problemUnavailable || p.status == http.StatusTooManyRequests)
	return problemData{Title: p.title, Message: p.message, Retry: retry}
}
