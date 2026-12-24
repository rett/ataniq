package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"

	"ataniq/internal/clientapi"
	"ataniq/internal/terminalconsole/leadctl/desk"
)

func TestPlaybackOffer(t *testing.T) {
	now := time.Unix(123456, 0)
	later := now.Add(time.Minute)
	a := clientapi.WindowTarget{Target: "a", Launch: "one"}
	plain := viewInput{
		Selected: a, Rows: 1, Now: now, RowOps: []string{clientapi.OpWindowStatus},
		Read:       statusRead{clientapi.DeskWindowStatus{Target: a.Target, Launch: a.Launch}, readOK},
		Recordings: true, Playable: true,
	}
	offers := func(name string, want bool, change func(*viewInput)) {
		t.Helper()
		in := plain
		change(&in)
		if got := deriveView(in).Play; got != want {
			t.Errorf("%s: offered %v, want %v", name, got, want)
		}
	}
	opened := func(in *viewInput) {
		in.RequestID, in.RequestRow, in.Opened = "window", a, true
		in.Read.WindowLaunch, in.Read.Epoch, in.Read.OpenedRequest, in.Read.ExpiresAt = &a.Launch, 7, "window", &later
	}
	offers("the plain case", true, func(*viewInput) {})
	offers("two rows", true, func(in *viewInput) { in.Rows = 2 })
	offers("an open window", true, opened)
	offers("a lead without a launch", true, func(in *viewInput) { in.Selected.Launch, in.Read.Launch = "", "" })

	offers("Recordings", false, func(in *viewInput) { in.Recordings = false })
	offers("Playable", false, func(in *viewInput) { in.Playable = false })
	offers("Unresolved", false, func(in *viewInput) { in.Unresolved = true })
	offers("Prompt", false, func(in *viewInput) { in.Prompt = true })
	offers("Compose", false, func(in *viewInput) { in.Compose = true })
	offers("Waiting", false, func(in *viewInput) { in.Waiting = true })
	offers("Submitting", false, func(in *viewInput) { in.Submitting = true })

	offers("a status that was not read", false, func(in *viewInput) { in.Read = statusRead{} })
	for name, outcome := range map[string]readOutcome{"not read": notRead, "refused": readRefused, "not offered": notOffered, "unknown": 99} {
		offers("a status "+name+", with its row", false, func(in *viewInput) { in.Read.Outcome = outcome })
	}
	offers("a status of another lead", false, func(in *viewInput) { in.Read.Target = "b" })
	offers("a status of another launch", false, func(in *viewInput) { in.Read.Launch = "two" })
	offers("a row without a status operation", false, func(in *viewInput) { in.RowOps = nil })
	offers("a row of root's emergency window", false, func(in *viewInput) {
		in.RowOps = []string{clientapi.OpWindowStatus, clientapi.OpWindowStopStatus}
	})
	offers("a locked desk", false, func(in *viewInput) { in.Read.Locked = true })
	offers("a locked desk with a window", false, func(in *viewInput) { opened(in); in.Read.Locked = true })

	offers("a seat code", false, func(in *viewInput) {
		opened(in)
		in.Card = clientapi.DeskCard{ID: "other", Code: "K7Q-4MZ", Expires: later}
	})
	offers("a start card", false, func(in *viewInput) { opened(in); in.StartID = "start" })
	offers("a held request that was not opened", false, func(in *viewInput) { in.RequestID, in.RequestRow = "window", a })
	offers("a pending decision", false, func(in *viewInput) { in.Read.PendingID = "window" })

	// Where each new field is filled.
	state := func() *deskScreen {
		s := viewScreen(t, nil)
		s.view = nil
		row := s.row()
		s.hasRecordings = true
		s.caps = clientapi.TargetCapabilities{row.Target: {clientapi.OpWindowStatus}}
		s.status = statusRead{clientapi.DeskWindowStatus{Target: row.Target, Launch: row.Launch.ID()}, readOK}
		return s
	}
	fills := func(name string, change func(*deskScreen), field func(viewInput) bool) {
		t.Helper()
		s := state()
		before := field(s.viewInput(now))
		if !s.viewAt(now).Play {
			t.Fatalf("%s: the screen offers no recording before the change", name)
		}
		change(s)
		if field(s.viewInput(now)) == before {
			t.Errorf("%s: viewInput does not change the field", name)
		}
		if s.viewAt(now).Play {
			t.Errorf("%s: the screen offers a recording", name)
		}
	}
	fills("no recordings line", func(s *deskScreen) { s.hasRecordings = false }, func(in viewInput) bool { return in.Recordings })
	playable := func(in viewInput) bool { return in.Playable }
	fills("no row", func(s *deskScreen) { s.index = -1 }, playable)
	fills("a target that is not the row's own ID", func(s *deskScreen) {
		s.rows[0].Target += "x"
		s.caps[s.rows[0].Target] = []string{clientapi.OpWindowStatus}
		s.status.Target = s.rows[0].Target
	}, playable)
	// The row's target is the ID of what it names, so only that name is wrong.
	named := func(change func(*clientapi.DirectoryRow)) func(*deskScreen) {
		return func(s *deskScreen) {
			row := &s.rows[0]
			change(row)
			row.Target = row.DirectoryTarget.ID()
			s.caps[row.Target] = []string{clientapi.OpWindowStatus}
			s.status.Target = row.Target
		}
	}
	fills("an empty role", named(func(r *clientapi.DirectoryRow) { r.LeadRole = "" }), playable)
	for _, project := range []string{"", "../x", "Tools", "tools/", ".", strings.Repeat("a", 64)} {
		fills("the project "+strconv.Quote(project), named(func(r *clientapi.DirectoryRow) { r.ProjectID = project }), playable)
	}
	fills("a pending command", func(s *deskScreen) {
		p := pendingCommand{target: "elsewhere", result: "Outcome unknown for command"}
		p.Op = clientapi.OpLeadSend
		s.pending.add(p)
		s.pending.cursor = s.pending.count // the result of another one is shown
	}, func(in viewInput) bool { return in.Unresolved })
	fills("a live prompt", func(s *deskScreen) {
		s.confirm.Op, s.generation = clientapi.OpDeskLock, new(confirmationGeneration)
	}, func(in viewInput) bool { return in.Prompt })
	fills("the compose screen", func(s *deskScreen) { s.compose = newComposeSession(desk.Draft{}) }, func(in viewInput) bool { return in.Compose })
	// Only the screen knows these two.
	for name, change := range map[string]func(*deskScreen){
		"waiting":    func(s *deskScreen) { s.waiting = "refreshing directory" },
		"submitting": func(s *deskScreen) { s.submitting = make(chan uint64, 1) },
	} {
		s := state()
		change(s)
		if s.viewAt(now).Play || !s.deskState.viewAt(now).Play {
			t.Errorf("%s: the screen offers %v and its state %v", name, s.viewAt(now).Play, s.deskState.viewAt(now).Play)
		}
		if s.wants(missedKey{key: 'p'}, now) {
			t.Errorf("%s: a p is wanted", name)
		}
	}
	s := state()
	if !s.wants(missedKey{key: 'p'}, now) {
		t.Error("an offered p is not wanted")
	}
	if s.hasRecordings = false; s.wants(missedKey{key: 'p'}, now) {
		t.Error("a p that is not offered is wanted")
	}
}

// guideText is s with each run of white space as one space, without those at the
// ends: the guide is wrapped, and some texts go on with a number.
func guideText(s string) string { return strings.Join(strings.Fields(s), " ") }

// Every fixed text that a recording can show is in the desk guide.
func TestPlaybackGuideWords(t *testing.T) {
	b, err := os.ReadFile("../../docs/desk-control.md")
	if err != nil {
		t.Fatal(err)
	}
	guide := guideText(string(b))

	texts := append([]string{playHint, playBusyNote, playUnavailableNote, playClosedNote}, playTexts...)
	// The constants of the frame are read from its file, so that none can be
	// left out, and no other string there may hold a word.
	f, err := parser.ParseFile(token.NewFileSet(), "playpaint_linux.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	constants := 0
	for _, decl := range f.Decls {
		gen, isGen := decl.(*ast.GenDecl)
		if isGen && gen.Tok == token.IMPORT {
			continue
		}
		ast.Inspect(decl, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			text, err := strconv.Unquote(lit.Value)
			if err != nil {
				t.Fatal(err)
			}
			switch {
			case isGen && gen.Tok == token.CONST:
				constants++
				texts = append(texts, text)
			case strings.ContainsFunc(text, unicode.IsLetter):
				t.Errorf("playpaint_linux.go has the text %q, which is no named constant", text)
			}
			return true
		})
	}
	if constants < 20 {
		t.Errorf("found %d constants of the frame", constants)
	}
	for _, text := range texts {
		if want := guideText(text); !strings.Contains(guide, want) {
			t.Errorf("the desk guide does not have %q", want)
		}
	}
	// The rule for agents, whole.
	const rule = "An agent never opens, copies or plays a recording of a lead's screen, except a capture the owner exported " +
		"from a disposable project. Only the owner names a project disposable."
	if !strings.Contains(guide, rule) {
		t.Error("the desk guide does not have the rule for agents")
	}
	if agents, err := os.ReadFile("../../AGENTS.md"); err != nil || !strings.Contains(guideText(string(agents)), rule) {
		t.Errorf("AGENTS.md has another rule (%v)", err)
	}
}
