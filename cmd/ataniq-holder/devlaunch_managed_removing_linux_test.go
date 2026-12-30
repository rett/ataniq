//go:build linux && ataniq_devlaunch

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ataniq/internal/inject/osc7501"
	"ataniq/internal/inject/sendtable"
	"ataniq/internal/inject/versions"
	"ataniq/internal/leadholder/injectbridge"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/terminalconsole/sessionpane"
)

// heldScreen is the recorded screen of a composer that holds typed text, by its
// name in the library's folder of one tested version.
const heldScreen = "offline-text"

// readHeldScreen returns the tested entry that has heldScreen, the permission
// mode the screen shows, the text in its composer, and the bytes that draw it.
func readHeldScreen(t *testing.T) (e versions.Entry, mode, held, draw string) {
	t.Helper()
	for _, e = range versions.Tested() {
		base := filepath.Join("..", "..", "internal", "inject", "screen", "testdata", e.Fixtures, heldScreen)
		raw, err := os.ReadFile(base + ".json")
		if err != nil {
			continue
		}
		var rec struct {
			Cols    int `json:"cols"`
			Rows    int `json:"rows"`
			CursorX int `json:"cursor_x"`
			CursorY int `json:"cursor_y"`
			Want    struct {
				Mode string `json:"mode"`
				Text string `json:"composer_text"`
			} `json:"want"`
		}
		if err := json.Unmarshal(raw, &rec); err != nil {
			t.Fatal(err)
		}
		if rec.Cols != managedCols || rec.Rows != managedRows || rec.Want.Mode == "" || rec.Want.Text == "" {
			t.Fatalf("the recorded screen is %+v, not one of the managed session's size with a mode and a text", rec)
		}
		text, err := os.ReadFile(base + ".txt")
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		b.WriteString("\x1b[?1049h\x1b[?2004h\x1b[H\x1b[2J")
		for i, line := range strings.Split(strings.TrimRight(string(text), "\n"), "\n") {
			fmt.Fprintf(&b, "\x1b[%d;1H%s", i+1, line)
		}
		fmt.Fprintf(&b, "\x1b[%d;%dH\x1b]7501;state=idle:app=%s\x07", rec.CursorY+1, rec.CursorX+1, e.App)
		return e, rec.Want.Mode, rec.Want.Text, b.String()
	}
	t.Fatalf("no tested version has the recorded screen %s", heldScreen)
	return versions.Entry{}, "", "", ""
}

// TestManagedDelivererRemoves: the deliverer that the managed holder makes for
// itself, with nothing of it replaced, is the one that removes its own earlier
// text. Over a recorded screen whose composer holds text it answers not-now,
// composer, nothing, which only a deliverer that asks the fence for a removal
// can; the canary's deliverer answers not-ready on the same screen. Neither
// writes a byte, since no version has a removal key, and no source file of the
// canary's holder makes the removing one.
func TestManagedDelivererRemoves(t *testing.T) {
	entry, mode, held, draw := readHeldScreen(t)
	tracker := &osc7501.Tracker{}
	sess, slave := partSession(t, injectbridge.Hook(tracker, nil))
	if _, err := slave.WriteString(draw); err != nil {
		t.Fatal(err)
	}
	injAwait(t, "the recorded screen and its report", func() bool {
		var text string
		sess.Screen(func(p *sessionpane.Pane, _ uint64) { text = p.TextSnapshot().Text })
		return strings.Contains(text, held) && injectbridge.Counts(tracker).Reports > 0
	})
	// The fence asks for a screen that has been quiet for 300 ms.
	time.Sleep(600 * time.Millisecond)

	p := &injectPart{
		key:     sendtable.SendKey{Runtime: entry.Runtime, Version: entry.Version, PermissionMode: mode},
		tracker: tracker, ids: newInjectIDs(injectIDsKept),
	}
	codes := &injCodes{}
	if err := p.start(partStart{Session: sess, Launch: partLaunch{Journal: codes.journal}, Stopped: make(chan struct{})}); err != nil {
		t.Fatal(err)
	}
	want := wire.InjectResult{Outcome: wire.InjectOutcomeNotNow, Reason: wire.InjectReasonComposer, Written: wire.InjectWrittenNothing}
	for _, id := range []string{"msg-1", "msg-2"} {
		got := p.Deliver(context.Background(), id, injText(id, "sample body 4f1c"))
		if strings.Contains(got.Detail, held) || strings.Contains(got.Detail, "4f1c") {
			t.Errorf("%s: the detail holds a text: %q", id, got.Detail)
		}
		detail := got.Detail
		if got.Detail = ""; got != want {
			t.Errorf("%s: the managed holder answers %+v (%s), want %+v", id, got, detail, want)
		}
	}

	canary := injectbridge.NewDeliverer(injectbridge.New(sess, injectbridge.Config{Runtime: entry.Runtime, Version: entry.Version, Tracker: tracker}), mode)
	if got := canary.Deliver(context.Background(), "msg-3", injText("msg-3", "body")); !injNotNow(got) {
		t.Errorf("a deliverer that removes nothing answers %+v, want not-now, not-ready, nothing", got)
	}
	wroteNothing(t, sess, slave)

	files, err := filepath.Glob("canary*_linux.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("the canary holder's files: %v, %v", files, err)
	}
	made := 0
	for _, name := range files {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(b, []byte("NewRemovingDeliverer")) {
			t.Errorf("%s makes a deliverer that removes text", name)
		}
		made += bytes.Count(b, []byte("injectbridge.NewDeliverer("))
	}
	if made != 1 {
		t.Errorf("the canary's holder makes its deliverer in %d places, want one", made)
	}
}

// wroteNothing shows that the terminal's other end was sent nothing so far: the
// writer types one line, and it is the first that can be read there.
func wroteNothing(t *testing.T, sess *session.Session, slave *os.File) {
	t.Helper()
	sess.Input([]byte("z\r"))
	got := make(chan string, 1)
	go func() {
		buf := make([]byte, 4096)
		n, _ := slave.Read(buf)
		got <- string(buf[:n])
	}()
	select {
	case s := <-got:
		if strings.TrimRight(s, "\r\n") != "z" {
			t.Errorf("the lead's terminal received %q, want only the writer's line", s)
		}
	case <-time.After(10 * time.Second):
		t.Error("the writer's line did not arrive")
	}
}
