package seatapp

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

// fullDeskState is a state with everything the Desk page can show: two cards
// that wait, one of them of no desk; a desk with an open window, and one that
// is locked and whose brake is off; and a passkey the owner has not seen.
func fullDeskState() ControlState {
	st := openWindowState()
	st.Desks = append(st.Desks, ControlDesk{Principal: "desk:second", Account: "ataniq-desk-second", Locked: true, BrakeOff: true})
	st.Pending = append(st.Pending, ControlItem{ID: "cc-remove", Kind: "key-remove", Asked: ctlTime("11:58:00"), Expires: ctlTime("12:03:00")})
	st.Credentials = append(st.Credentials, ControlCredential{ID: otherDisplayID, Kind: "roaming-security-key", Paired: ctlTime("11:59:00"), New: true})
	return st
}

// deskLines is the content of the Desk page as lines of plain text, in the
// page's order: a fact as "name: value", a group's name as "# name", each form
// of the seat's acts as its buttons, "[act] [act]". It ends at the footer.
func deskLines(t *testing.T, page string) []string {
	t.Helper()
	_, main, _ := strings.Cut(page, mainOpen)
	main, _, found := strings.Cut(main, `<footer class="leave">`)
	if !found {
		t.Fatalf("the page has no footer: %s", page)
	}
	for _, f := range actsForms(t, main) {
		var asks []string
		for _, a := range f.acts {
			_, words, _ := strings.Cut(a, ": ")
			asks = append(asks, "["+words+"]")
		}
		at := actsFormRe.FindStringIndex(main)
		main = main[:at[0]] + strings.Join(asks, " ") + main[at[1]:]
	}
	main = strings.ReplaceAll(main, "</dt>", ": </dt>")
	main = regexp.MustCompile(`<h2[^>]*>`).ReplaceAllString(main, "$0# ")
	var out []string
	for _, line := range strings.Split(main, "\n") {
		if line = strings.TrimSpace(plain(line)); line != "" {
			out = append(out, line)
		}
	}
	return out
}

// wantLines fails the test at the first line that is not the one wanted.
func wantLines(t *testing.T, what string, got, want []string) {
	t.Helper()
	for i := 0; i < len(got) || i < len(want); i++ {
		switch {
		case i >= len(got):
			t.Errorf("%s: the page ends before %q", what, want[i])
		case i >= len(want):
			t.Errorf("%s: the page goes on with %q", what, got[i])
		case got[i] != want[i]:
			t.Errorf("%s, line %d:\n got %q\nwant %q", what, i, got[i], want[i])
		default:
			continue
		}
		return
	}
}

const (
	deskCounts = "Every count and time on this page is reported by the AI host. The seat shows it and checks none of it."
	deskBack   = "Back to the cards"
)

// TestDeskPageOrder holds the whole content of the Desk page for a state with
// everything in it: the note, the cards that wait, what needs attention, each
// desk and each passkey with its facts and its own acts, in that order, every
// fact once in its place, and nothing beside them.
func TestDeskPageOrder(t *testing.T) {
	r, _, s := controlRig(t, fullDeskState())
	page := r.body(t, "/control/?note=stale", s)
	wantLines(t, "the full page", deskLines(t, page), []string{
		"Desk control",
		"The window had changed. Nothing was done. Look at the desk again.",
		deskCounts,
		"# Waiting for you",
		"start request", "Desk desk:owner", "Asked 2026-11-22 11:55 UTC", "Ends 2026-11-22 12:10 UTC, in 10 min", "cc-start-0001",
		"key-remove request", "Asked 2026-11-22 11:58 UTC", "Ends 2026-11-22 12:03 UTC, in 3 min", "cc-remove",
		"# Needs attention",
		"! Locked: Desk desk:second",
		"! Brake off: Desk desk:second",
		"! New passkey: " + otherDisplayID,
		"# Desk desk:owner",
		"Account: ataniq-desk-owner",
		"Window: open since 2026-11-22 10:43 UTC for 2 leads · 14 operations " + reported,
		"[Close window] [Lock this desk] [Brake off for this desk]",
		"# Desk desk:second",
		"Account: ataniq-desk-second",
		"Window: No window is open.",
		"Lock: ! Locked: the desk's requests are refused.",
		"Brake: ! The brake is switched off for this desk.",
		"[Unlock this desk]",
		"# Paired passkeys",
		"The desk reports 2 paired passkeys " + reported + ".",
		"Passkey: " + testDisplayID,
		"Kind: platform-passkey (claimed by the authenticator, not attested)",
		"Paired: 2026-11-22 08:00 UTC",
		"[Review passkey removal]",
		"Passkey: " + otherDisplayID,
		"Kind: roaming-security-key (claimed by the authenticator, not attested)",
		"Paired: 2026-11-22 11:59 UTC",
		"New: ! New passkey, paired since you last looked. If you did not pair it, review it for removal.",
		"[Review passkey removal]",
		deskBack,
	})
	// Each form names its own desk or passkey, and a close its window.
	_, main, _ := strings.Cut(page, mainOpen)
	wantForms(t, "the full page", actsForms(t, main), []actsForm{
		{[]string{"principal=desk:owner", "epoch=3"}, []string{"close: Close window", "lock: Lock this desk", "brake-off: Brake off for this desk"}},
		{[]string{"principal=desk:second"}, []string{"unlock: Unlock this desk"}},
		{[]string{"remove_key_id=" + testDisplayID}, []string{"key-remove: Review passkey removal"}},
		{[]string{"remove_key_id=" + otherDisplayID}, []string{"key-remove: Review passkey removal"}},
	})
	// A waiting card is one link, which holds all its row says.
	rows := regexp.MustCompile(`(?s)<li><a class="panel ask" href="([^"]*)">(.*?)</a></li>`).FindAllStringSubmatch(main, -1)
	if len(rows) != 2 || rows[0][1] != "/cards/cc-start-0001" || rows[1][1] != "/cards/cc-remove" {
		t.Errorf("the waiting cards' links are %q", rows)
	}
}

// TestDeskPageEmpty: a list that is empty says so in its place, and nothing
// needs attention.
func TestDeskPageEmpty(t *testing.T) {
	r, _, s := controlRig(t, ControlState{})
	wantLines(t, "the empty page", deskLines(t, r.body(t, "/control/", s)), []string{
		"Desk control", deskCounts,
		"# Waiting for you", "No control card is waiting.",
		"# Desks", "The desk reports no desk.",
		"# Paired passkeys", "The desk reports 0 paired passkeys " + reported + ".",
		deskBack,
	})
}

// TestDeskPageAttention: the page has "Needs attention" only for a desk that
// is locked, a brake that is off or a new passkey, each by itself, and names
// that thing alone. A desk whose brake is off can still be locked, and one
// that is locked can still have its brake switched off.
func TestDeskPageAttention(t *testing.T) {
	for _, tc := range []struct {
		name string
		mod  func(*ControlState)
		want []string
		acts string
	}{
		{"nothing", func(*ControlState) {}, nil, "[Close window] [Lock this desk] [Brake off for this desk]"},
		{"locked", func(st *ControlState) { st.Desks[0].Locked, st.Desks[0].Window = true, nil },
			[]string{"! Locked: Desk desk:owner"}, "[Brake off for this desk] [Unlock this desk]"},
		{"brake off", func(st *ControlState) { st.Desks[0].BrakeOff = true },
			[]string{"! Brake off: Desk desk:owner"}, "[Close window] [Lock this desk] [Unlock this desk]"},
		{"new passkey", func(st *ControlState) { st.Credentials[0].New = true },
			[]string{"! New passkey: " + testDisplayID}, "[Close window] [Lock this desk] [Brake off for this desk]"},
	} {
		st := openWindowState()
		tc.mod(&st)
		r, _, s := controlRig(t, st)
		lines := deskLines(t, r.body(t, "/control/", s))
		var got []string
		if i := slices.Index(lines, "# Needs attention"); i >= 0 {
			got = lines[i+1:]
			got = got[:slices.IndexFunc(got, func(l string) bool { return strings.HasPrefix(l, "# ") })]
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: needs attention %q, want %q", tc.name, got, tc.want)
		}
		if !slices.Contains(lines, tc.acts) {
			t.Errorf("%s: no acts %q in %q", tc.name, tc.acts, lines)
		}
	}
}

// TestDeskPageWaitingRow: a waiting card says what the state knows of it and
// nothing it does not: a time that is missing is said once, a hostile text is
// shown as text, and no row names a lead or another card.
func TestDeskPageWaitingRow(t *testing.T) {
	st := openWindowState()
	st.Pending = []ControlItem{{ID: ctlWindowID, Kind: "<b>window</b>", Principal: "desk:owner\x1b[2J"}}
	r, _, s := controlRig(t, st)
	lines := deskLines(t, r.body(t, "/control/", s))
	at := slices.Index(lines, "# Waiting for you")
	wantLines(t, "the row", lines[at+1:at+6], []string{
		"<b>window</b> request", `Desk desk:owner\u001b[2J`, "Asked unknown", "Ends unknown", ctlWindowID,
	})
	if lines[at+6] != "# Desk desk:owner" {
		t.Errorf("after the row stands %q", lines[at+6])
	}
}

// TestStyleSheetDeskPage checks the look of the Desk page's own classes: a
// waiting card's whole panel is its link and a touch target, underlined where
// its name stands; the acts stand on the panel they belong to; and the count
// of the passkeys stays one sentence.
func TestStyleSheetDeskPage(t *testing.T) {
	css := newRig(t).do("GET", "/static/app.css", nil, nil).Body.String()
	for head, wants := range map[string][]string{
		"\n.ask {":              {"display: block;", "min-height: 44px;", "color: var(--fg);"},
		"\n.ask .what {":        {"text-decoration: underline;"},
		"\n.stack {":            {"gap: 12px;", "list-style: none;"},
		"\n.fact-group .acts {": {"background: var(--panel);", "border-radius: 6px;", "margin-top: -12px;"},
		"\n.strip .meta,\n.fact-group > p .meta {": {"display: inline;"},
	} {
		rule := ruleOf(t, css, head)
		for _, want := range wants {
			if !strings.Contains(rule, want) {
				t.Errorf("%s lacks %q", strings.TrimSpace(head), want)
			}
		}
	}
}
