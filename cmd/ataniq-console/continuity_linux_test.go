//go:build linux

package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/pack"
	"ataniq/internal/terminalconsole/sessionpane"
)

// Pin the reviewed text, including the banner's exact build spelling. Read
// declarations as data without importing a provider or injection package.
type terminalFixture struct {
	version, bannerVersion, answer, digest string
}

var terminalFixtures = []terminalFixture{
	{"2.1.325", "2.1.325", "gets ACK N as the whole", "ce61115aa35e4d17a84b09e5803983395c7b6a65bac4d2b1bce36e7bcd466e04"},
	{"0.169", "0.169.0", "• ACK N", "003beb5ebf0b5103ee4fe82a9fd73e5ed9d6d1a46361b93f74ed1001bf28dbc6"},
}

func (f terminalFixture) hasAnswer(text string) bool {
	return strings.Count(text, f.answer) == 1
}

func (f terminalFixture) load(t *testing.T) (banner, screen string) {
	t.Helper()
	const root = "../../internal/inject/screen/testdata"
	dirs, err := filepath.Glob(filepath.Join(root, "*-"+f.version))
	if err != nil || len(dirs) != 1 {
		t.Fatalf("want one recorded directory for %s, got %v (%v)", f.version, dirs, err)
	}
	name := strings.TrimSuffix(filepath.Base(dirs[0]), "-"+f.version)
	raw, err := os.ReadFile(filepath.Join("../../packs", name, pack.ManifestPath))
	if err != nil {
		t.Fatal(err)
	}
	d, err := pack.DecodeDeclaration(map[string][]byte{pack.ManifestPath: raw}, pack.BindLayout{})
	if err != nil {
		t.Fatal(err)
	}
	source := strings.TrimPrefix(dirs[0], "../../")
	if string(d.Manifest.Name) != name || !slices.ContainsFunc(d.Manifest.Builds, func(b pack.Build) bool {
		return b.Version == f.version && b.Source == source && slices.Contains(b.Transports, pack.Terminal) &&
			(b.Version == f.bannerVersion || slices.Contains(b.Aliases, f.bannerVersion))
	}) {
		t.Fatalf("no matching terminal build for %s (%s)", source, f.bannerVersion)
	}
	data, err := os.ReadFile(filepath.Join(dirs[0], "idle-after-turn.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != f.digest {
		t.Fatalf("%s idle-after-turn changed: %s", source, got)
	}
	// Skip the logo. The display name and build must survive rendering.
	line := strings.Split(string(data), "\n")[1]
	_, suffix, ok := strings.Cut(line, d.Manifest.Display)
	if !ok || !strings.Contains(suffix, "v"+f.bannerVersion) {
		t.Fatalf("%s: wrong build banner %q", source, line)
	}
	return d.Manifest.Display + suffix, strings.ReplaceAll(string(data), "\n", "\r\n")
}

// The first two lines hold a marker and the first echo. The 36 recorded
// rows follow. Replace only the marker after the second echo, then leave
// the cursor below both echoes so a duplicate byte stays visible.
const advanceScreen = "\x1b[H\x1b[2KAFTER-DETACH\x1b[40;1H"

func TestTerminalFixtures(t *testing.T) {
	for _, f := range terminalFixtures {
		t.Run(f.version, func(t *testing.T) {
			banner, screen := f.load(t)
			p := sessionpane.New(130, 45, sessionpane.Options{})
			defer p.Close()
			p.Write([]byte("BEFORE-DETACH\r\nRX:61\r\n" + screen + "RX:62\r\n" + advanceScreen))
			snap, err := p.AppendSnapshot(nil)
			if err != nil {
				t.Fatal(err)
			}
			next := sessionpane.New(130, 45, sessionpane.Options{})
			defer next.Close()
			if err := next.Restore(snap); err != nil {
				t.Fatal(err)
			}
			next.Write([]byte("RX:63\r\n"))
			text := next.TextSnapshot().Text
			// Stop at the end of the prompt, which itself quotes ACK N.
			const promptEnd = "else, and use no tools for it."
			before, _, ok := strings.Cut(text, promptEnd)
			if !ok || !strings.Contains(before, "ACK N") {
				t.Fatalf("missing recorded prompt:\n%s", text)
			}
			if f.hasAnswer(before + promptEnd) {
				t.Fatalf("prompt alone matched the answer %q", f.answer)
			}
			if !strings.HasPrefix(text, "AFTER-DETACH\nRX:61\n") || strings.Count(text, banner) != 1 ||
				!f.hasAnswer(text) || !strings.Contains(text, "? for shortcuts") || !strings.Contains(text, "\nRX:62\nRX:63\n") {
				t.Fatalf("fixture or echoes lost:\n%s", text)
			}
		})
	}
}

func (h *holder) attachForContinuity(role wire.Role, used, banner string) (*driver, string) {
	t := h.t
	t.Helper()
	var args []string
	label := "writer"
	if role == wire.RoleViewer {
		args, label = []string{"--viewer"}, "read-only viewer"
	}
	// A 130x45 session pane, including on the first Hello.
	d := h.attachConsoleAt(208, 68, args...)
	if used != "" {
		writeTicket(t, d.ticket, used)
		d.waitViewAll("WAITING FOR A TICKET", "refused the ticket")
		if strings.Contains(d.view(), banner) || d.received() != "" {
			t.Fatal("a spent ticket exposed session data")
		}
	}
	ticket := h.ticket(role)
	if ticket == used {
		t.Fatal("ticket reused")
	}
	writeTicket(t, d.ticket, ticket)
	d.waitViewAll("Connection: attached", "Runtime: fake 1.2.3",
		fmt.Sprintf("live scratch session · lead %s · %s · epoch %d", leadName, label, holderEpoch))
	if used != "" && !strings.Contains(d.view(), "AFTER-DETACH") {
		t.Fatal("reattached without the current screen")
	}
	d.focusSession()
	if role == wire.RoleWriter {
		d.waitPasteMode()
	}
	return d, ticket
}

func (h *holder) detachConsole(d *driver, count int) {
	h.t.Helper()
	d.send(ctrlBackslash)
	d.waitView("CONSOLE FOCUS")
	d.typ("q")
	d.waitQuit()
	h.waitDetaches(count)
}

func TestTerminalContinuity(t *testing.T) {
	for _, f := range terminalFixtures {
		t.Run(f.version, func(t *testing.T) {
			banner, screen := f.load(t)
			// Only fixed verbs and hex arguments. Wait for the scratch writer
			// to size the PTY before printing the recorded screen.
			h := startHolder(t, "raw; mode paste; say BEFORE-DETACH; echo 1; print "+hexOf(screen)+
				"; echo 1; print "+hexOf(advanceScreen)+"; echo")
			pid := h.sess.Pid()
			check := func(writer, viewer bool) {
				t.Helper()
				r := h.request(wire.Request{Op: wire.OpStatus, Epoch: holderEpoch})
				s := r.Status
				if !r.OK || s == nil || s.Lead != leadName || s.Epoch != holderEpoch || s.Runtime != "fake" ||
					s.WriterPresent != writer || s.ViewerPresent != viewer || s.Counters["viewer_input_refused"] != 0 ||
					s.Facts.StreamEnded != wire.FactNo || s.Facts.TUIExited != wire.FactNo || pid <= 0 || h.sess.Pid() != pid {
					t.Fatalf("want same holder, writer=%t viewer=%t and no viewer input: %+v", writer, viewer, s)
				}
			}
			expect := func(d *driver, marker, input string) {
				t.Helper()
				d.waitViewAll(banner, f.answer, "? for shortcuts", marker)
				d.waitReceived(hexOf(input))
				view := d.view()
				if strings.Count(view, banner) != 1 || !f.hasAnswer(view) || strings.Count(view, marker) != 1 ||
					(marker == "AFTER-DETACH" && strings.Contains(view, "BEFORE-DETACH")) {
					t.Fatalf("stale or duplicated screen:\n%s", view)
				}
			}

			writer, writerTicket := h.attachForContinuity(wire.RoleWriter, "", banner)
			writer.waitView("BEFORE-DETACH")
			writer.typ("a")
			expect(writer, "BEFORE-DETACH", "a")
			viewer, viewerTicket := h.attachForContinuity(wire.RoleViewer, "", banner)
			expect(viewer, "BEFORE-DETACH", "a")
			check(true, true)
			viewer.typ("x")
			viewer.send(tea.PasteMsg{Content: "paste"})
			h.detachConsole(viewer, 1)
			check(true, false)

			// Advance while the viewer is away, then leave no client attached.
			writer.typ("b")
			expect(writer, "AFTER-DETACH", "ab")
			h.detachConsole(writer, 2)
			check(false, false)

			viewer, _ = h.attachForContinuity(wire.RoleViewer, viewerTicket, banner)
			check(false, true)
			expect(viewer, "AFTER-DETACH", "ab")
			viewer.typ("y")
			viewer.send(tea.PasteMsg{Content: "again"})

			writer, _ = h.attachForContinuity(wire.RoleWriter, writerTicket, banner)
			check(true, true)
			expect(writer, "AFTER-DETACH", "ab")
			writer.typ("c")
			expect(writer, "AFTER-DETACH", "abc")
			expect(viewer, "AFTER-DETACH", "abc")
			h.detachConsole(viewer, 3)
			check(true, false)
			h.detachConsole(writer, 4)
			check(false, false)
		})
	}
}
