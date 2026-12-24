package seatapp

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The main navigation: on every page behind a session, a skip link first,
// then the header's <nav aria-label="Main"> of plain links ("Cards", and
// "Projects" and "Leads" while their ports are offered), with aria-current on the link
// of the page's own section, and then the content in <main id="content">.
// A problem page has it while the session is live, with aria-current only when
// its section is offered. No public page has any of it.

// The markup of the navigation that the tests look for.
const (
	skipLink  = `<a id="skip" class="skip" href="#content">Skip to content</a>`
	navOpen   = `<nav aria-label="Main">`
	mainOpen  = `<main id="content">`
	cardsLink = `<a id="nav-cards" href="/cards/"`
	projLink  = `<a id="nav-projects" href="/projects/"`
)

// focusableRe finds the start tag of an element that takes the focus by Tab:
// a link with an address, a form control, a summary, or anything with a
// tabindex.
var focusableRe = regexp.MustCompile(`(?is)<(?:a\s[^>]*\bhref=|button\b|input\b|select\b|textarea\b|summary\b|[a-z]+\s[^>]*\btabindex=)[^>]*>`)

// firstFocusable is the start tag of the first element of a page's body that
// takes the focus by Tab, or "".
func firstFocusable(page string) string {
	i := strings.Index(page, "<body")
	if i < 0 {
		return ""
	}
	for _, m := range focusableRe.FindAllString(page[i:], -1) {
		if strings.HasPrefix(strings.ToLower(m), "<input") && strings.Contains(m, `type="hidden"`) {
			continue
		}
		return m
	}
	return ""
}

// navOf is the main navigation's markup, from its start tag to its end, or
// "" when the page has none.
func navOf(page string) string {
	i := strings.Index(page, navOpen)
	if i < 0 {
		return ""
	}
	j := strings.Index(page[i:], "</nav>")
	if j < 0 {
		return page[i:]
	}
	return page[i : i+j+len("</nav>")]
}

// hasNav reports whether a page holds any part of the main navigation.
func hasNav(page string) bool {
	for _, p := range []string{`aria-label="Main"`, `id="skip"`, `id="content"`, "aria-current", `id="nav-`} {
		if strings.Contains(page, p) {
			return true
		}
	}
	return false
}

// checkNav returns what is wrong with the main navigation of a page behind a
// session: the skip link first of the focusable elements and aimed at the
// content, one navigation inside the header before the content, holding
// plain links of the app only, and exactly one aria-current on the page, on
// a link of the navigation.
func checkNav(page string) []string { return checkNavMarked(page, 1) }

// checkNavMarked is checkNav for a page with marked links of aria-current: 1,
// or 0 for the problem page of a section that is not offered.
func checkNavMarked(page string, marked int) []string {
	var found []string
	if f := firstFocusable(page); !strings.HasPrefix(f, `<a id="skip"`) {
		found = append(found, "the first focusable element is not the skip link: "+f)
	}
	if strings.Count(page, skipLink) != 1 {
		found = append(found, "not one skip link")
	}
	if strings.Count(page, mainOpen) != 1 {
		found = append(found, "the skip link's target is not the main landmark")
	}
	if strings.Count(page, navOpen) != 1 {
		found = append(found, "not one main navigation")
	}
	nav := navOf(page)
	skip, header, open, end, content := strings.Index(page, skipLink), strings.Index(page, "<header>"),
		strings.Index(page, navOpen), strings.Index(page, "</header>"), strings.Index(page, mainOpen)
	if !(skip >= 0 && skip < header && header < open && open < end && end < content) {
		found = append(found, "not in the order skip link, header with the navigation, content")
	}
	for _, bad := range []string{"<button", "<input", "<form", "<script", "<select", "<textarea", "<iframe", "<img", "style="} {
		if strings.Contains(strings.ToLower(nav), bad) {
			found = append(found, "the navigation holds "+bad)
		}
	}
	if regexp.MustCompile(`(?i)\son[a-z]+=`).MatchString(nav) {
		found = append(found, "the navigation holds an event handler")
	}
	links := regexp.MustCompile(`<a [^>]*>`).FindAllString(nav, -1)
	if len(links) == 0 || !strings.Contains(nav, cardsLink) {
		found = append(found, "the navigation has no link to the cards")
	}
	for _, a := range links {
		if !regexp.MustCompile(`^<a id="nav-[a-z]+" href="/[a-z]+/"( aria-current="page")?>$`).MatchString(a) {
			found = append(found, "a link of the navigation that is not a plain link of the app: "+a)
		}
	}
	elements, err := pageElements(page)
	if err != nil {
		return append(found, err.Error())
	}
	n := 0
	for _, el := range elements {
		if _, ok := el.attrs["aria-current"]; ok {
			n++
		}
	}
	if n != marked {
		found = append(found, "aria-current set "+strconv.Itoa(n)+" times, not "+strconv.Itoa(marked))
	} else if n > 0 && !strings.Contains(nav, ` aria-current="page">`) {
		found = append(found, "aria-current outside the navigation")
	}
	return found
}

// current is the id of the navigation's link that has aria-current.
func current(page string) string {
	m := regexp.MustCompile(`<a id="(nav-[a-z]+)" href="[^"]*" aria-current="page">`).FindStringSubmatch(navOf(page))
	if m == nil {
		return ""
	}
	return m[1]
}

// navLinks is the ids of the navigation's links, in their order.
func navLinks(page string) []string {
	var ids []string
	for _, m := range regexp.MustCompile(`<a id="(nav-[a-z]+)"`).FindAllStringSubmatch(navOf(page), -1) {
		ids = append(ids, m[1])
	}
	return ids
}

// checkProblemNav holds the navigation of a problem page with a live session:
// exactly the links given, aria-current on the link here alone, or nowhere
// when here is empty, and no banner of an open control window.
func checkProblemNav(t *testing.T, name, page string, links []string, here string) {
	t.Helper()
	marked := 0
	if here != "" {
		marked = 1
	}
	for _, f := range checkNavMarked(page, marked) {
		t.Errorf("%s: %s", name, f)
	}
	if got := navLinks(page); !slices.Equal(got, links) || current(page) != here {
		t.Errorf("%s: links %q with %q current, want %q with %q", name, got, current(page), links, here)
	}
	if strings.Contains(page, `id="control-banner"`) {
		t.Errorf("%s: a problem page with the banner", name)
	}
}

// Every page behind a session has the navigation, its own section current:
// the card pages "Cards", the project pages and the plan "Projects".
func TestMainNavigationOnThePagesBehindASession(t *testing.T) {
	r, g, s := genesisRig(t)
	pages := []struct{ name, path, section string }{
		{"card list", "/cards/", "nav-cards"},
		{"card", "/cards/" + testCardID, "nav-cards"},
		{"paths", "/cards/" + testCardID + "/paths/1", "nav-cards"},
		{"project list", "/projects/", "nav-projects"},
		{"question", "/projects/" + testThread, "nav-projects"},
		{"change", "/projects/" + testThread + "/change/kind", "nav-projects"},
		{"discard", "/projects/" + testThread + "/discard", "nav-projects"},
		{"plan", planPath, "nav-projects"},
		{"summary", "summary", "nav-projects"},
		{"finished", "finished", "nav-projects"},
		{"no plan", "noplan", "nav-projects"},
	}
	for _, p := range pages {
		path := p.path
		switch p.path {
		case "summary":
			sum := sampleSummary()
			g.set(GenesisVerbRound, &sum, nil)
			path = "/projects/" + testThread
		case "finished":
			fin := sampleSummary()
			fin.State, fin.Digest = GenesisStateFinished, strings.Repeat("ab", 32)
			g.set(GenesisVerbRound, &fin, nil)
			path = "/projects/" + testThread
		case "noplan":
			g.set(GenesisVerbPlan, nil, ErrGenesisNoTemplate)
			path = planPath
		}
		body := r.getWith(path, s).Body.String()
		for _, f := range checkNav(body) {
			t.Errorf("%s: %s", p.name, f)
		}
		if got := current(body); got != p.section {
			t.Errorf("%s: the current link is %q, want %q", p.name, got, p.section)
		}
		// The daemon offers the interview, so every page links it.
		if !strings.Contains(navOf(body), projLink) {
			t.Errorf("%s: no Projects link while projects are offered", p.name)
		}
		// The class the wide screen's layout styles.
		if !strings.Contains(body, "<body class=\"nav-page\">\n"+skipLink) {
			t.Errorf("%s: the body is not of the class nav-page", p.name)
		}
		// The title and the one level-one heading are the page's own.
		if strings.Count(body, "<h1") != 1 || strings.Count(body, "<title>") != 1 {
			t.Errorf("%s: not one title and one level-one heading", p.name)
		}
	}
}

// The page title identifies which card, path-list page or interview round is
// open, even in history. The project list has a distinct section heading.
func TestNavigationPageNames(t *testing.T) {
	r, _, s := genesisRig(t)
	for path, title := range map[string]string{
		"/cards/" + testCardID:              "Card " + testCardID,
		"/cards/" + testCardID + "/paths/1": "Changed paths, page 2 of 3 · " + testCardID,
		"/projects/" + testThread:           "New project, round 2 of 6",
		"/projects/":                        "Projects",
	} {
		page := r.getWith(path, s).Body.String()
		if !strings.Contains(page, "<title>"+title+"</title>") {
			t.Errorf("%s: missing title %q", path, title)
		}
		if path == "/projects/" && (!strings.Contains(page, "<h1>Projects</h1>") || !strings.Contains(page, `<h2 id="projects-h">New projects</h2>`)) {
			t.Error("project list headings do not distinguish page and section")
		}
	}
}

// The navigation shows "Projects" only while the interview is offered: the
// card list by its own list call, and the Card page and the path pages,
// which ask nothing of the interview, by the card list's last answer.
func TestMainNavigationProjectsLinkFollowsTheOffer(t *testing.T) {
	cardPages := []string{"/cards/", "/cards/" + testCardID, "/cards/" + testCardID + "/paths/1"}
	// A daemon that does not run the interview.
	r := newRig(t)
	s := r.login(t)
	for _, path := range cardPages {
		body := r.getWith(path, s).Body.String()
		for _, f := range checkNav(body) {
			t.Errorf("no interview, %s: %s", path, f)
		}
		if strings.Contains(body, projLink) || current(body) != "nav-cards" {
			t.Errorf("no interview, %s: the navigation is\n%s", path, navOf(body))
		}
	}

	// A daemon whose gate does not offer it, and then does.
	r, g, s := genesisRig(t)
	g.set(GenesisVerbList, nil, ErrNotOffered)
	for _, path := range cardPages {
		if body := r.getWith(path, s).Body.String(); strings.Contains(body, projLink) {
			t.Errorf("not offered, %s: a Projects link", path)
		}
	}
	calls := len(g.seen())
	g.set(GenesisVerbList, &GenesisView{State: GenesisStateThreads}, nil)
	// The Card page asks nothing of the interview: it still follows the
	// card list's last answer, not offered.
	if body := r.getWith(cardPages[1], s).Body.String(); strings.Contains(body, projLink) {
		t.Error("the Card page shows Projects before the card list learnt the offer")
	}
	if n := len(g.seen()); n != calls {
		t.Errorf("the Card page made %d calls of the interview", n-calls)
	}
	for _, path := range cardPages {
		if body := r.getWith(path, s).Body.String(); !strings.Contains(navOf(body), projLink) {
			t.Errorf("offered, %s: no Projects link", path)
		}
	}
	// The card list counts no more calls of the interview than before: one
	// list a load; the other two pages none.
	if n := len(g.seen()); n != calls+1 {
		t.Errorf("the pages made %d calls of the interview, want the card list's one", n-calls)
	}
}

// No public page has the navigation, a skip link or aria-current: they are
// made without a session, or without knowing of one.
func TestPublicPagesHaveNoNavigation(t *testing.T) {
	r, _, _ := genesisRig(t)
	for _, path := range []string{"/", "/pair/", "/login/"} {
		w := r.do("GET", path, nil, nil)
		if w.Code != 200 || hasNav(w.Body.String()) {
			t.Errorf("%s: %d, with the navigation:\n%s", path, w.Code, w.Body)
		}
		if !strings.Contains(w.Body.String(), "<body>\n<header>\n<p class=\"brand\">Authority seat</p>\n</header>\n<main>\n") {
			t.Errorf("%s: the public page's frame changed:\n%s", path, w.Body)
		}
	}
	// A page behind a session asked without one is a redirect to the login,
	// also at an address that is a problem page with a session.
	for _, path := range []string{"/cards/", "/cards/not-a-card", "/projects/not-a-thread", "/leads/other/alpha"} {
		if w := r.do("GET", path, nil, nil); w.Code != 303 || hasNav(w.Body.String()) {
			t.Errorf("%s without a session: %d\n%s", path, w.Code, w.Body)
		}
	}
}

// problemRig is a seat with every port, an open control window and a login,
// whose card list was read once, so that it knows of the interview's offer.
type problemRig struct {
	*rig
	mount   string
	genesis *fakeGenesis
	chat    *fakeChat
	control *fakeControl
	s       *http.Cookie
}

// asked is how often each port was asked.
type asked struct{ cards, projects, leads, desk int }

func (r *problemRig) asked() asked {
	return asked{r.daemon.count(), len(r.genesis.seen()), len(r.chat.calls), r.control.stateReads()}
}

// newProblemRig makes one with the offers of a single pinned gate, or without
// them (nil), or as the one gate of a directory, under its mount.
func newProblemRig(t *testing.T, offers *GateOffers, mounted bool) *problemRig {
	t.Helper()
	p := &problemRig{genesis: &fakeGenesis{}, chat: sampleChat(), control: &fakeControl{offered: true, state: openWindowState()}}
	var cfg Config
	p.rig = newRig(t, withGenesis(p.genesis), withChat(p.chat), withControl(p.control), func(c *Config) {
		if offers != nil {
			c.GateOffers = func() GateOffers { return *offers }
		}
		cfg = *c
	})
	if !mounted {
		p.s = p.login(t)
	} else {
		id := strings.Repeat("a", 64)
		gate := Gate{"first", id, cfg.Daemon}
		cfg.Daemon = nil
		h, err := OpenGates(cfg, []Gate{gate})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { h.Close() })
		p.h, p.mount = h, "/g/"+id
		c := cookieOf(p.postWith(p.mount+"/api/login-challenge", "{}"), LoginCookie+"-"+id)
		if c == nil {
			t.Fatal("no login cookie")
		}
		if p.s = cookieOf(p.postWith(p.mount+"/api/login", assertionBody(), c), SessionCookie+"-"+id); p.s == nil {
			t.Fatal("no session cookie")
		}
	}
	// A page that did not fail has the banner, by a read of the desk's state.
	if body := p.body(t, p.mount+cardsPath, p.s); !strings.Contains(body, `id="control-banner"`) {
		t.Fatalf("the card list has no banner: %s", body)
	}
	return p
}

// A problem page answered to a live session keeps the navigation, so the
// owner can go on from it: the links of what is offered and no other, its own
// section current when it is offered. It asks no port more than the failed
// read itself did, and shows no banner, which could need a read.
func TestProblemPagesKeepTheNavigation(t *testing.T) {
	cases := []struct {
		name, path string
		arrange    func(*problemRig)
		status     int
		section    string
		retry      bool
		// asked is what the request itself asks of the ports.
		asked asked
	}{
		{"the Desk page with the link down", controlPath, func(r *problemRig) { r.control.offered = false }, 503, "nav-control", false, asked{}},
		{"the Desk page that cannot be read", controlPath, func(r *problemRig) { r.control.stateErr = ErrDaemonUnavailable }, 503, "nav-control", true, asked{desk: 1}},
		{"a card list that failed", cardsPath, func(r *problemRig) { r.daemon.readErr = ErrDaemonUnavailable }, 503, "nav-cards", true, asked{cards: 1}},
		{"a card read that failed", "/cards/" + testCardID, func(r *problemRig) { r.daemon.readErr = ErrBusy }, 503, "nav-cards", true, asked{cards: 1}},
		{"a card ID that is none", "/cards/not-a-card", nil, 404, "nav-cards", false, asked{}},
		{"a thread ID that is none", "/projects/not-a-thread", nil, 404, "nav-projects", false, asked{}},
		{"a project read that failed", "/projects/" + testThread, func(r *problemRig) { r.genesis.set(GenesisVerbRound, nil, ErrDaemonUnavailable) }, 503, "nav-projects", true, asked{projects: 1}},
		{"a Leads read that failed", "/leads/", func(r *problemRig) { r.chat.listErr = ErrBusy }, 503, "nav-leads", true, asked{leads: 1}},
		{"the Leads page with the link down", "/leads/", func(r *problemRig) { r.chat.offered, r.chat.down = false, true }, 503, "nav-leads", true, asked{leads: 1}},
		{"a malformed Leads address", "/leads/other/alpha", nil, 404, "nav-leads", false, asked{}},
		{"the read limit", "/cards/" + testCardID, func(r *problemRig) {
			// The card list that newProblemRig read is one of them.
			for range readRequests - 1 {
				r.getWith(r.mount+cardsPath, r.s)
			}
		}, 429, "nav-cards", true, asked{}},
	}
	for _, seat := range []struct {
		name    string
		offers  *GateOffers
		mounted bool
	}{
		{"a gate that offers all", &GateOffers{Known: true, Control: true, Projects: true, Leads: true}, false},
		{"a gate that offers the desk alone", &GateOffers{Known: true, Control: true}, false},
		{"no gate offers", nil, false},
		{"under a mount", nil, true},
	} {
		for _, tc := range cases {
			t.Run(seat.name+"/"+tc.name, func(t *testing.T) {
				r := newProblemRig(t, seat.offers, seat.mounted)
				if tc.arrange != nil {
					tc.arrange(r)
				}
				// The banner's state is no longer fresh: a page that asked for
				// it would read it.
				r.clock.Advance(controlFresh)
				before := r.asked()
				w := r.getWith(r.mount+tc.path, r.s)
				after := r.asked()
				if got := (asked{after.cards - before.cards, after.projects - before.projects, after.leads - before.leads, after.desk - before.desk}); got != tc.asked {
					t.Errorf("the request asked %+v, want %+v", got, tc.asked)
				}
				page := w.Body.String()
				if w.Code != tc.status {
					t.Fatalf("HTTP %d, want %d: %s", w.Code, tc.status, page)
				}
				if seat.mounted {
					// Every link of the navigation, and the way back, carries the
					// mount. Without it, and without the header's link to the
					// directory, the page is held as any other.
					if strings.Count(navOf(page), `href="/`) != strings.Count(navOf(page), `href="`+r.mount+`/`) ||
						!strings.Contains(page, `<a id="back" href="`+r.mount+`/cards/">`) {
						t.Errorf("a link without the mount: %s", page)
					}
					page = strings.ReplaceAll(page, `href="`+r.mount+`/`, `href="/`)
					page = strings.Replace(page, `<a href="/">All instances</a>`, "", 1)
				}
				projects, leads, control := true, r.chat.offered, r.control.offered
				if seat.offers != nil {
					projects, leads, control = seat.offers.Projects, seat.offers.Leads, seat.offers.Control
				}
				links := []string{"nav-cards"}
				for _, l := range []struct {
					id      string
					offered bool
				}{{"nav-projects", projects}, {"nav-leads", leads}, {"nav-control", control}} {
					if l.offered {
						links = append(links, l.id)
					}
				}
				here := ""
				if slices.Contains(links, tc.section) {
					here = tc.section
				}
				checkProblemNav(t, tc.name, page, links, here)
				checkProblemLinks(t, page, tc.retry)
			})
		}
	}
}

// A problem page whose session is not live when it is written has no
// navigation: the session passed its idle time or was logged out during the
// read, or the answer itself ended it.
func TestProblemPagesWithoutALiveSession(t *testing.T) {
	for _, offers := range []*GateOffers{nil, {Known: true, Control: true, Projects: true, Leads: true}} {
		for _, tc := range []struct {
			name   string
			status int
			ask    func(*problemRig) *httptest.ResponseRecorder
		}{
			{"idle during the read", 503, func(r *problemRig) *httptest.ResponseRecorder {
				r.chat.listErr = ErrBusy
				r.chat.onList = func() { r.clock.Advance(SessionIdle) }
				return r.getWith("/leads/", r.s)
			}},
			{"logged out during the read", 503, func(r *problemRig) *httptest.ResponseRecorder {
				r.chat.listErr = ErrBusy
				r.chat.onList = func() { r.postWith("/api/logout", "{}", r.s) }
				return r.getWith("/leads/", r.s)
			}},
			{"the key's own revocation", 403, func(r *problemRig) *httptest.ResponseRecorder {
				r.control.actErr = ErrKeyRevoked
				return r.postAct(url.Values{"act": {"lock"}, "principal": {"desk:owner"}}, r.s)
			}},
		} {
			r := newProblemRig(t, offers, false)
			w := tc.ask(r)
			if page := w.Body.String(); w.Code != tc.status || hasNav(page) || !strings.Contains(page, `<a id="back" href="/cards/">`) {
				t.Errorf("%s (gate offers %t): HTTP %d\n%s", tc.name, offers != nil, w.Code, page)
			}
		}
	}
}

// A problem page looks the session up and does not mark it used. Every
// handler that answers one marked the session before, so this asks the
// problem page itself: the session still ends at its old idle time. An
// address of no section, and a request without the cookie, have no navigation.
func TestProblemPageDoesNotExtendTheSession(t *testing.T) {
	r := newProblemRig(t, nil, false)
	problemAt := func(path string, cookies ...*http.Cookie) string {
		req := newRequest("GET", path, nil)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		w := httptest.NewRecorder()
		r.app.problem(w, req, problemFailed)
		return w.Body.String()
	}
	all := []string{"nav-cards", "nav-projects", "nav-leads", "nav-control"}
	r.clock.Advance(SessionIdle - time.Second)
	checkProblemNav(t, "a second before the idle time", problemAt(controlPath, r.s), all, "nav-control")
	if hasNav(problemAt(controlPath)) {
		t.Error("the navigation without a cookie")
	}
	if hasNav(problemAt("/api/other", r.s)) {
		t.Error("the navigation at an address of no section")
	}
	r.clock.Advance(time.Second)
	if hasNav(problemAt(controlPath, r.s)) {
		t.Error("the problem page extended the session")
	}
}

// The navigation adds no logout control and no script: the plan page's
// controls are links only, its own two and the navigation's, and it holds no
// button, form or script.
func TestPlanPageKeepsLinksOnly(t *testing.T) {
	var controls []string
	for _, e := range inventory {
		if e.pattern == "GET /projects/{thread}/plan" {
			controls = e.controls
		}
	}
	want := []string{"a#skip", "a#nav-cards", "a#nav-projects", "a#nav-leads", "a#nav-control", "a#project-page", "a#project-list"}
	if strings.Join(controls, " ") != strings.Join(want, " ") {
		t.Errorf("the plan page's inventory is %q, want %q", controls, want)
	}
	r, _, s := planRig(t, samplePlan())
	body := r.getWith(planPath, s).Body.String()
	for _, bad := range []string{"<button", "<form", "<script", "<input", "logout"} {
		if strings.Contains(body, bad) {
			t.Errorf("the plan page holds %q", bad)
		}
	}
	// The inventory lists the Desk link, which this rig, with no control
	// port, does not show.
	if n := strings.Count(body, "<a "); n != len(want)-2 {
		t.Errorf("the plan page has %d links, want %d", n, len(want)-2)
	}
}

// TestCheckNavSeesWhatItLooksFor shows the navigation's check on pages that
// break each rule, and on one that breaks none.
func TestCheckNavSeesWhatItLooksFor(t *testing.T) {
	page := func(nav, content string) string {
		return "<!doctype html><html lang=\"en\"><head><title>x</title></head><body>\n" + skipLink +
			"\n<header>\n<p class=\"brand\">Authority seat</p>\n" + nav + "\n</header>\n" + mainOpen + "\n" + content + "\n</main>\n</body></html>"
	}
	good := `<nav aria-label="Main">
<ul class="nav">
<li><a id="nav-cards" href="/cards/" aria-current="page">Cards</a></li>
<li><a id="nav-projects" href="/projects/">Projects</a></li>
</ul>
</nav>`
	if f := checkNav(page(good, `<h1>x</h1><p><a id="back" href="/cards/">Back</a></p>`)); len(f) != 0 {
		t.Errorf("a good page: %v", f)
	}
	for name, p := range map[string]string{
		"a button":           page(strings.Replace(good, "</ul>", `</ul><button id="logout" type="button">Log out</button>`, 1), ""),
		"a form":             page(strings.Replace(good, "</ul>", `</ul><form action="/api/logout" method="post"></form>`, 1), ""),
		"a script":           page(strings.Replace(good, "</ul>", `</ul><script src="/static/session.js"></script>`, 1), ""),
		"an input":           page(strings.Replace(good, "</ul>", `</ul><input id="q">`, 1), ""),
		"an event handler":   page(strings.Replace(good, `href="/projects/"`, `href="/projects/" onclick="x()"`, 1), ""),
		"two currents":       page(strings.Replace(good, `href="/projects/"`, `href="/projects/" aria-current="page"`, 1), ""),
		"no current":         page(strings.Replace(good, ` aria-current="page"`, "", 1), ""),
		"current elsewhere":  page(strings.Replace(good, ` aria-current="page"`, "", 1), `<a href="/cards/" aria-current="page">x</a>`),
		"a link out":         page(strings.Replace(good, `href="/projects/"`, `href="https://example.com/"`, 1), ""),
		"no cards link":      page(strings.Replace(good, `id="nav-cards" href="/cards/"`, `id="nav-x" href="/x/"`, 1), ""),
		"no navigation":      page("", ""),
		"two navigations":    page(good+good, ""),
		"a control first":    strings.Replace(page(good, ""), skipLink, `<button id="x" type="button">x</button>`+skipLink, 1),
		"a link first":       strings.Replace(page(good, ""), skipLink, `<a href="/cards/">x</a>`+skipLink, 1),
		"tabindex first":     strings.Replace(page(good, ""), skipLink, `<div tabindex="0">x</div>`+skipLink, 1),
		"no skip link":       strings.Replace(page(good, ""), skipLink, "", 1),
		"no content target":  strings.Replace(page(good, ""), mainOpen, "<main>", 1),
		"nav in the content": page("", good),
	} {
		if f := checkNav(p); len(f) == 0 {
			t.Errorf("%s: no finding", name)
		}
	}
	// A hidden input before the skip link takes no focus; a visible one does.
	if f := firstFocusable(`<body><input type="hidden" name="x">` + skipLink); !strings.HasPrefix(f, `<a id="skip"`) {
		t.Errorf("a hidden input taken for the first focusable: %s", f)
	}
	if f := firstFocusable(`<body><input type="text" id="x">` + skipLink); !strings.HasPrefix(f, "<input") {
		t.Errorf("a text input not taken for the first focusable: %s", f)
	}
}

func TestLeadsNavFollowsTheLocalHello(t *testing.T) {
	f := sampleChat()
	r := newRig(t, withGenesis(&fakeGenesis{}), withChat(f))
	s := r.login(t)
	for _, offered := range []bool{true, false} {
		f.offered = offered
		for _, path := range []string{"/cards/", "/projects/", planPath} {
			w := r.getWith(path, s)
			nav := navOf(w.Body.String())
			if w.Code != 200 || strings.Contains(nav, `id="nav-leads"`) != offered || !strings.Contains(nav, projLink) {
				t.Fatalf("%s: %d %s", path, w.Code, nav)
			}
			if offered && strings.Index(nav, projLink) > strings.Index(nav, `id="nav-leads"`) {
				t.Error("Leads precedes Projects")
			}
		}
	}
	if len(f.calls) != 0 {
		t.Fatal("header called chat")
	}
	f.offered = true
	only := newRig(t, withChat(f))
	nav := navOf(only.getWith("/cards/", only.login(t)).Body.String())
	if strings.Contains(nav, projLink) || !strings.Contains(nav, `id="nav-leads"`) {
		t.Error("independent offers", nav)
	}
}
