package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/terminalconsole/deskgrid"
	"ataniq/internal/terminalconsole/sessionpane"
)

// What a pane can make fits the frames to a renderer, and what those carry
// fits the holder's frame. The first one below zero does not compile.
const (
	_ = uint(wire.MaxSnapshotData - deskgrid.SnapshotLimit)
	_ = uint(deskgrid.SnapshotLimit - sessionpane.MaxSnapshotBytes)
)

// frameData returns a function that unwraps an encoder's result and fails the
// test on its error.
func frameData(t *testing.T) func([]byte, error) []byte {
	return func(b []byte, err error) []byte {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
}

// snapshotOf is the snapshot of a holder's pane of that size after output.
func snapshotOf(t *testing.T, cols, rows int, output string) []byte {
	t.Helper()
	p := sessionpane.New(cols, rows, sessionpane.Options{})
	defer p.Close()
	p.Write([]byte(output))
	return frameData(t)(p.AppendSnapshot(nil))
}

// fixtureSnapshot is a blank screen with a window title, which nothing draws.
func fixtureSnapshot(t *testing.T, cols, rows int) []byte {
	t.Helper()
	return snapshotOf(t, cols, rows, "\x1b]2;SNAPSHOT-TEXT\a")
}

// holderFrames makes the frames of a holder that shows the fixture's lead.
type holderFrames struct {
	t *testing.T
	f *controlFixture
}

func (h holderFrames) frame(typ byte, payload []byte, err error) wire.Frame {
	h.t.Helper()
	return wire.Frame{Type: typ, Payload: frameData(h.t)(payload, err)}
}

func (h holderFrames) hello() wire.Frame {
	h.t.Helper()
	b, err := wire.EncodeWelcome(wire.Welcome{
		Version: wire.ProtocolVersion, Role: wire.RoleViewer, Lead: h.f.row.LeadRole,
		Epoch: h.f.row.Launch.Epoch, Runtime: "test", Caps: wire.DefaultCaps(),
	})
	return h.frame(wire.TypeWelcome, b, err)
}

func (h holderFrames) snapshot(pos uint64, screen []byte) wire.Frame {
	h.t.Helper()
	b, err := wire.EncodeSnapshot(pos, screen)
	return h.frame(wire.TypeSnapshot, b, err)
}

func (h holderFrames) output(pos uint64, text string) wire.Frame {
	h.t.Helper()
	b, err := wire.EncodeOutput(pos, []byte(text))
	return h.frame(wire.TypeOutput, b, err)
}

func (h holderFrames) notice(reason wire.Reason) wire.Frame {
	h.t.Helper()
	b, err := wire.EncodeNotice(wire.Notice{Reason: reason, Text: "text of the peer"})
	return h.frame(wire.TypeNotice, b, err)
}

func (h holderFrames) size(cols, rows int) wire.Frame {
	h.t.Helper()
	b, err := wire.EncodeSize(wire.Size{Columns: cols, Rows: rows})
	return h.frame(wire.TypeSize, b, err)
}

func (h holderFrames) check(pos uint64) wire.Frame {
	h.t.Helper()
	b, err := wire.EncodeCheck(wire.Check{Position: pos, Digest: strings.Repeat("0", wire.DigestLen)})
	return h.frame(wire.TypeCheck, b, err)
}

func (h holderFrames) role(role wire.Role) wire.Frame {
	h.t.Helper()
	info := wire.RoleInfo{Role: role}
	if role == wire.RoleWriter {
		info.WriterName, info.WriterPID, info.WriterCommand = "desk", 1, "desk"
	}
	b, err := wire.EncodeRole(info)
	return h.frame(wire.TypeRole, b, err)
}

var unknownFacts = wire.Facts{StreamEnded: wire.FactUnknown, TUIExited: wire.FactUnknown, TreeGone: wire.FactUnknown}

func (h holderFrames) modes() wire.Frame {
	h.t.Helper()
	b, err := wire.EncodeModes(wire.Modes{})
	return h.frame(wire.TypeModes, b, err)
}

func (h holderFrames) state() wire.Frame {
	h.t.Helper()
	b, err := wire.EncodeState(wire.State{Idle: wire.IdleUnknown, Facts: unknownFacts, Title: "text of the peer"})
	return h.frame(wire.TypeState, b, err)
}

func (h holderFrames) exit() wire.Frame {
	h.t.Helper()
	b, err := wire.EncodeExit(wire.Exit{Facts: unknownFacts, Counters: map[string]uint64{}, LastScreen: "text of the peer"})
	return h.frame(wire.TypeExit, b, err)
}

// lines are the stream's lines of the frames, which follow those already sent.
func (f *controlFixture) lines(frames ...wire.Frame) []byte {
	f.t.Helper()
	f.sendMu.Lock() // the frames of viewStreams come first
	defer f.sendMu.Unlock()
	var b bytes.Buffer
	for _, frame := range frames {
		lines, err := f.enc.Frame(frame.Type, frame.Payload)
		if err != nil {
			f.t.Fatal(err)
		}
		for _, line := range lines {
			b.Write(append(line, '\n'))
		}
	}
	return b.Bytes()
}

func (f *controlFixture) endLine(reason string) []byte {
	f.t.Helper()
	f.sendMu.Lock()
	defer f.sendMu.Unlock()
	return append(frameData(f.t)(f.enc.End(reason)), '\n')
}

// sendRaw writes b to the open stream at once. Its error is that of a desk that
// closed the stream.
func (f *controlFixture) sendRaw(b []byte) error {
	f.mu.Lock()
	c := f.child
	f.mu.Unlock()
	c.SetWriteDeadline(time.Now().Add(20 * time.Second))
	_, err := c.Write(b)
	return err
}

// send writes the frames to the open stream in one write.
func (f *controlFixture) send(frames ...wire.Frame) {
	f.t.Helper()
	if err := f.sendRaw(f.lines(frames...)); err != nil {
		f.t.Fatal(err)
	}
}

// view opens the view of the selected lead.
func (w *controlWorker) view() *View {
	w.t.Helper()
	w.press('v')
	if w.screen.view == nil {
		w.t.Fatalf("no view: %q", w.screen.viewError)
	}
	return w.screen.view
}

// viewEnded waits until v is over and checks its state and what the desk then
// shows, which for StateClosed is nothing.
func (w *controlWorker) viewEnded(v *View, state string) {
	w.t.Helper()
	waitClosed(w.t, v.Done(), "the end of the view")
	if v.State() != state || v.Grid() != nil {
		w.t.Fatalf("the view ended %q, picture %v, want %q", v.State(), v.Grid() != nil, state)
	}
	for w.screen.view != nil {
		w.next()
	}
	shown := state
	if state == StateClosed {
		shown = ""
	}
	if w.screen.viewError != shown {
		w.t.Fatalf("the desk shows %q after %q", w.screen.viewError, state)
	}
	page := w.painted()
	if !strings.Contains(page, shown) || strings.Contains(page, "text of the peer") {
		w.t.Fatalf("after %q:\n%s", state, page)
	}
	for _, not := range []string{"live output", "waiting for screen", StateClosed, StateFailed, StateNotReceived, StateLost, StateHolderEnded, StateLeadEnded} {
		if not != shown && strings.Contains(page, not) {
			w.t.Fatalf("after %q the desk shows %q", state, not)
		}
	}
}

// peerEOF waits until the desk closed the stream.
func (f *controlFixture) peerEOF() {
	f.t.Helper()
	waitClosed(f.t, f.viewPeerEOF, "the end of the stream")
}
