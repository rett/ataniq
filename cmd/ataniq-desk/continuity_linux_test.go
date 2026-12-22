package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/viewwire"
)

// Use the console continuity recordings as terminal text only. The desk
// doesn't identify a provider from the directory, greeting or output.
func TestDeskTerminalContinuity(t *testing.T) {
	renderer := staticTestRenderer(t)
	for _, rec := range []struct{ version, banner, answer, digest string }{
		{"2.1.325", "v2.1.325", "gets ACK N as the whole", "ce61115aa35e4d17a84b09e5803983395c7b6a65bac4d2b1bce36e7bcd466e04"},
		{"0.169", "v0.169.0", "• ACK N", "003beb5ebf0b5103ee4fe82a9fd73e5ed9d6d1a46361b93f74ed1001bf28dbc6"},
	} {
		t.Run(rec.version, func(t *testing.T) {
			t.Parallel()
			files, err := filepath.Glob("../../internal/inject/screen/testdata/*-" + rec.version + "/idle-after-turn.txt")
			if err != nil || len(files) != 1 {
				t.Fatalf("want one recording, got %v (%v)", files, err)
			}
			raw, err := os.ReadFile(files[0])
			if err != nil {
				t.Fatal(err)
			}
			if got := fmt.Sprintf("%x", sha256.Sum256(raw)); got != rec.digest {
				t.Fatalf("recording changed: %s", got)
			}
			screen := strings.ReplaceAll(string(raw), "\n", "\r\n")
			f := newControlPeer(t)
			f.renderer = renderer
			f.row.Launch.Intent = "0123456789abcdef0123456789abcdef"
			launch := *f.row.Launch
			viewer := wire.Welcome{
				Version: wire.ProtocolVersion, Role: wire.RoleViewer, Lead: f.row.LeadRole,
				Epoch: launch.Epoch, Runtime: "test", Caps: wire.DefaultCaps(),
			}
			stale, other, writer := viewer, viewer, viewer
			stale.Epoch--
			other.Lead = "tools/other"
			writer.Role = wire.RoleWriter
			// Each open starts with the first half of the screen in the
			// holder's snapshot, under a private title, and the rest is output.
			// The peer redraws at a later position while the launch stays put.
			before := "BEFORE-DETACH\r\n" + screen
			after := "AFTER-DETACH\r\n" + screen
			f.viewStreams = [][]wire.Frame{
				recordedView(t, viewer, 1, before),
				recordedView(t, stale, 0, ""),
				recordedView(t, other, 0, ""),
				recordedView(t, writer, 0, ""),
				recordedView(t, viewer, uint64(len(before))+100, after),
			}
			w := f.worker()
			const rows = 50
			if pane, _ := deskPane(f.row, rows, testCols, 1); pane.Rows != continuityPane {
				t.Fatalf("a pane of %d rows", pane.Rows)
			}
			press := func(key byte) { w.pressAt(key, rows, testCols) }
			page := func() string { return string(w.screen.paint(rows, testCols, time.Now())) }
			details := "Recorded launch epoch 12  intent " + launch.Intent + "  Provider unverified"
			closed := func() {
				t.Helper()
				select {
				case <-f.viewPeerEOF:
				case <-time.After(time.Second):
					t.Fatal("viewer did not close its stream")
				}
				text := page()
				if w.screen.view != nil || strings.Contains(text, "live output") || strings.Contains(text, "greeting matched") ||
					strings.Contains(text, rec.banner) || strings.Contains(text, rec.answer) {
					t.Fatal("closed stream retained live status or output")
				}
			}
			open := func(marker string) {
				t.Helper()
				press('v')
				if w.screen.view == nil {
					t.Fatalf("no viewer: %s", w.screen.viewError)
				}
				waitGrid(t, w.screen.view, "? for shortcuts")
				// Ordinary typing and unavailable start/stop keys must neither
				// reach the viewer stream nor acquire control of the launch.
				for _, key := range []byte("zsxy") {
					press(key)
					if w.screen.promptLive() || w.screen.selection().Epoch != 0 {
						t.Fatalf("%c opened a prompt or acquired a control window", key)
					}
				}
				text := page()
				for _, want := range []string{details, "view tier", "live output", "greeting matched lead and epoch only",
					marker, rec.banner, rec.answer, "? for shortcuts"} {
					if strings.Count(text, want) != 1 {
						t.Fatalf("expected one %q on the desk", want)
					}
				}
				if strings.Contains(text, "SNAPSHOT-TEXT") || strings.Contains(text, "View unavailable") ||
					(marker == "AFTER-DETACH" && strings.Contains(text, "BEFORE-DETACH")) {
					t.Fatal("view exposed the title, stale output or a previous failure")
				}
			}

			open("BEFORE-DETACH")
			press('v')
			closed()
			press('z')
			if !strings.Contains(page(), details) || w.screen.view != nil {
				t.Fatal("detach lost the launch or automatically reopened the pane")
			}
			f.checkOperations(0, viewwire.OpViewOpen)
			for _, bad := range []string{"stale epoch", "wrong lead", "writer role"} {
				press('v')
				closed()
				if !strings.Contains(page(), "View unavailable") || !strings.Contains(page(), details) {
					t.Fatalf("%s did not fail closed on the original selection", bad)
				}
			}
			open("AFTER-DETACH")

			// A directory refresh changes only the final intent digit.
			// The greeting cannot attest to intent. Drop the old stream.
			next := clientapi.DirectoryLaunch{Epoch: launch.Epoch, Intent: launch.Intent[:31] + "b"}
			f.mu.Lock()
			f.row.Launch = &next
			f.mu.Unlock()
			w.next()
			if row := w.screen.row(); row.Launch != nil && *row.Launch == launch {
				w.next() // a refresh already in flight could still contain the old row
			}
			closed()
			if !strings.Contains(page(), next.Intent+"  Provider unverified") {
				t.Fatal("refresh did not show the replacement launch")
			}
			const view = viewwire.OpViewOpen
			f.checkOperations(0, view, view, view, view, view)
		})
	}
}

// continuityPane is the height of the pane on the test's 50 rows.
const continuityPane = 43

// recordedView is a stream that shows output: half of it in the snapshot at pos,
// which is a real pane's, and the rest after it.
func recordedView(t *testing.T, greeting wire.Welcome, pos uint64, output string) []wire.Frame {
	t.Helper()
	welcome, err := wire.EncodeWelcome(greeting)
	if err != nil {
		t.Fatal(err)
	}
	frames := []wire.Frame{{Type: wire.TypeWelcome, Payload: welcome}}
	if output == "" {
		return frames
	}
	lines := strings.SplitAfter(output, "\n")
	half := strings.Join(lines[:len(lines)/2], "")
	snap, err := wire.EncodeSnapshot(pos, snapshotOf(t, testCols, continuityPane, "\x1b]2;SNAPSHOT-TEXT\a"+half))
	if err != nil {
		t.Fatal(err)
	}
	out, err := wire.EncodeOutput(pos, []byte(output[len(half):]))
	if err != nil {
		t.Fatal(err)
	}
	return append(frames, wire.Frame{Type: wire.TypeSnapshot, Payload: snap}, wire.Frame{Type: wire.TypeOutput, Payload: out})
}
