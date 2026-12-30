package seatapp

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// waitingItem is a project card that waits, and heldItem one that waits with
// the mark "decided past the limit".
func waitingItem() Item {
	return Item{ID: "ap-20261122-0007", Project: "ataniq", Verb: "feature finish", Feature: "seat-glue",
		Asked: ctlTime("11:00:00"), Expires: ctlTime("15:00:00"), BindingTag: "marsh candle koala lotus"}
}

func heldItem() Item {
	it := waitingItem()
	it.ID, it.Verb, it.Feature, it.BindingTag, it.Held = "ap-20261122-0008", "prune", "", "", true
	return it
}

// recentItem is a record of the given state.
func recentItem(id, state string) Recent {
	return Recent{ID: id, Project: "ataniq", Verb: "prune", State: state, Line: "what the host says", At: ctlTime("09:00:00")}
}

// nowLines is what the Now page says of its two sources, what needs attention
// and what is recent: the lines after its heading and its time, to the rest of
// the page.
func nowLines(t *testing.T, page string) []string {
	t.Helper()
	lines := deskLines(t, page)
	end := slices.Index(lines, "Approve or deny on the card's own page, or at the desk.")
	if len(lines) < 2 || lines[0] != "Now" || lines[1] != "Page made 2026-11-22 12:00 UTC" || end < 0 {
		t.Fatalf("not the Now page: %q", lines)
	}
	return lines[2:end]
}

const (
	sayRecords   = "The latest records this machine gave. Desk requests have no history here."
	sayStandIn   = "STAND-IN Scratch only: the desk runs a stand-in door on scratch state. Nothing here is a real approval."
	sayNotDesk   = "Desk requests are not offered by this machine."
	sayNotCards  = "Cards are not offered by this machine. The desk does not show its cards on the phone now."
	sayRetry     = "Try this page again"
	sayNoDesk    = " This does not mean that none waits."
	sayNoCards   = " This does not mean that none waits or is held."
	cannotReach  = "The desk cannot be reached. Try again in a moment."
	sayDeskAge   = "Read at most about 25 seconds before this page was made. New desk requests do not appear by themselves."
	nothingWaits = "Nothing was waiting at about 2026-11-22 12:00 UTC."
)

// TestNowPageSources: the page for every pair of results of its two sources,
// whole. Each source says its own result, whatever the other's is: its count
// and its rows, that none waits, that it is unavailable, or that this machine
// does not offer it. "Nothing was waiting" stands only over two that are empty, with
// the time of the page, and a desk source that answered says, whatever it holds,
// that the page does not follow it.
// The page is a page as soon as one source answered; when none did, it is the
// same page with the status of the failure.
func TestNowPageSources(t *testing.T) {
	desks := []struct {
		name string
		set  func(*fakeControl)
		want []string
	}{
		{"rows", func(f *fakeControl) { f.state = fullDeskState() }, []string{"# Desk requests 2 waiting", sayDeskAge,
			"start request", "R2D-9XK", "Desk desk:owner", "Asked 2026-11-22 11:55 UTC", "Ends 2026-11-22 12:10 UTC, in 10 min",
			"key-remove request", "W4N-7TB", "Asked 2026-11-22 11:58 UTC", "Ends 2026-11-22 12:03 UTC, in 3 min"}},
		{"none", func(f *fakeControl) { f.state = ControlState{} }, []string{"# Desk requests none waiting", sayDeskAge}},
		{"unavailable", func(f *fakeControl) { f.stateErr = ErrDaemonUnavailable }, []string{"# Desk requests unavailable", cannotReach + sayNoDesk}},
		{"not offered", func(f *fakeControl) { f.stateErr = ErrNotOffered }, []string{"# Desk requests not offered", sayNotDesk}},
	}
	projects := []struct {
		name string
		set  func(*fakeDaemon)
		want []string
		// recent is the recent part.
		recent []string
	}{
		{"rows", func(d *fakeDaemon) {
			d.listing = Listing{Pending: []Item{waitingItem()}, Recent: []Recent{recentItem("ap-20261121-0003", "denied")}, NotListed: 2}
		}, []string{"# Project cards 3 waiting", sayStandIn,
			"ataniq · feature finish seat-glue", "Asked 2026-11-22 11:00 UTC", "Ends 2026-11-22 15:00 UTC, in 3 h", "marsh candle koala lotus", "ap-20261122-0007",
			"2 more waiting cards are not listed here. Read them at the desk."},
			[]string{"# Recent activity", sayRecords, "ataniq · prune", "ap-20261121-0003. denied, 2026-11-22 09:00 UTC.", "what the host says"}},
		{"none", func(d *fakeDaemon) { d.listing = Listing{} }, []string{"# Project cards none waiting", sayStandIn},
			[]string{"# Recent activity", sayRecords, "Nothing recent."}},
		{"unavailable", func(d *fakeDaemon) { d.readErr = ErrDaemonUnavailable }, []string{"# Project cards unavailable", cannotReach + sayNoCards},
			[]string{"# Recent activity unavailable"}},
		{"not offered", func(d *fakeDaemon) { d.readErr = ErrNotOffered }, []string{"# Project cards not offered", sayNotCards}, nil},
	}
	for _, desk := range desks {
		for _, project := range projects {
			t.Run("desk "+desk.name+", project "+project.name, func(t *testing.T) {
				f := &fakeControl{offered: true}
				desk.set(f)
				r := newRig(t, withControl(f))
				project.set(r.daemon)
				w := r.getWith(cardsPath, r.login(t))

				var want []string
				if desk.name == "none" && project.name == "none" {
					want = append(want, nothingWaits)
				}
				want = append(append(want, desk.want...), project.want...)
				if desk.name == "unavailable" || project.name == "unavailable" {
					want = append(want, sayRetry)
				}
				recent := slices.Clone(project.recent)
				if desk.name == "not offered" {
					// Nothing is said of the history of what is not there.
					for i := range recent {
						recent[i] = strings.TrimSuffix(recent[i], " Desk requests have no history here.")
					}
				}
				wantLines(t, "the page", nowLines(t, w.Body.String()), append(want, recent...))

				status := http.StatusOK
				if answered := func(s string) bool { return s == "rows" || s == "none" }; !answered(desk.name) && !answered(project.name) {
					status = http.StatusServiceUnavailable
				}
				if w.Code != status {
					t.Errorf("HTTP %d, want %d", w.Code, status)
				}
				checkHeaders(t, "the page", w)
				for _, f := range append(checkNav(w.Body.String()), inspectPage(w.Body.String(), withNav("a", "a#retry", "a#banner-desk", "form", "input", "button", "button#logout"), false)...) {
					t.Error(f)
				}
			})
		}
	}
}

// TestNowPageUnavailable: every way a source can fail is unavailable, with the
// seat's fixed words for it and never the error's, and nothing of it reads as
// empty. The other source still shows.
func TestNowPageUnavailable(t *testing.T) {
	for _, tc := range []struct {
		err   error
		words string
		retry bool
	}{
		{ErrDaemonUnavailable, cannotReach, true},
		{ErrBusy, "The desk is busy. Try again in a minute.", true},
		{ErrTooLarge, "This is too large for this phone. Read it at the desk.", false},
		{errors.New("a text <i>of the daemon</i>"), "This could not be read. Look at the list again, or read it at the desk.", false},
	} {
		r, f, s := controlRig(t, openWindowState())
		r.daemon.listing = Listing{Pending: []Item{waitingItem()}}
		r.daemon.readErr = tc.err
		page := r.body(t, cardsPath, s)
		lines := nowLines(t, page)
		if !slices.Contains(lines, "# Desk requests 1 waiting") || !slices.Contains(lines, "R2D-9XK") || !slices.Contains(lines, tc.words+sayNoCards) {
			t.Errorf("%v on the cards: %q", tc.err, lines)
		}
		if strings.Contains(page, waitingItem().ID) || slices.Contains(lines, sayRetry) != tc.retry {
			t.Errorf("%v on the cards: a row of a list that failed, or the offer to try again is not %t", tc.err, tc.retry)
		}

		r.daemon.readErr, f.stateErr = nil, tc.err
		r.clock.Advance(controlFresh)
		page = r.getWith(cardsPath, s).Body.String()
		lines = deskLines(t, page)
		if !slices.Contains(lines, "# Project cards 1 waiting") || !slices.Contains(lines, waitingItem().ID) || !slices.Contains(lines, tc.words+sayNoDesk) {
			t.Errorf("%v on the desk: %q", tc.err, lines)
		}
		if strings.Contains(page, ctlStartID) || strings.Contains(page, "R2D") || strings.Contains(page, `id="control-banner"`) || slices.Contains(lines, sayRetry) != tc.retry {
			t.Errorf("%v on the desk: a row or the strip of a state that failed, or the offer to try again is not %t", tc.err, tc.retry)
		}
		if strings.Contains(page, "of the daemon") {
			t.Errorf("%v: the error's text is shown", tc.err)
		}
	}
}

// TestNowPageDeskOffer: what the page says of the desk while its port offers
// nothing. A hello that lists no control says that this machine has none; a
// link that is down, or no hello yet, is unavailable. Without a hello the
// answer about the cards tells whether the link is up.
func TestNowPageDeskOffer(t *testing.T) {
	none, gone := "# Desk requests not offered", "# Desk requests unavailable"
	for _, tc := range []struct {
		name    string
		offers  *GateOffers
		offered bool
		listErr error
		want    string
		reads   int
	}{
		{"a gate without control", &GateOffers{Known: true}, false, nil, none, 0},
		{"a gate without control, the link down", &GateOffers{Known: true}, false, ErrDaemonUnavailable, none, 0},
		{"a gate with control, the link down", &GateOffers{Known: true, Control: true}, false, ErrDaemonUnavailable, gone, 0},
		{"a gate with control, the link just lost", &GateOffers{Known: true, Control: true}, false, nil, gone, 0},
		{"no hello yet", &GateOffers{}, false, ErrDaemonUnavailable, gone, 0},
		{"a gate with control", &GateOffers{Known: true, Control: true}, true, nil, "# Desk requests 1 waiting", 1},
		{"no gate, the link up", nil, false, nil, none, 0},
		{"no gate, the link up for no cards", nil, false, ErrNotOffered, none, 0},
		{"no gate, the link down", nil, false, ErrDaemonUnavailable, gone, 0},
		{"no gate, the cards busy", nil, false, ErrBusy, gone, 0},
	} {
		f := &fakeControl{offered: tc.offered, state: openWindowState()}
		r := newRig(t, withControl(f), func(c *Config) {
			if tc.offers != nil {
				c.GateOffers = func() GateOffers { return *tc.offers }
			}
		})
		r.daemon.readErr = tc.listErr
		page := r.getWith(cardsPath, r.login(t)).Body.String()
		if lines := deskLines(t, page); !slices.Contains(lines, tc.want) {
			t.Errorf("%s: no %q in %q", tc.name, tc.want, lines)
		}
		if n := f.stateReads(); n != tc.reads {
			t.Errorf("%s: the state was read %d times, want %d", tc.name, n, tc.reads)
		}
	}
}

// slowDaemon is a daemon whose two sources of the Now page wait as told before
// they answer.
type slowDaemon struct {
	Daemon
	Control
	*fakeGenesis
	list, state func(context.Context)
}

func (d slowDaemon) List(ctx context.Context) (Listing, error) {
	d.list(ctx)
	if ctx.Err() != nil {
		return Listing{}, ErrDaemonUnavailable
	}
	return d.Daemon.List(ctx)
}

func (d slowDaemon) ControlState(ctx context.Context) (ControlState, error) {
	d.state(ctx)
	if ctx.Err() != nil {
		return ControlState{}, ErrDaemonUnavailable
	}
	return d.Control.ControlState(ctx)
}

// TestNowPageHangingSource: a source that never answers is unavailable when
// the time of one read is over, whether it heeds the end of its time or not,
// and the other source shows. The page waits for one read's time, however many
// hang: no longer than it did for the first of them alone.
func TestNowPageHangingSource(t *testing.T) {
	now := func(context.Context) {}
	heeds := func(ctx context.Context) { <-ctx.Done() }
	for _, tc := range []struct {
		name       string
		list, desk bool
		deaf       bool
		wait       time.Duration
		status     int
	}{
		{"none", false, false, false, 0, 200},
		{"the cards", true, false, false, daemonTimeout, 200},
		{"the desk", false, true, false, daemonTimeout, 200},
		{"both", true, true, false, daemonTimeout, 503},
		{"the cards, deaf", true, false, true, daemonTimeout, 200},
		{"the desk, deaf", false, true, true, daemonTimeout, 200},
		{"both, deaf", true, true, true, daemonTimeout, 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				release := make(chan struct{})
				defer close(release)
				// The answer that waited beside a read that hung is taken each
				// time, not by chance.
				for range 8 {
					hang := heeds
					if tc.deaf {
						hang = func(context.Context) { <-release }
					}
					d := slowDaemon{list: now, state: now}
					if tc.list {
						d.list = hang
					}
					if tc.desk {
						d.state = hang
					}
					f := &fakeControl{offered: true, state: openWindowState()}
					r := newRig(t, func(c *Config) {
						d.Daemon, d.Control, d.fakeGenesis = c.Daemon, f, &fakeGenesis{}
						c.Daemon = d
					})
					r.daemon.listing = Listing{Pending: []Item{waitingItem()}}
					s := r.login(t)
					start := time.Now()
					w := r.getWith(cardsPath, s)
					if took := time.Since(start); took != tc.wait {
						t.Errorf("the page took %v, want %v", took, tc.wait)
					}
					if w.Code != tc.status {
						t.Errorf("HTTP %d, want %d", w.Code, tc.status)
					}
					page := plain(w.Body.String())
					for name, hangs := range map[string]bool{"Project cards ": tc.list, "Desk requests ": tc.desk} {
						want := name + "1 waiting\n"
						if hangs {
							want = name + "unavailable\n"
						}
						if !strings.Contains(page, want) {
							t.Errorf("the page lacks %q", want)
						}
					}
					// What is not hanging is not held up by it.
					if !strings.Contains(page, "Projects in progress") {
						t.Error("the projects in progress are not listed")
					}
				}
			})
		})
	}
}

// TestNowPageReadsTheStateOnce: the desk's requests and the strip above the
// page come from one read of the state, which is kept as long as the strip's
// always was; and what is kept is what was read: an empty state stays empty,
// and a failure stays one.
func TestNowPageReadsTheStateOnce(t *testing.T) {
	r, f, s := controlRig(t, openWindowState())
	for i := range 2 {
		page := r.body(t, cardsPath, s)
		wantAll(t, "the page", page, `id="control-banner"`, `href="/cards/`+ctlStartID+`"`)
		if n := f.stateReads(); n != 1 {
			t.Errorf("page %d: the state was read %d times, want once", i+1, n)
		}
	}
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"an empty state", nil, "# Desk requests none waiting"},
		{"a failure", ErrBusy, "# Desk requests unavailable"},
	} {
		r, f, s := controlRig(t, ControlState{})
		f.stateErr = tc.err
		for i := range 2 {
			if lines := deskLines(t, r.body(t, cardsPath, s)); !slices.Contains(lines, tc.want) {
				t.Errorf("%s, page %d: no %q in %q", tc.name, i+1, tc.want, lines)
			}
		}
		if n := f.stateReads(); n != 1 {
			t.Errorf("%s: the state was read %d times, want once", tc.name, n)
		}
	}
}

// TestNowPageAfterADecision: once a control card was decided on the phone, the
// next page reads the state again and does not list the card, although the state
// kept from before is still fresh; so too when the answer to the decision was an
// error, which can leave it taken. The decision of a project card drops nothing.
func TestNowPageAfterADecision(t *testing.T) {
	for _, tc := range []struct {
		name, card string
		err        error
		reads      int
	}{
		{"a control card", ctlStartID, nil, 2},
		{"a control card, no answer", ctlStartID, ErrOutcomeUnknown, 2},
		{"a project card", testCardID, nil, 1},
	} {
		r, f, s := controlRig(t, openWindowState())
		r.daemon.card = sampleCard()
		if lines := deskLines(t, r.body(t, cardsPath, s)); !slices.Contains(lines, "R2D-9XK") {
			t.Fatalf("%s: the request does not wait: %q", tc.name, lines)
		}
		r.body(t, "/cards/"+tc.card, s)
		id := r.challengeOf(t, s, `{"card":"`+tc.card+`","action":"deny","signed_off":[],"reason":""}`)
		r.daemon.mu.Lock()
		r.daemon.decideErr = tc.err
		r.daemon.mu.Unlock()
		r.postWith("/api/decide", decideBodyOf(id, testCredentialID), s)
		if _, sent := r.daemon.decideCounts(); sent != 1 {
			t.Fatalf("%s: %d decisions sent", tc.name, sent)
		}
		f.mu.Lock()
		f.state.Pending = nil
		f.mu.Unlock()
		lines := deskLines(t, r.body(t, cardsPath, s))
		if waits := slices.Contains(lines, "R2D-9XK"); waits != (tc.reads == 1) || slices.Contains(lines, "# Desk requests none waiting") == waits {
			t.Errorf("%s: the page after it: %q", tc.name, lines)
		}
		if n := f.stateReads(); n != tc.reads {
			t.Errorf("%s: the state was read %d times, want %d", tc.name, n, tc.reads)
		}
	}
}

// TestNowPageNeedsAttention: a held card and a record whose outcome is not
// known stand under "Needs attention", between what waits and what is recent,
// with every fact of their rows, and nowhere else. The held card is still
// counted as waiting, since it is, and the page does not say that nothing
// waits.
func TestNowPageNeedsAttention(t *testing.T) {
	held := []string{"! Held: decided past the limit.", "ataniq · prune", "Asked 2026-11-22 11:00 UTC", "Ends 2026-11-22 15:00 UTC, in 3 h", "Open for binding tag.", "ap-20261122-0008"}
	unknown := []string{"! Outcome unknown", "ataniq · prune", "ap-20261121-0004. unknown, 2026-11-22 09:00 UTC.", "what the host says"}
	quiet := []string{"# Recent activity", sayRecords, "ataniq · prune", "ap-20261121-0003. applied, 2026-11-22 09:00 UTC.", "what the host says"}
	recent := []Recent{recentItem("ap-20261121-0003", "applied")}
	for _, tc := range []struct {
		name    string
		listing Listing
		want    [][]string
	}{
		{"held", Listing{Pending: []Item{heldItem()}, Recent: recent},
			[][]string{{"# Project cards 1 waiting", sayStandIn, "1 waiting card is held: see Needs attention.", "# Needs attention"}, held, quiet}},
		{"held beside one that waits", Listing{Pending: []Item{heldItem(), waitingItem()}, Recent: recent},
			[][]string{{"# Project cards 2 waiting", sayStandIn,
				"ataniq · feature finish seat-glue", "Asked 2026-11-22 11:00 UTC", "Ends 2026-11-22 15:00 UTC, in 3 h", "marsh candle koala lotus", "ap-20261122-0007",
				"1 waiting card is held: see Needs attention.", "# Needs attention"}, held, quiet}},
		{"outcome unknown", Listing{Recent: append([]Recent{recentItem("ap-20261121-0004", "unknown")}, recent...)},
			[][]string{{"# Project cards none waiting", sayStandIn, "# Needs attention"}, unknown, quiet}},
		{"both", Listing{Pending: []Item{heldItem()}, Recent: append(recent, recentItem("ap-20261121-0004", "unknown"))},
			[][]string{{"# Project cards 1 waiting", sayStandIn, "1 waiting card is held: see Needs attention.", "# Needs attention"}, held, unknown, quiet}},
	} {
		r, _, s := controlRig(t, ControlState{})
		r.daemon.listing = tc.listing
		page := r.body(t, cardsPath, s)
		wantLines(t, tc.name, nowLines(t, page), append([]string{"# Desk requests none waiting", sayDeskAge}, slices.Concat(tc.want...)...))
		for _, id := range []string{"ap-20261122-0008", "ap-20261121-0004"} {
			if n := strings.Count(page, `href="/cards/`+id+`"`); n > 1 {
				t.Errorf("%s: %d links to %s", tc.name, n, id)
			}
		}
	}
}

// TestNowPageDeskRow: a desk request's row says what the state knows of it. The
// card of the request names a lead and a window, and the page neither reads the
// card nor names them; a time that is missing is said once, and a hostile text
// is shown as text.
func TestNowPageDeskRow(t *testing.T) {
	st := openWindowState()
	st.Pending = append(st.Pending, ControlItem{ID: ctlWindowID, Kind: "<b>window</b>", Principal: "desk:owner\x1b[2J"})
	r, f, s := controlRig(t, st)
	r.daemon.listing = Listing{}
	page := r.body(t, cardsPath, s)
	lines := nowLines(t, page)
	wantLines(t, "the rows", lines[:11], []string{"# Desk requests 2 waiting", sayDeskAge,
		"start request", "R2D-9XK", "Desk desk:owner", "Asked 2026-11-22 11:55 UTC", "Ends 2026-11-22 12:10 UTC, in 10 min",
		"<b>window</b> request", `Desk desk:owner\u001b[2J`, "Asked unknown", "Ends unknown"})
	card := f.cards[ctlStartID].Start
	_, main, _ := strings.Cut(page, mainOpen)
	for _, bad := range []string{card.Project, card.Role + " ", card.Authority, card.Supersedes, "epoch", "10:43"} {
		if strings.Contains(plain(main), bad) {
			t.Errorf("the page names %q, which only the card holds", bad)
		}
	}
	if len(f.reads) != 0 || len(f.acts) != 0 || len(r.daemon.shown) != 0 {
		t.Errorf("the page read the cards %q and %q, and acted %d times", f.reads, r.daemon.shown, len(f.acts))
	}
}

// TestNowPageOrder holds the page's sections, in order and by their ids, with
// everything on it; one heading, "Now", at the place "Cards" of the navigation;
// and the element the watch script reads, as it was.
func TestNowPageOrder(t *testing.T) {
	f := &fakeControl{offered: true, state: fullDeskState()}
	watch := newFakeWatcher("0f")
	var d *fakeDaemon
	r := newRig(t, withPush(&fakePush{}), withGenesis(&fakeGenesis{}), withControl(f), func(c *Config) {
		c.Daemon = struct {
			controlDaemon
			*fakeWatcher
		}{c.Daemon.(controlDaemon), watch}
	})
	d = r.daemon
	d.listing.Pending = append(d.listing.Pending, waitingItem())
	page := r.body(t, cardsPath, r.login(t))
	var ids []string
	for _, m := range regexp.MustCompile(`<section [^>]*aria-labelledby="([a-z-]+)">\s*(?:<div class="strip-head">\s*)?<h2 id="([a-z-]+)"`).FindAllStringSubmatch(page, -1) {
		if m[1] != m[2] {
			t.Errorf("the section of %q has the heading %q", m[1], m[2])
		}
		ids = append(ids, m[1])
	}
	want := []string{"control-banner-h", "new-keys-h", "desk-requests", "waiting", "attention", "recent", "projects-h", "notices-h"}
	if !slices.Equal(ids, want) || strings.Count(page, "<section") != len(want) {
		t.Errorf("the sections are %q, want %q", ids, want)
	}
	last := 0
	for _, part := range []string{`<h1 class="title">Now</h1>`, `id="recent"`, `id="projects"`, `<p class="readonly">`, `<p id="watch-status" role="status" aria-live="polite"></p>`,
		`<div id="watch" data-live="yes" data-version="0f"></div>`, `<script src="/static/watch.js"></script>`, `id="notices"`, `<footer class="leave">`} {
		at := strings.Index(page, part)
		if at < last || strings.Count(page, part) != 1 {
			t.Errorf("%s is not once in its place", part)
		}
		last = at
	}
	if strings.Count(page, "<h1") != 1 || current(page) != "nav-cards" || !strings.Contains(navOf(page), ">Cards</a>") {
		t.Error("the page is not Now at the place Cards")
	}
	for _, bad := range []string{"<details", "style=", "…"} {
		if strings.Contains(page, bad) {
			t.Errorf("the page holds %q", bad)
		}
	}
}

// TestNowPageKeepsTheNavigation: with the card list failed the page keeps the
// navigation, the strip and the desk's requests, and offers to try again, on
// every kind of gate. It asks each port once.
func TestNowPageKeepsTheNavigation(t *testing.T) {
	for _, seat := range []struct {
		name    string
		offers  *GateOffers
		mounted bool
		links   []string
	}{
		{"a gate that offers all", &GateOffers{Known: true, Control: true, Projects: true, Leads: true}, false, []string{"nav-cards", "nav-projects", "nav-leads", "nav-control"}},
		{"a gate that offers the desk alone", &GateOffers{Known: true, Control: true}, false, []string{"nav-cards", "nav-control"}},
		{"no gate offers", nil, false, []string{"nav-cards", "nav-projects", "nav-leads", "nav-control"}},
		{"under a mount", nil, true, []string{"nav-cards", "nav-projects", "nav-leads", "nav-control"}},
	} {
		t.Run(seat.name, func(t *testing.T) {
			r := newProblemRig(t, seat.offers, seat.mounted)
			r.daemon.readErr = ErrDaemonUnavailable
			r.clock.Advance(controlFresh)
			before := r.asked()
			page := r.body(t, r.mount+cardsPath, r.s)
			after := r.asked()
			if got := (asked{after.cards - before.cards, after.projects - before.projects, after.leads - before.leads, after.desk - before.desk}); got != (asked{1, 1, 0, 1}) {
				t.Errorf("the request asked %+v, want each source once", got)
			}
			if strings.Count(navOf(page), `href="`+r.mount+`/`) != len(seat.links) || !strings.Contains(page, `href="`+r.mount+`/cards/`+ctlStartID+`"`) {
				t.Errorf("a link without the mount: %s", page)
			}
			if got := navLinks(strings.ReplaceAll(page, `href="`+r.mount+`/`, `href="/`)); !slices.Equal(got, seat.links) {
				t.Errorf("the links are %q, want %q", got, seat.links)
			}
			wantAll(t, "the page", page, `id="control-banner"`, `<a id="retry" href="">Try this page again</a>`)
		})
	}
}

// TestNowPageWithoutTheLink: with the link down, only what the seat learned
// before says that there are new projects: a gate that never offered them gets
// no form to start one, and a link of the navigation does not go with the link
// to the gate.
func TestNowPageWithoutTheLink(t *testing.T) {
	for _, tc := range []struct {
		name   string
		offers *GateOffers
		before bool
		want   bool
	}{
		{"a gate with new projects", &GateOffers{Known: true, Projects: true}, false, true},
		{"a gate without", &GateOffers{Known: true, Control: true}, false, false},
		{"no gate, offered before", nil, true, true},
		{"no gate, nothing learned", nil, false, false},
	} {
		g := &fakeGenesis{}
		r := newRig(t, withGenesis(g), func(c *Config) {
			if tc.offers != nil {
				c.GateOffers = func() GateOffers { return *tc.offers }
			}
		})
		s := r.login(t)
		if tc.before {
			r.body(t, cardsPath, s)
		}
		r.daemon.readErr = ErrDaemonUnavailable
		g.set(GenesisVerbList, nil, ErrDaemonUnavailable)
		page := r.getWith(cardsPath, s).Body.String()
		if strings.Contains(page, `id="start-project"`) != tc.want || strings.Contains(page, `id="nav-projects"`) != tc.want {
			t.Errorf("%s: new projects shown is not %t", tc.name, tc.want)
		}
	}
}

// TestStyleSheetNowPage checks the look of the Now page's own classes: a name
// and its count side by side, or one under the other; a project's name as it is
// written; what needs attention told apart by more than a colour; and no button
// that is filled.
func TestStyleSheetNowPage(t *testing.T) {
	css := newRig(t).do("GET", "/static/app.css", nil, nil).Body.String()
	for head, wants := range map[string][]string{
		"\n.fact-group > .named {":        {"display: flex;", "flex-wrap: wrap;", "justify-content: space-between;"},
		"\n.ask .name::first-letter {":    {"text-transform: none;"},
		"\n.ask.hold {":                   {"border-left: 5px solid var(--warn);"},
		"\n.calm {":                       {"font-size: 1.25rem;", "font-weight: 700;"},
		"\n.rest button:not(:disabled) {": {"background: transparent;", "border-color: var(--muted);", "color: var(--fg);"},
		"\n.cards a {":                    {"min-height: 44px;"},
	} {
		rule := ruleOf(t, css, head)
		for _, want := range wants {
			if !strings.Contains(rule, want) {
				t.Errorf("%s lacks %q", strings.TrimSpace(head), want)
			}
		}
	}
	if strings.Index(css, "\n.ask .name::first-letter {") < strings.Index(css, "\n.ask .what::first-letter {") {
		t.Error("the rule of a project's name does not come after the one it takes back")
	}
}
