package seatapp

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeControl is the control port of the tests: what it answers, and what it
// was asked.
type fakeControl struct {
	mu       sync.Mutex
	offered  bool
	state    ControlState
	stateErr error
	cards    map[string]ControlCard
	cardErr  error
	actRes   ControlActResult
	actErr   error
	// What it was asked.
	states int
	reads  []string
	acts   []ControlActRequest
}

func (f *fakeControl) ControlOffered() bool { return f.offered }

func (f *fakeControl) ControlState(context.Context) (ControlState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.states++
	return f.state, f.stateErr
}

func (f *fakeControl) ControlCard(_ context.Context, id string) (ControlCard, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads = append(f.reads, id)
	if f.cardErr != nil {
		return ControlCard{}, f.cardErr
	}
	c, ok := f.cards[id]
	if !ok {
		return ControlCard{}, ErrNoCard
	}
	return c, nil
}

func (f *fakeControl) ControlAct(_ context.Context, a ControlActRequest) (ControlActResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.acts = append(f.acts, a)
	return f.actRes, f.actErr
}

// controlDaemon is the rig's daemon with the control port, and the interview
// and the chat of the daemon it wraps passed on.
type controlDaemon struct {
	Daemon
	ctl *fakeControl
}

func (d controlDaemon) ControlOffered() bool { return d.ctl.ControlOffered() }
func (d controlDaemon) ControlState(ctx context.Context) (ControlState, error) {
	return d.ctl.ControlState(ctx)
}
func (d controlDaemon) ControlCard(ctx context.Context, id string) (ControlCard, error) {
	return d.ctl.ControlCard(ctx, id)
}
func (d controlDaemon) ControlAct(ctx context.Context, a ControlActRequest) (ControlActResult, error) {
	return d.ctl.ControlAct(ctx, a)
}
func (d controlDaemon) Genesis(ctx context.Context, c GenesisCall) (GenesisView, error) {
	if g, ok := d.Daemon.(Genesis); ok {
		return g.Genesis(ctx, c)
	}
	return GenesisView{}, ErrNotOffered
}
func (d controlDaemon) ChatOffered() bool {
	c, ok := d.Daemon.(Chat)
	return ok && c.ChatOffered()
}
func (d controlDaemon) Chat(ctx context.Context, c ChatCall) (ChatView, error) {
	if p, ok := d.Daemon.(Chat); ok {
		return p.Chat(ctx, c)
	}
	return ChatView{}, ErrNotOffered
}

// withControl makes the rig's daemon one that has the control port f.
func withControl(f *fakeControl) func(*Config) {
	return func(c *Config) { c.Daemon = controlDaemon{c.Daemon, f} }
}

// The ids of the sample cards, one of each kind.
const (
	ctlWindowID = "cc-win-0001"
	ctlRenewID  = "cc-renew-0001"
	ctlStartID  = "cc-start-0001"
	ctlUnlockID = "cc-unlock-0001"
)

// ctlTime is a time of the sample cards, on the rig's day.
func ctlTime(hms string) time.Time {
	t, err := time.Parse("2006-01-02 15:04:05", "2026-11-22 "+hms)
	if err != nil {
		panic(err)
	}
	return t.UTC()
}

// ctlDigest is the digest of the sample card of the id's last character.
func ctlDigest(c byte) string { return strings.Repeat(string(c), 64) }

// windowCard is a window card with every field of the design's example.
func windowCard() ControlCard {
	return ControlCard{
		ID: ctlWindowID, Kind: ControlKindWindow, Code: "K7Q-4MZ", BindingSHA256: ctlDigest('a'),
		Requested: ctlTime("11:50:07"), Expires: ctlTime("12:05:07"),
		HomeName: "tools home", Gate: "3f9a1c" + strings.Repeat("0", 56) + "e2",
		Account: "ataniq-desk-owner", Principal: "desk:owner",
		Conn:     &ControlConn{Opened: ctlTime("11:41:55"), Count: 1},
		SeatKeys: 1,
		Window: &ControlWindowCard{
			Leads: []ControlLead{
				{Project: "tools", Role: "lead", Authority: "9e8d7c6b5a", Launch: "12·a3f09c"},
				{Project: "web", Role: "lead", Authority: "9e8d7c6b5a", Launch: "3·77c1e0"},
			},
			Ops:         []string{"stop", "start"},
			IdleSeconds: 1800, AbsoluteSeconds: 28800, ClosesBy: ctlTime("19:50:07"),
			LastClosed: ctlTime("09:58:00"), LastClosedReason: "idle", Held: 2,
		},
	}
}

// renewCard is the renewal of the open window of the window card.
func renewCard() ControlCard {
	c := windowCard()
	c.ID, c.Kind, c.Code, c.BindingSHA256 = ctlRenewID, ControlKindRenew, "R5T-8WD", ctlDigest('b')
	c.Window.OtherWindowOpen = true
	c.Renew = &ControlRenewCard{Epoch: 3, Opened: ctlTime("10:43:00"), Operations: 14,
		Queued: []ControlQueued{{Project: "tools", Role: "lead", Authority: "9e8d7c6b5a", Count: 2}}}
	return c
}

// startCard is a start card with every field of the design's example.
func startCard() ControlCard {
	return ControlCard{
		ID: ctlStartID, Kind: ControlKindStart, Code: "R2D-9XK", BindingSHA256: ctlDigest('c'),
		Requested: ctlTime("11:55:00"), Expires: ctlTime("12:10:00"),
		HomeName: "tools home", Gate: "3f9a1c" + strings.Repeat("0", 56) + "e2",
		Account: "ataniq-desk-owner", Principal: "desk:owner",
		Conn:     &ControlConn{Opened: ctlTime("11:41:55"), Count: 1},
		SeatKeys: 1,
		Start: &ControlStartCard{
			WindowOpened: ctlTime("10:43:00"), WindowEpoch: 3,
			Project: "tools", Role: "lead", Authority: "9e8d7c6b5a",
			Supersedes: "12·a3f09c", Outcome: "stopped",
			Generation: "4", BindingID: "5e21b7c0d9f4", ProfileDigest: strings.Repeat("7", 64),
			DefinitionRevision: "7", DefinitionSHA256: "5d1e" + strings.Repeat("0", 58) + "a0",
			Provider: "provider-a", Build: "2.1.119", PermissionMode: "acceptEdits", Class: "edit",
			RemoteControlOff: true, WorkspaceHooksOff: true, HookSettingsReadOnly: true,
			Sandbox: "lead-default", SandboxRevision: "4", Egress: "provider-only", EgressRevision: "2",
			Workspace: "tools/main", Budget: "provider budget: 62% of the day left",
		},
	}
}

// unlockCard is the unlock card of a desk the seat locked.
func unlockCard() ControlCard {
	return ControlCard{
		ID: ctlUnlockID, Kind: ControlKindUnlock, Code: "M3P-6HJ", BindingSHA256: ctlDigest('d'),
		Requested: ctlTime("11:58:00"), Expires: ctlTime("12:13:00"),
		HomeName: "tools home", Gate: "3f9a1c" + strings.Repeat("0", 56) + "e2",
		Account: "ataniq-desk-owner", Principal: "desk:owner", SeatKeys: 2,
		Unlock: &ControlUnlockCard{LockedAt: ctlTime("11:30:00"), LockedBy: "seat", Held: 3, BrakeRestored: true},
	}
}

// openWindowState is a state with the desk's window open.
func openWindowState() ControlState {
	return ControlState{
		Desks: []ControlDesk{{Principal: "desk:owner", Account: "ataniq-desk-owner",
			Window: &ControlWindow{Epoch: 3, Opened: ctlTime("10:43:00"), Leads: 2, Operations: 14}}},
		Pending:     []ControlItem{{ID: ctlStartID, Kind: "start", Code: "R2D-9XK", Principal: "desk:owner", Asked: ctlTime("11:55:00"), Expires: ctlTime("12:10:00")}},
		Credentials: []ControlCredential{{ID: "0123456789abcdef", Kind: "platform-passkey", Paired: ctlTime("08:00:00")}},
	}
}

// controlRig is a rig with a control port that offers every sample card, and
// a session.
func controlRig(t *testing.T, state ControlState) (*rig, *fakeControl, *http.Cookie) {
	t.Helper()
	f := &fakeControl{offered: true, state: state, cards: map[string]ControlCard{}}
	for _, c := range []ControlCard{windowCard(), renewCard(), startCard(), unlockCard()} {
		f.cards[c.ID] = c
	}
	r := newRig(t, withControl(f))
	return r, f, r.login(t)
}

func (r *rig) body(t *testing.T, path string, s *http.Cookie) string {
	t.Helper()
	w := r.getWith(path, s)
	if w.Code != 200 {
		t.Fatalf("GET %s: %d %s", path, w.Code, w.Body)
	}
	return w.Body.String()
}

// wantAll fails the test for each text the page lacks.
func wantAll(t *testing.T, what, page string, texts ...string) {
	t.Helper()
	for _, s := range texts {
		if !strings.Contains(page, s) {
			t.Errorf("%s lacks %q", what, s)
		}
	}
}

var reported = "(reported by the AI host)"

// wantReported fails the test unless the count text is followed by the label
// that the AI host reports it, before the next field.
func wantReported(t *testing.T, what, page, count string) {
	t.Helper()
	i := strings.Index(page, count)
	if i < 0 {
		t.Errorf("%s lacks the count %q", what, count)
		return
	}
	rest := page[i+len(count):]
	if end := strings.Index(rest, "</dd>"); end >= 0 {
		rest = rest[:end]
	}
	if end := strings.Index(rest, "</li>"); end >= 0 {
		rest = rest[:end]
	}
	if !strings.Contains(rest, reported) {
		t.Errorf("%s: the count %q is not labelled %s (followed by %q)", what, count, reported, rest)
	}
}

// TestN4 holds the seat's side of the desk's control cards: the cards, the
// banner, the seat's acts and the credential list.
func TestN4(t *testing.T) {
	t.Run("WindowCardShowsFirstLaunch", func(t *testing.T) {
		r, f, s := controlRig(t, openWindowState())
		c := windowCard()
		c.Window.Leads[1].Launch = ""
		f.cards[c.ID] = c
		page := r.body(t, "/cards/"+c.ID, s)
		wantAll(t, "mixed window", page, `tools / lead @ 9e8d7c… · launch <span class="mono">12·a3f09c</span>`, "web / lead @ 9e8d7c… · no launch yet", `id="approve"`)
		c.Window.Leads[0].Role = strings.Repeat("x", maxControl+1)
		if strings.Contains(r.body(t, "/cards/"+c.ID, s), `id="approve"`) {
			t.Fatal("offered approval of a truncated card")
		}
	})
	t.Run("WindowCardShowsAllFields", func(t *testing.T) {
		r, _, s := controlRig(t, openWindowState())
		w := r.getWith("/cards/"+ctlWindowID, s)
		checkHeadersGet(t, "the control card page", w, "(self)")
		page := w.Body.String()
		wantAll(t, "the window card", page,
			"<p class=\"kicker\">Desk control · window</p>\n<h1 class=\"title\">Open a control window</h1>",
			"tools home", "gate <span class=\"mono\">3f9a1c…e2</span>",
			"ataniq-desk-owner", "desk:owner",
			"desk session opened 11:41:55 UTC, 1 control connection",
			"K7Q-4MZ", "approve only if the console shows the same code",
			"tools / lead @ 9e8d7c…", "12·a3f09c", "web / lead @ 9e8d7c…", "3·77c1e0",
			"stop · start (each start needs its own card)",
			"after 30 min without an operation that changed a lead, at 19:50:07 UTC at the latest (8 h), or when the ssh session ends",
			"11:50:07 UTC",
			"no other window open · last window closed 09:58:00 UTC (idle)",
			"2 waiting (release them at the console after this window opens)",
			"1 paired credential",
			"2026-11-22 12:05 UTC", cutLess(ctlDigest('a')),
		)
		if strings.Contains(page, `id="cut"`) {
			t.Error("a whole card is marked cut")
		}
		for _, id := range []string{`id="approve"`, `id="deny"`, `id="decide"`, `data-card="` + ctlWindowID + `"`, `<script src="/static/decide.js"></script>`} {
			if !strings.Contains(page, id) {
				t.Errorf("the pending card has no %s", id)
			}
		}
		// The page was read as a card the session may decide: Offer was asked
		// for it, with every part shown whole.
		r.daemon.mu.Lock()
		offers := append([]Reading(nil), r.daemon.offers...)
		r.daemon.mu.Unlock()
		if len(offers) != 1 || offers[0].Whole != AllWhole {
			t.Errorf("offers %+v, want one with every part whole", offers)
		}
		// A renewal shows the window's fields, its own code, the window it
		// replaces and the sends that become held.
		renew := r.body(t, "/cards/"+ctlRenewID, s)
		wantAll(t, "the renew card", renew,
			"<p class=\"kicker\">Desk control · renew</p>\n<h1 class=\"title\">Renew the control window</h1>", "R5T-8WD", "another window is open",
			"epoch 3, opened 10:43:00 UTC · 14 operations", "Sends that become held", "tools / lead @ 9e8d7c…: 2",
			"stop · start (each start needs its own card)", "2 waiting")
	})

	t.Run("StartCardShowsAllFields", func(t *testing.T) {
		r, f, s := controlRig(t, openWindowState())
		page := r.body(t, "/cards/"+ctlStartID, s)
		wantAll(t, "the start card", page,
			"<h1 class=\"title\">Start tools / lead once</h1>", "tools home", "3f9a1c…e2", "ataniq-desk-owner", "desk:owner",
			"11:55:00 UTC", "under the window opened 10:43:00 UTC (epoch 3)",
			"R2D-9XK",
			"tools / lead @ 9e8d7c…", "the launch after <span class=\"mono\">12·a3f09c</span> (stopped)",
			"generation 4 · binding 5e21b7c0…",
			"revision 7 · sha256 <span class=\"mono\">5d1e…a0</span>",
			"<dt>Provider</dt><dd>provider-a · build 2.1.119</dd>",
			"<dt>Permission mode</dt><dd>acceptEdits (class edit)</dd>",
			"<dt>Remote control</dt><dd>off</dd>",
			"<dt>Workspace hooks</dt><dd>off</dd>",
			"<dt>Hook settings</dt><dd>read-only</dd>",
			"<dt>Network</dt><dd>egress provider-only rev 2</dd>",
			"<dt>Sandbox profile</dt><dd>lead-default rev 4</dd>",
			"tools/main", "provider budget: 62% of the day left",
			"7777…77",
		)
		// A role's first launch has nothing it follows.
		c := startCard()
		c.Start.Supersedes, c.Start.Outcome = "", ""
		f.mu.Lock()
		f.cards[c.ID] = c
		f.mu.Unlock()
		if first := r.body(t, "/cards/"+ctlStartID, s); !strings.Contains(first, "the first launch of this role") {
			t.Error("a first launch does not say so")
		}
		// A rule the card does not hold is shown loudly, never as a quiet word.
		c.Start.RemoteControlOff = false
		f.mu.Lock()
		f.cards[c.ID] = c
		f.mu.Unlock()
		if loud := r.body(t, "/cards/"+ctlStartID, s); !strings.Contains(loud, "remote control ON") {
			t.Error("remote control on is not shown")
		}
	})

	t.Run("ApproveWithheldWhenTruncated", func(t *testing.T) {
		long := strings.Repeat("x", maxControl+1)
		cuts := map[string]func(*ControlCard){
			"home name":      func(c *ControlCard) { c.HomeName = long },
			"account":        func(c *ControlCard) { c.Account = long },
			"a lead's role":  func(c *ControlCard) { c.Window.Leads[1].Role = long },
			"the last close": func(c *ControlCard) { c.Window.LastClosedReason = long },
			"too many leads": func(c *ControlCard) {
				for len(c.Window.Leads) <= maxControlRows {
					c.Window.Leads = append(c.Window.Leads, c.Window.Leads[0])
				}
			},
			"the port cut": func(c *ControlCard) { c.Cut = true },
		}
		for name, cut := range cuts {
			t.Run(name, func(t *testing.T) {
				r, f, s := controlRig(t, openWindowState())
				// The port offers Approve, as a port that did not look would:
				// the page does not rest on it.
				r.daemon.offer = Offer{Approve: true, Deny: true}
				c := windowCard()
				cut(&c)
				f.cards[ctlWindowID] = c
				page := r.body(t, "/cards/"+ctlWindowID, s)
				if strings.Contains(page, `id="approve"`) {
					t.Error("Approve is offered for a card the page did not show whole")
				}
				wantAll(t, "the cut card", page, `id="cut"`, "Approve is not offered", `id="deny"`)
				if strings.Contains(page, long) {
					t.Error("the page shows the long text whole")
				}
				r.daemon.mu.Lock()
				offers := append([]Reading(nil), r.daemon.offers...)
				r.daemon.mu.Unlock()
				if len(offers) != 1 || offers[0].Whole != (Whole{}) {
					t.Errorf("the port was told %+v, want nothing shown whole", offers)
				}
				// A tap that approves is not taken, and the daemon is not
				// asked for a challenge; a deny is.
				body := `{"card":"` + ctlWindowID + `","action":"approve","signed_off":[],"reason":""}`
				wantFailure(t, "an approve of a cut card", r.tap(body, s), 409, "not_allowed", sayNotAllowed+reasonControlCut+".")
				if ch, _ := r.daemon.decideCounts(); ch != 0 {
					t.Errorf("the daemon was asked for %d challenges of a cut card's approve", ch)
				}
				deny := `{"card":"` + ctlWindowID + `","action":"deny","signed_off":[],"reason":""}`
				if w := r.tap(deny, s); w.Code != 200 {
					t.Errorf("a deny of a cut card: %d %s", w.Code, w.Body)
				}
			})
		}
	})

	t.Run("CountsLabelledReported", func(t *testing.T) {
		r, _, s := controlRig(t, openWindowState())
		window := r.body(t, "/cards/"+ctlWindowID, s)
		wantReported(t, "the window card", window, "1 control connection")
		wantReported(t, "the window card", window, "2 waiting (release them at the console after this window opens)")
		wantReported(t, "the window card", window, "1 paired credential")
		wantAll(t, "the window card", window, "are reported by the AI host. The seat shows them and checks none of them.")
		renew := r.body(t, "/cards/"+ctlRenewID, s)
		wantReported(t, "the renew card", renew, "14 operations")
		wantReported(t, "the renew card", renew, "tools / lead @ 9e8d7c…: 2")
		wantReported(t, "the renew card", renew, "2 waiting")
		start := r.body(t, "/cards/"+ctlStartID, s)
		wantReported(t, "the start card", start, "1 control connection")
		wantReported(t, "the start card", start, "1 paired credential")
		unlock := r.body(t, "/cards/"+ctlUnlockID, s)
		wantReported(t, "the unlock card", unlock, "3 waiting")
		wantReported(t, "the unlock card", unlock, "2 paired credentials")
		seatCountsReported(t, r, s)
		// No count of a card is drawn bare: every digit run of a drawn
		// count's line is in a line that says who reports it.
		for what, page := range map[string]string{"window": window, "renew": renew, "start": start, "unlock": unlock} {
			if !strings.Contains(page, "are reported by the AI host") {
				t.Errorf("the %s card does not say that its counts are reported", what)
			}
		}
	})
	n4Seat(t)
}

// cutLess is the digest as the card shows it: the first 12 characters.
func cutLess(d string) string { return d[:12] }

// TestControlPagesWithoutThePort: a daemon without the control port, or a gate
// that does not offer it, shows no control card,
// and the app asks for none.
func TestControlPagesWithoutThePort(t *testing.T) {
	for name, mod := range map[string]func(*Config){
		"no port":     func(*Config) {},
		"not offered": withControl(&fakeControl{state: openWindowState()}),
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, mod)
			s := r.login(t)
			for _, path := range []string{"/cards/" + ctlWindowID} {
				w := r.getWith(path, s)
				if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), problemNotOffered.title) {
					t.Errorf("%s: %d", path, w.Code)
				}
			}
		})
	}
}

// TestControlCardPageProblems: a card the port does not have, or that the
// port answers for another id, is a problem page; a card that is decided is
// shown with no form.
func TestControlCardPageProblems(t *testing.T) {
	r, f, s := controlRig(t, openWindowState())
	if w := r.getWith("/cards/cc-nothere-1", s); w.Code != http.StatusNotFound {
		t.Errorf("a card the port lacks: %d", w.Code)
	}
	bad := windowCard()
	bad.ID = "cc-win-0002"
	f.cards[ctlWindowID] = bad
	if w := r.getWith("/cards/"+ctlWindowID, s); w.Code != http.StatusBadGateway {
		t.Errorf("a card of another id: %d", w.Code)
	}
	odd := windowCard()
	odd.BindingSHA256 = "AB"
	f.cards[ctlWindowID] = odd
	if w := r.getWith("/cards/"+ctlWindowID, s); w.Code != http.StatusBadGateway {
		t.Errorf("a card with no digest: %d", w.Code)
	}
	done := windowCard()
	done.State, done.Ended = "approved", true
	f.cards[ctlWindowID] = done
	page := r.body(t, "/cards/"+ctlWindowID, s)
	if strings.Contains(page, `id="decide"`) || strings.Contains(page, "decide.js") || !strings.Contains(page, "approved") {
		t.Error("an ended card is shown with a form, or without its state")
	}
	for _, id := range []string{"cc-", "cc--x", "cc-UP", "cc-" + strings.Repeat("a", 49)} {
		if w := r.getWith("/cards/"+id, s); w.Code != http.StatusNotFound {
			t.Errorf("%q: %d", id, w.Code)
		}
	}
}

func keyAddCard() ControlCard {
	return ControlCard{
		ID: "cc-add", Kind: ControlKindKeyAdd, Code: "P8A-6HJ", BindingSHA256: ctlDigest('a'),
		HomeName: "tools home", Gate: ctlDigest('b'), SeatKeys: 2,
		Requested: ctlTime("11:58:07"), Expires: ctlTime("12:03:07"),
		AddKey: &ControlAddKeyCard{
			Principal: "seat-owner", ID: testDisplayID,
			CredentialSHA256: testDisplayID + strings.Repeat("c", 48), KeySHA256: ctlDigest('d'),
			Kind: "vault-passkey", Model: "vault <test>\u202e", AAGUID: "00000000-0000-4000-8000-000000000001",
			BackupEligible: true, Words: strings.Fields("acorn bridge cedar delta ember falcon garden harbor"),
			Expires: ctlTime("12:03:07"),
		},
	}
}

func TestKeyAddCard(t *testing.T) {
	r, f, session := controlRig(t, ControlState{})
	c := keyAddCard()
	f.cards[c.ID] = c
	page := r.body(t, "/cards/"+c.ID, session)
	wantAll(t, "key addition", page, "Add an owner passkey",
		"Approve only if you are adding this key now, at the root terminal.",
		c.ID, c.HomeName, c.Gate, c.Code, "2 paired credentials", "<dt>Principal</dt><dd>seat-owner</dd>", ">0123456789abcdef<",
		c.AddKey.CredentialSHA256, c.AddKey.KeySHA256, "acorn bridge cedar delta ember falcon garden harbor",
		"vault-passkey", `vault &lt;test&gt;\u202e`, "Claimed, not proven", c.AddKey.AAGUID,
		"Backup eligible</dt><dd>yes", "Backup state</dt><dd>not backed up",
		"2026-11-22 11:58:07 UTC", "2026-11-22 12:03:07 UTC", `id="approve"`, `id="deny"`)
	if strings.Contains(page, "<dt>Desk</dt>") || strings.Contains(page, "console shows") {
		t.Error("a key addition shows desk instructions")
	}
	c.AddKey.Principal = ""
	page = r.body(t, "/cards/"+c.ID, session)
	wantAll(t, "unbound owner", page, "<dt>Principal</dt><dd><em>this gate's owner</em></dd>", `id="approve"`, `id="deny"`)
	c.AddKey.AAGUID = ""
	page = r.body(t, "/cards/"+c.ID, session)
	_, claims, ok := strings.Cut(page, "<h2>Claimed, not proven</h2>")
	if !ok {
		t.Fatal("missing claims heading")
	}
	claims, _, _ = strings.Cut(claims, "</dl>")
	wantAll(t, "claims", claims, "Kind and model", `AAGUID</dt><dd class="mono">none reported</dd>`, "Backup eligible", "Backup state")
	wantAll(t, "no AAGUID", page, `id="approve"`, `id="deny"`)
}

func TestKeyAddIncomplete(t *testing.T) {
	long := strings.Repeat("x", maxControl+1)
	for name, change := range map[string]func(*ControlCard){
		"cut model":         func(c *ControlCard) { c.AddKey.Model = long },
		"cut word":          func(c *ControlCard) { c.AddKey.Words[7] = long },
		"block":             func(c *ControlCard) { c.AddKey = nil },
		"model":             func(c *ControlCard) { c.AddKey.Model = "" },
		"display ID":        func(c *ControlCard) { c.AddKey.ID = "" },
		"code":              func(c *ControlCard) { c.Code = "" },
		"home":              func(c *ControlCard) { c.HomeName = "" },
		"key count":         func(c *ControlCard) { c.SeatKeys = 0 },
		"gate":              func(c *ControlCard) { c.Gate = "" },
		"desk principal":    func(c *ControlCard) { c.AddKey.Principal = "desk:owner" },
		"label as name":     func(c *ControlCard) { c.AddKey.Principal = "this gate's owner" },
		"credential digest": func(c *ControlCard) { c.AddKey.CredentialSHA256 = "" },
		"key digest":        func(c *ControlCard) { c.AddKey.KeySHA256 = "" },
		"kind":              func(c *ControlCard) { c.AddKey.Kind = "" },
		"aaguid":            func(c *ControlCard) { c.AddKey.AAGUID = "1234" },
		"cut aaguid":        func(c *ControlCard) { c.AddKey.AAGUID = long },
		"seven words":       func(c *ControlCard) { c.AddKey.Words = c.AddKey.Words[:7] },
		"blank word":        func(c *ControlCard) { c.AddKey.Words[2] = "" },
		"requested":         func(c *ControlCard) { c.Requested = time.Time{} },
		"expiry":            func(c *ControlCard) { c.AddKey.Expires = time.Time{} },
	} {
		t.Run(name, func(t *testing.T) {
			r, f, session := controlRig(t, ControlState{})
			c := keyAddCard()
			change(&c)
			f.cards[c.ID] = c
			r.daemon.offer = Offer{Approve: true, Deny: true}
			page := r.body(t, "/cards/"+c.ID, session)
			wantAll(t, name, page, `id="cut"`, "Approve is not offered", `id="deny"`)
			if strings.Contains(page, `id="approve"`) || strings.Contains(page, long) {
				t.Fatal("incomplete card offered approval or drew an unbounded field")
			}
			body := `{"card":"cc-add","action":"approve","signed_off":[],"reason":""}`
			if w := r.tap(body, session); w.Code != http.StatusConflict {
				t.Errorf("approval: %d %s", w.Code, w.Body)
			}
			if w := r.tap(strings.Replace(body, "approve", "deny", 1), session); w.Code != http.StatusOK {
				t.Errorf("denial: %d %s", w.Code, w.Body)
			}
		})
	}
}

func TestSkillBindingSeat(t *testing.T) {
	r, f, session := controlRig(t, openWindowState())
	c := startCard()
	f.cards[ctlStartID] = c
	page := r.body(t, "/cards/"+ctlStartID, session)
	wantAll(t, "unpinned", page, "<dt>Skills</dt><dd>not pinned")
	c.Start.SkillsPinned = true
	c.Start.InstructionSHA256 = strings.Repeat("a", 64)
	c.Start.Skills = []ControlSkillPack{{Name: "sample", SHA256: strings.Repeat("b", 64)}}
	f.cards[ctlStartID] = c
	page = r.body(t, "/cards/"+ctlStartID, session)
	wantAll(t, "pins", page, "Skill sample:", "bbbbbbbbbbbb", "Instruction file:", "aaaaaaaaaaaa")
	if !c.Whole() {
		t.Fatal("complete skills list withheld")
	}
	c.Start.SkillsMore = 1
	f.cards[ctlStartID] = c
	page = r.body(t, "/cards/"+ctlStartID, session)
	wantAll(t, "bounded", page, "+1 more", "Approve is not offered")
	if c.Whole() {
		t.Fatal("omitted skills permitted approval")
	}
	body := `{"card":"` + ctlStartID + `","action":"approve","signed_off":[],"reason":""}`
	wantFailure(t, "approval of omitted skills", r.tap(body, session), 409, "not_allowed", sayNotAllowed+reasonControlCut+".")
	if calls, _ := r.daemon.decideCounts(); calls != 0 {
		t.Fatal("seat requested an approval challenge")
	}
}
