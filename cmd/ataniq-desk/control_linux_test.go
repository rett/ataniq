package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/terminalconsole/deskgrid"
	"ataniq/internal/terminalconsole/leadctl/desk"
	"ataniq/internal/viewwire"
	"golang.org/x/sys/unix"
)

const (
	testRows = 14
	testCols = 148
	windowID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	startID  = "cc-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// The fixture begins after the authenticated greeting. The existing UID
// cases cover the bytes before it. Both parent and child speak the v2 wire.
type controlFixture struct {
	pauseOp       string
	paused        chan any
	resume        chan struct{}
	afterRequest  func()
	viewPeerEOF   chan struct{}
	signals       chan os.Signal
	ticks         chan time.Time
	advancePrompt func(time.Duration)

	t                *testing.T
	master           *os.File
	screen           *sink
	row              clientapi.DirectoryRow
	mu               sync.Mutex
	parent           net.Conn
	child            net.Conn
	client           net.Conn
	viewToken        string // consumed on the next view-stream open
	viewSerial       int
	viewStreams      [][]wire.Frame      // optional, one greeting and its frames per open
	joinStream       func([]byte) []byte // optional, see writeLead
	snapshot         []byte              // the screen of a stream that is not in viewStreams
	sendMu           sync.Mutex          // held while frames are written to child
	enc              *viewwire.Encoder
	tuneViews        func(*Views) // optional, before the worker starts
	views            *Views       // the worker's, once it started
	renderer         string       // worker's test renderer, defaults to hostile-grid
	refuseOpens      int
	refuseLists      int
	refuseOp         string
	directoryVersion int
	directoryOps     []string // overrides the directory offer when set
	requests         []clientapi.Request
	epoch            uint64
	pending          string
	approved         bool
	approveOnStatus  bool
	nextStartID      string
	grantLifetime    time.Duration
	dialog           bool
	count            int
	omitWindowOps    bool
	omitView         bool
	// omitStatusOp stands for a root break-glass window: the daemon then
	// offers neither window.status nor window.request on the row, and still
	// offers the connection's close and lock.
	omitStatusOp       bool
	locked             bool
	loseLockReceipt    bool
	journalUnavailable bool
	noRows             bool
	// dropOp closes the parent's connection, once, when this operation arrives.
	dropOp      string
	lookupReply any
	leadResult  string
	// refuseCode is the error code of refuseOp's refusal (forbidden when empty).
	refuseCode clientapi.ErrorCode
	// badStatus answers window.status with a reply that is not a status.
	badStatus bool
	// lateExpiry makes window.status report the pending card as already
	// expired, as when the daemon has not yet swept it.
	lateExpiry      bool
	replyWallOffset time.Duration // simulated wall offset when the peer forms a pending reply
	windowLifetime  time.Duration
	// steady, when set, makes two reads of a world that did not change the
	// same to the desk, as they are with the daemon: the status counts its
	// deadlines from this time, each reply with another jitter of under a
	// millisecond. Unset, every hello differs from the last in a capability
	// that no row has. So every refresh publishes a screen, and a test can wait
	// for the next one (see controlWorker.next) without changing the world.
	steady time.Time
	// others are rows of other leads that the directory keeps showing.
	others []clientapi.DirectoryRow
	// Extra leads have independent offers and status. By default a row
	// reports the connection opening just as the daemon does.
	otherOps       []string
	otherClosed    bool
	openingID      string // overrides the opening reported by status
	omitHeldLaunch bool
	windowLaunch   *string // window reference independent of the listing
	rootStatus     *clientapi.DeskStopStatus
	// sendOffered makes window.status offer send (offered_ops), and
	// sendGranted gives an open window's row lead.send, as a window whose
	// request named send has it. No daemon handler is used: lead.send is
	// answered with the next of sendReceipts, or done.
	sendOffered, sendGranted bool
	sendReceipts             []clientapi.LeadReceipt
	// sendRefusals, while it has any, answers lead.send with the next as
	// the daemon's refusal before admission: clientapi.SendRefusal of the
	// word, or the raw word when it is not one of the list.
	sendRefusals []string
	// The same for an interrupt: interruptOffered in the status,
	// interruptGranted for lead.interrupt on the row, whose answer is the
	// next of interruptReceipts, or done, and of interruptRefusals first.
	interruptOffered, interruptGranted bool
	interruptReceipts                  []clientapi.LeadReceipt
	interruptRefusals                  []string
	terminal                           *deskTerminal // the session's, with startTerminal
}

func newControlPeer(t *testing.T) *controlFixture {
	f := &controlFixture{t: t, count: 2, nextStartID: startID, grantLifetime: 5 * time.Minute, windowLifetime: time.Minute}
	f.viewPeerEOF = make(chan struct{}, 1)
	f.row = clientapi.DirectoryRow{DirectoryTarget: clientapi.DirectoryTarget{Authority: "test-home", ProjectID: "tools", LeadRole: "tools/lead", Generation: 1, BindingID: "binding"}, Launch: &clientapi.DirectoryLaunch{Epoch: 12, Intent: strings.Repeat("a", 32)}}
	f.row.Target = f.row.DirectoryTarget.ID()
	f.snapshot = fixtureSnapshot(t, testCols, 7)
	return f
}

func newControlFixture(t *testing.T) *controlFixture {
	f := newControlPeer(t)
	f.startTerminal()
	return f
}

func (f *controlFixture) startTerminal() {
	t := f.t
	master, slave := openPty(t)
	if err := unix.IoctlSetWinsize(int(slave.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: testRows, Col: testCols}); err != nil {
		t.Fatal(err)
	}
	f.master, f.screen = master, newSink(master)
	d, _, _ := testDeps(t, slave, slave, nil, 0)
	f.signals = make(chan os.Signal)
	d.signals = func() (<-chan os.Signal, func()) { return f.signals, func() {} }
	views := testViews()
	views.args = []string{"hostile-grid"}
	if f.tuneViews != nil {
		f.tuneViews(views)
	}
	client, _ := f.dial()
	f.client = client
	done := make(chan error, 1)
	var terminal deskTerminal
	f.terminal = &terminal
	f.ticks = make(chan time.Time)
	terminal.ticks = f.ticks
	f.advancePrompt = advanceAndArm(t, &terminal, fakePromptClock(&terminal))
	go func() { done <- terminal.session(d, client, f.dial, views) }()
	t.Cleanup(func() {
		close(f.signals)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("session failed to quit")
		}
		client.Close()
	})
}
func (f *controlFixture) dial() (net.Conn, error) {
	c, peer := net.Pipe()
	go func() {
		defer peer.Close()
		br := bufio.NewReader(peer)
		line, err := br.ReadBytes('\n')
		if err != nil {
			return
		}
		var open struct {
			Kind      string
			RequestID string `json:"request_id"`
			Token     string
		}
		if json.Unmarshal(line, &open) != nil {
			return
		}
		var frames []wire.Frame
		f.mu.Lock()
		if open.Kind != "control" {
			want, err := viewwire.EncodeOpen(open.RequestID, f.viewToken)
			if err != nil || !bytes.Equal(line, append(want, '\n')) {
				f.mu.Unlock()
				f.t.Error("unexpected view open or reused token")
				return
			}
			f.viewToken = ""
			if f.viewStreams != nil {
				if f.viewSerial > len(f.viewStreams) {
					f.mu.Unlock()
					f.t.Error("unexpected extra view stream")
					return
				}
				frames = f.viewStreams[f.viewSerial-1]
			}
		}
		refuse := open.Kind == "control" && f.refuseOpens > 0
		if refuse {
			f.refuseOpens--
		}
		f.mu.Unlock()
		if refuse {
			fmt.Fprintf(peer, `{"protocol":"%s","request_id":"%s","ok":false,"error":{"code":"forbidden","message":"the managed request is not authorized"}}`+"\n", clientapi.ProtocolV2, open.RequestID)
			return
		}
		answer := func(id string, result any) error {
			return json.NewEncoder(peer).Encode(map[string]any{"protocol": clientapi.ProtocolV2, "request_id": id, "ok": true, "result": result})
		}
		if err := answer(open.RequestID, clientapi.OpenResult{Kind: open.Kind, Conn: "12345678"}); err != nil {
			return
		}
		if open.Kind == "view-stream" {
			f.mu.Lock()
			f.child = peer
			f.mu.Unlock()
			f.writeLead(peer, br, frames)
			return
		}
		f.mu.Lock()
		f.parent = peer
		f.mu.Unlock()
		for {
			line, err := br.ReadBytes('\n')
			if err != nil {
				return
			}
			var r clientapi.Request
			if json.Unmarshal(line, &r) != nil {
				return
			}
			f.mu.Lock()
			result := f.resultLocked(r)
			var resume chan struct{}
			if r.Op == f.pauseOp {
				resume = f.resume
				f.paused <- result
				f.pauseOp = ""
			}
			f.mu.Unlock()
			if resume != nil {
				<-resume
			}
			if _, ok := result.(dropConn); ok {
				return
			}
			if refusal, ok := result.(clientapi.ErrorBody); ok {
				if err := json.NewEncoder(peer).Encode(clientapi.Response{Protocol: clientapi.ProtocolV2, RequestID: r.RequestID, Error: &refusal}); err != nil {
					return
				}
				continue
			}
			if r.Op == clientapi.OpDeskLock && f.loseLockReceipt {
				return
			}
			if err := answer(r.RequestID, result); err != nil || r.Op == clientapi.OpDeskLock {
				return
			}
		}
	}()
	return c, nil
}

// dropConn is the result that makes the fixture close the parent's connection
// instead of answering.
type dropConn struct{}

func (f *controlFixture) resultLocked(r clientapi.Request) any {
	f.requests = append(f.requests, r)
	if r.Op == f.dropOp {
		f.dropOp = ""
		return dropConn{}
	}
	if r.Op == f.refuseOp {
		code := clientapi.CodeForbidden
		if f.refuseCode != "" {
			code = f.refuseCode
		}
		return clientapi.ErrorBody{Code: code, Message: "operation refused"}
	}
	from := time.Now() // what the deadlines of a status count from
	if !f.steady.IsZero() {
		from = f.steady.Add(time.Duration(len(f.requests)%1000) * time.Microsecond)
	}
	ops := []string{"view.open", "window.status", "lead.brake-stop", "window.close", "desk.lock"}
	if !f.locked && f.epoch == 0 {
		ops = append(ops, "window.request")
	}
	if f.omitWindowOps {
		ops = []string{"view.open", "lead.brake-stop"}
	}
	if f.omitView {
		ops = slices.DeleteFunc(ops, func(op string) bool { return op == viewwire.OpViewOpen })
	}
	if f.omitStatusOp {
		ops = slices.DeleteFunc(ops, func(op string) bool { return op == "window.status" || op == "window.request" })
	}
	opened := ""
	if f.epoch != 0 {
		ops = append(ops, "lead.stop", "lead.start-request")
		opened = windowID
		if f.openingID != "" {
			opened = f.openingID
		}
	}
	if f.approved {
		ops = append(ops, "lead.start")
	}
	if f.epoch != 0 && f.sendGranted {
		ops = append(ops, clientapi.OpLeadSend)
	}
	if f.epoch != 0 && f.interruptGranted {
		ops = append(ops, clientapi.OpLeadInterrupt)
	}
	switch r.Op {
	case clientapi.OpReceiptLookup:
		return f.lookupReply
	case "hello":
		dir := fmt.Sprintf("dir-%d", f.directoryVersion)
		caps := clientapi.TargetCapabilities{dir: {"directory.list", "window.close", "desk.lock"}, f.row.Target: ops}
		if f.directoryOps != nil {
			caps[dir] = f.directoryOps
		}
		if f.steady.IsZero() {
			caps["refresh"] = []string{fmt.Sprintf("refresh-%d", len(f.requests))}
		}
		for _, o := range f.others {
			caps[o.Target] = append([]string{}, f.otherOps...)
		}
		if root := f.rootStatus; root != nil {
			for _, row := range append([]clientapi.DirectoryRow{f.row}, f.others...) {
				caps[row.Target] = []string{clientapi.OpBrakeStop}
				if root.Target == row.Target {
					caps[row.Target] = append(caps[row.Target], clientapi.OpLeadStop, clientapi.OpWindowStopStatus)
				}
			}
		}
		return clientapi.ManagedHelloResult{Protocols: []string{clientapi.ProtocolV2}, Capabilities: caps}
	case clientapi.OpWindowStopStatus:
		launch, ok := clientapi.DecodeWindowStatusParams(r.Params)
		if !ok || f.rootStatus == nil || r.Target != f.rootStatus.Target || launch != f.rootStatus.Launch {
			return clientapi.ErrorBody{Code: clientapi.CodeForbidden, Message: "operation refused"}
		}
		return *f.rootStatus
	case "directory.list":
		if f.refuseLists > 0 {
			f.refuseLists--
			f.directoryVersion++
		}
		if r.Target != fmt.Sprintf("dir-%d", f.directoryVersion) {
			return clientapi.ErrorBody{Code: clientapi.CodeForbidden, Message: "directory changed"}
		}
		rows := []clientapi.DirectoryRow{}
		if !f.noRows {
			rows = append(rows, f.row)
		}
		return clientapi.DirectoryListResult{Rows: append(rows, f.others...)}
	case "view.open":
		launch, err := viewwire.DecodeOpenParams(r.Params)
		for _, row := range append([]clientapi.DirectoryRow{f.row}, f.others...) {
			if err == nil && row.Target == r.Target && row.Launch != nil && launch == *row.Launch {
				f.viewSerial++
				f.viewToken = fmt.Sprintf("%032x", f.viewSerial)
				return viewwire.OpenResult{V: 1, Token: f.viewToken}
			}
		}
		return clientapi.ErrorBody{Code: clientapi.CodeForbidden, Message: "view refused"}
	case "window.status":
		if f.approveOnStatus {
			f.approveOnStatus, f.approved, f.pending = false, true, ""
		}
		if f.badStatus {
			return map[string]any{"v": 1, "target": "another-target"}
		}
		// The window belongs to the connection, so every row reports its epoch;
		// only the lead a card was raised for reports it pending.
		row := f.row
		for _, o := range f.others {
			if o.Target == r.Target {
				row = o
			}
		}
		var launch string
		if row.Launch != nil {
			launch = row.Launch.ID()
		}
		epoch := f.epoch
		pending := f.pending
		if row.Target != f.row.Target {
			pending = ""
			if f.otherClosed {
				epoch, opened = 0, ""
			}
		}
		status := map[string]any{"v": 1, "target": row.Target, "launch": launch, "window_epoch": epoch, "window_request_id": opened, "pending_id": pending, "dialog_waiting": f.dialog, "coordinator_count": f.count, "locked": f.locked}
		if (f.sendOffered || f.interruptOffered) && row.Target == f.row.Target {
			offered := []string{"stop", "start"}
			if f.sendOffered {
				offered = append(offered, clientapi.WindowOpSend)
			}
			if f.interruptOffered {
				offered = append(offered, clientapi.WindowOpInterrupt)
			}
			status["offered_ops"] = offered
		}
		if epoch != 0 {
			if !f.omitHeldLaunch {
				status["window_launch"] = launch
				if f.windowLaunch != nil && row.Target == f.row.Target {
					status["window_launch"] = *f.windowLaunch
					if *f.windowLaunch != launch {
						status["window_epoch"], status["window_request_id"] = 0, ""
						return status
					}
				}
			}
			status["expires_at"] = from.Add(f.windowLifetime)
		}
		if f.approved && epoch != 0 && row.Target == f.row.Target {
			status["approved_card_id"], status["grant_expires_at"] = startID, from.Add(f.grantLifetime)
		}
		if pending != "" {
			code := "K7Q-4MZ"
			if strings.HasPrefix(f.pending, "cc-") {
				code = "R2D-9XK"
			}
			status["short_code"], status["pending_expires_at"] = code, from.UTC().Add(f.replyWallOffset+time.Minute)
			if f.lateExpiry {
				status["pending_expires_at"] = time.Now().UTC().Add(-time.Second)
			}
			if pending == windowID {
				remaining := time.Minute
				if f.lateExpiry {
					remaining = 0
				}
				status["pending_remaining_ns"] = remaining
			}
		}
		return status
	case "window.close", "desk.lock":
		f.epoch, f.pending, f.approved = 0, "", false
		receipt := clientapi.RevocationReceipt{Effect: "closed", Journal: "available"}
		if r.Op == "desk.lock" {
			receipt.Effect = "locked"
			f.locked = true
		}
		if f.journalUnavailable {
			receipt.Journal = "unavailable"
		}
		return receipt
	case "window.request":
		if f.afterRequest != nil {
			f.afterRequest()
		}
		f.pending = windowID
		return map[string]any{"request_id": f.pending, "short_code": "K7Q-4MZ", "expires_at": time.Now().UTC().Add(f.replyWallOffset + time.Minute), "remaining_ns": time.Minute}
	case "lead.start-request":
		f.pending = f.nextStartID
		return map[string]any{"card_id": f.pending, "short_code": "R2D-9XK", "expires_at": time.Now().UTC().Add(time.Minute)}
	case "lead.brake-stop", "lead.stop", "lead.start":
		cmd, err := clientapi.DecodeLeadCommand(r.Op, r.Params)
		if err != nil {
			return nil
		}
		result := f.leadResult
		if result == "" {
			result = "done"
		}
		return clientapi.Admitted{CommandID: cmd.CommandID, Admission: "admission", Receipt: clientapi.LeadReceipt{Result: result, Launch: cmd.Launch}}
	case clientapi.OpLeadInterrupt:
		cmd, err := clientapi.DecodeLeadCommand(r.Op, r.Params)
		if err != nil {
			return clientapi.ErrorBody{Code: clientapi.CodeForbidden, Message: "the desk operation is not authorized"}
		}
		if len(f.interruptRefusals) > 0 {
			reason := f.interruptRefusals[0]
			f.interruptRefusals = f.interruptRefusals[1:]
			body := *clientapi.InterruptRefusal(reason)
			body.Message = reason
			return body
		}
		receipt := clientapi.LeadReceipt{Result: "done"}
		if len(f.interruptReceipts) > 0 {
			receipt, f.interruptReceipts = f.interruptReceipts[0], f.interruptReceipts[1:]
		}
		receipt.Launch = cmd.Launch
		return clientapi.Admitted{CommandID: cmd.CommandID, Admission: "admission", Receipt: receipt}
	case clientapi.OpLeadSend:
		s, err := clientapi.DecodeLeadSend(r.Params)
		if err != nil {
			return clientapi.ErrorBody{Code: clientapi.CodeForbidden, Message: "the desk operation is not authorized"}
		}
		if len(f.sendRefusals) > 0 {
			reason := f.sendRefusals[0]
			f.sendRefusals = f.sendRefusals[1:]
			body := *clientapi.SendRefusal(reason)
			body.Message = reason
			return body
		}
		receipt := clientapi.LeadReceipt{Result: "done"}
		if len(f.sendReceipts) > 0 {
			receipt, f.sendReceipts = f.sendReceipts[0], f.sendReceipts[1:]
		}
		receipt.Launch = s.Launch
		return clientapi.Admitted{CommandID: s.CommandID, Admission: "admission", Receipt: receipt}
	}
	return nil
}

const paneText = "PANE_ONLY y w s x"

// writeLead writes a view stream, one line at a time. With joinStream it writes
// what that returns for all the lines, in one write. The desk then has the whole
// of it in its buffer with the greeting, before it starts the renderer. So it
// reads all of it even if the snapshot's limit ran out while the renderer started.
func (f *controlFixture) writeLead(c net.Conn, br *bufio.Reader, frames []wire.Frame) {
	enc := new(viewwire.Encoder)
	f.sendMu.Lock()
	f.enc = enc
	var out io.Writer = c
	var joined bytes.Buffer
	if f.joinStream != nil {
		out = &joined
	}
	send := func(typ byte, b []byte) {
		lines, err := enc.Frame(typ, b)
		if err != nil {
			return
		}
		for _, l := range lines {
			out.Write(append(l, '\n'))
		}
	}
	if frames == nil {
		w, _ := wire.EncodeWelcome(wire.Welcome{Version: wire.ProtocolVersion, Role: wire.RoleViewer, Lead: f.row.LeadRole, Epoch: 12, Runtime: "test", Caps: wire.DefaultCaps()})
		send(wire.TypeWelcome, w)
		snap, _ := wire.EncodeSnapshot(1, f.snapshot)
		send(wire.TypeSnapshot, snap)
		out, _ := wire.EncodeOutput(1, []byte("\x1b[1;1H\x1b[2J"+paneText+"\x1b]52;c;YQ==\a\r\ny\n"))
		send(wire.TypeOutput, out)
	} else {
		for _, frame := range frames {
			send(frame.Type, frame.Payload)
		}
	}
	if f.joinStream != nil {
		b := f.joinStream(joined.Bytes())
		if len(b) > 64<<10 {
			f.t.Errorf("a joined stream of %d bytes is larger than the desk's buffer", len(b))
		}
		c.Write(b)
	}
	f.sendMu.Unlock()
	b := make([]byte, 1)
	if n, err := br.Read(b); n != 0 {
		f.t.Error("lead stream received keyboard input")
	} else if err == io.EOF {
		select {
		case f.viewPeerEOF <- struct{}{}:
		default:
		}
	}
}

var styleSequence = regexp.MustCompile("\x1b\\[[0-9;]*m")

func (f *controlFixture) line(row int) string {
	line, _ := f.painted(row)
	return line
}

// wholeLine is line for a single look at a live terminal, which hands a paint
// over in pieces. A row above the last is whole once the next cursor move is
// there.
func (f *controlFixture) wholeLine(row int) string {
	f.t.Helper()
	var line string
	waitFor(f.t, fmt.Sprintf("the whole of row %d", row), func() (whole bool) {
		line, whole = f.painted(row)
		return whole
	})
	return line
}

// painted returns what was painted last on a row, and whether a cursor move
// follows it.
func (f *controlFixture) painted(row int) (string, bool) {
	text := f.screen.String()
	at := fmt.Sprintf("\x1b[%d;1H", row)
	i := strings.LastIndex(text, at)
	if i < 0 {
		return "", false
	}
	rest := text[i+len(at):]
	next := cursorMove.FindStringIndex(rest)
	if next != nil {
		rest = rest[:next[0]]
	}
	return strings.TrimSpace(styleSequence.ReplaceAllString(rest, "")), next != nil
}

func TestWholeLine(t *testing.T) {
	f := &controlFixture{t: t, screen: &sink{}}
	add := func(s string) {
		f.screen.mu.Lock()
		defer f.screen.mu.Unlock()
		f.screen.buf.WriteString(s)
	}
	add("\x1b[2;1H\x1b")
	go func() {
		time.Sleep(20 * time.Millisecond)
		add("[1mlive output\x1b[0m\x1b[3")
		time.Sleep(20 * time.Millisecond)
		add(";1Hnext")
	}()
	if got := f.wholeLine(2); got != "live output" {
		t.Fatalf("read %q", got)
	}
}

var cursorMove = regexp.MustCompile("\x1b\\[[0-9]+;[0-9]+H")

func (f *controlFixture) sees(row int, words string) {
	f.t.Helper()
	waitFor(f.t, fmt.Sprintf("%q on row %d", words, row), func() bool { return strings.Contains(f.line(row), words) })
	// The master can expose the row before the write and input flush end.
	// A repaint tick waits until the terminal is dispatching again.
	if f.ticks != nil {
		select {
		case f.ticks <- time.Now():
			if f.advancePrompt != nil {
				f.advancePrompt(promptDwell)
			}
		case <-time.After(time.Second):
			f.t.Fatal("terminal did not finish painting the observed row")
		}
	}
}
func (f *controlFixture) key(b string) {
	f.t.Helper()
	if _, err := f.master.WriteString(b); err != nil {
		f.t.Fatal(err)
	}
}
func (f *controlFixture) ready()   { f.t.Helper(); f.sees(testRows, "request window") }
func (f *controlFixture) request() { f.t.Helper(); f.ready(); f.key("w"); f.sees(3, "K7Q-4MZ") }
func (f *controlFixture) open() {
	f.t.Helper()
	f.request()
	f.mu.Lock()
	f.epoch = 7
	f.pending = ""
	f.mu.Unlock()
	f.sees(1, "control window open")
}
func (f *controlFixture) effects() []clientapi.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(f.requests), func(r clientapi.Request) bool {
		switch r.Op {
		case "hello", "directory.list", "view.open", "window.status", "window.request", "lead.start-request":
			return true
		}
		return false
	})
}

func (f *controlFixture) requestIndex() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

// Every operation except a periodic state read must be accounted for.
func (f *controlFixture) checkOperations(from int, want ...string) {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	var got []string
	for _, req := range f.requests[from:] {
		switch req.Op {
		case clientapi.OpHello, clientapi.OpDirectoryList, clientapi.OpWindowStatus:
			continue
		}
		got = append(got, req.Op)
	}
	if !slices.Equal(got, want) {
		f.t.Fatalf("desk operations = %q, want %q", got, want)
	}
}

// Drive the worker one published screen at a time, so a timer repaint or
// two keyboard writes coalescing cannot stand in for handling a key.
type controlWorker struct {
	t       *testing.T
	updates chan *deskScreen
	keys    chan deskKey
	screen  *deskScreen
	cancel  context.CancelFunc
	// done is the worker's result. A test that read it (see ends) sets
	// stopped, so that the cleanup does not wait for a second one.
	done    <-chan error
	stopped bool
	outcome deskOutcome // read only after done
}

func (f *controlFixture) worker() *controlWorker {
	t := f.t
	w, done := f.startWorker()
	t.Cleanup(func() {
		w.cancel()
		if w.stopped {
			return
		}
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	w.next()
	return w
}

// startWorker runs manageDesk and returns the channel of its result. The
// caller owns the worker's end: worker waits for the first screen and checks
// that cancelling it ends the worker cleanly.
func (f *controlFixture) startWorker() (*controlWorker, <-chan error) {
	t := f.t
	w := &controlWorker{t: t, updates: make(chan *deskScreen), keys: make(chan deskKey)}
	conn, _ := f.dial()
	f.client = conn
	ctx, cancel := context.WithCancel(t.Context())
	w.cancel = cancel
	done := make(chan error, 1)
	views := testViews()
	if f.renderer == "" {
		views.args = []string{"hostile-grid"}
	} else {
		views.exe = f.renderer
	}
	if f.tuneViews != nil {
		f.tuneViews(views)
	}
	f.views = views
	go func() { done <- w.outcome.manageDesk(ctx, conn, f.dial, views, w.updates, w.keys) }()
	w.done = done
	return w, done
}

func (w *controlWorker) next() {
	w.t.Helper()
	select {
	case w.screen = <-w.updates:
		if w.screen.submitting != nil {
			w.screen.submitting <- 0 // the worker-only fixture accepts this screen
		}
	case <-time.After(5 * time.Second):
		w.t.Fatal("worker did not publish a screen")
	}
}

func (w *controlWorker) press(key byte) {
	w.t.Helper()
	w.pressAt(key, testRows, testCols)
}

func (w *controlWorker) pressAt(key byte, rows, cols int) {
	w.t.Helper()
	for {
		select {
		case w.screen = <-w.updates: // refresh raced the input
		case w.keys <- deskKey{w.screen, key, rows, cols, 0}:
			w.next()
			if w.screen.submitting != nil {
				w.next()
			}
			return
		case <-time.After(5 * time.Second):
			w.t.Fatal("worker did not read the key")
		}
	}
}

// ends sends key, which the worker must answer by ending the session with
// the daemon's refusal code, not by publishing another screen.
func (w *controlWorker) ends(code clientapi.ErrorCode, key byte) {
	w.t.Helper()
	w.keys <- deskKey{w.screen, key, testRows, testCols, 0}
	select {
	case err := <-w.done:
		w.stopped = true
		var refusal *clientapi.Error
		if !errors.As(err, &refusal) || refusal.Code != code {
			w.t.Fatalf("the session ended with %v, want the refusal %q", err, code)
		}
	case s := <-w.updates:
		w.t.Fatalf("the desk published another screen instead of ending: %s", s.paint(testRows, testCols, time.Now()))
	}
}

func testPastedStop(t *testing.T) {
	f := newControlPeer(t)
	w := f.worker()
	w.press('w')
	f.mu.Lock()
	f.epoch, f.pending = 7, ""
	f.mu.Unlock()
	w.next()
	if !w.screen.can(clientapi.OpLeadStop) {
		t.Fatal("stop must be available before the paste")
	}
	r, keyboard, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer keyboard.Close()
	keys := new(deskTerminal).readKeys(t.Context(), r)
	before := f.requestIndex()
	for _, part := range []string{"\x1b[200~", "x", "y", "\x1b[201~"} {
		if _, err := keyboard.WriteString(part); err != nil {
			t.Fatal(err)
		}
		k := <-keys
		if k.err != nil {
			t.Fatal(k.err)
		}
		var key byte
		if len(k.data) == 1 {
			key = k.data[0]
		}
		w.press(key)
		if line := w.screen.confirm.Line(); line != "" {
			t.Errorf("paste %q opened confirmation %q", part, line)
		}
	}
	f.checkOperations(before)
}
func init() {
	// A lying renderer fills more rows than its pane. It only paints the
	// marker after receiving actual lead bytes on its input pipe.
	childModes["hostile-grid"] = func() int {
		var grid deskgrid.Grid
		for {
			frame, err := deskgrid.ReadFrame(os.Stdin)
			if err == io.EOF {
				return 0
			}
			if err != nil {
				return 1
			}
			if frame.Kind == deskgrid.KindBytes && strings.Contains(string(frame.Payload), paneText) {
				var row []deskgrid.Cell
				for _, r := range paneText {
					row = append(row, deskgrid.Cell{Rune: r})
				}
				for range testRows + 2 {
					grid.Rows = append(grid.Rows, row)
				}
			}
			if deskgrid.EncodeGrid(os.Stdout, &grid) != nil {
				return 1
			}
		}
	}
	n4Case("ShortCodeFrameOutsidePanes", func(t *testing.T) {
		f := newControlFixture(t)
		f.ready()
		f.key("v")
		f.sees(4, paneText)
		f.request()
		f.sees(3, "Approve on your phone only if the card shows K7Q-4MZ")
		if strings.Contains(f.line(3), paneText) {
			t.Fatal("pane overwrote short code")
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, r := range f.requests {
			if r.Op == "window.request" {
				var params struct {
					Targets []map[string]string
					Ops     []string
					Nonce   string
				}
				if json.Unmarshal(r.Params, &params) != nil || r.Target != f.row.Target || len(params.Targets) != 1 || params.Targets[0]["target"] != f.row.Target || params.Targets[0]["launch_id"] != f.row.Launch.ID() || !slices.Equal(params.Ops, []string{"stop", "start"}) || len(params.Nonce) != 32 {
					t.Fatalf("window request %s", r.Params)
				}
				return
			}
		}
		t.Fatal("no window request")
	})
	n4Case("CodeOfPendingCardShown", func(t *testing.T) {
		f := newControlFixture(t)
		f.open()
		f.key("s")
		f.sees(3, "R2D-9XK")
		if strings.Contains(f.line(3), "K7Q-4MZ") || len(f.effects()) != 0 {
			t.Fatal("old code or unsolicited start")
		}
	})
	n4Case("LeadOutputCannotReachComposer", func(t *testing.T) {
		t.Run("PastedStop", testPastedStop)
		f := newControlPeer(t)
		f.omitView = true
		f.startTerminal()
		f.ready()
		before := f.requestIndex()
		f.key("b")
		f.sees(testRows-1, "Brake-stop")
		f.sees(testRows, "y confirm")
		f.key("n")
		f.sees(testRows, "brake-stop")
		// Cancelling can repaint the ordinary footer while the worker is
		// still publishing its next screen. Only a fresh worker refresh
		// can advertise view now. Wait for that paint and its input flush.
		f.mu.Lock()
		f.omitView = false
		f.mu.Unlock()
		f.sees(testRows, "v view")
		f.key("v")
		f.sees(4, paneText)
		f.key("b")
		f.sees(testRows-1, "Brake-stop")
		for _, r := range []int{1, 2, 3, testRows - 2, testRows - 1, testRows} {
			if strings.Contains(f.line(r), paneText) {
				t.Fatalf("lead reached frame row %d", r)
			}
		}
		if strings.Contains(f.screen.String(), "\x1b]52;") {
			t.Fatal("lead escaped its pane")
		}
		f.checkOperations(before, viewwire.OpViewOpen)
		f.key("\x1b[200~")
		f.key("y")
		f.key("\x1b[201~")
		f.sees(testRows, "brake-stop")
		f.checkOperations(before, viewwire.OpViewOpen)
	})
	n4Case("ConfirmationOutsidePanes", func(t *testing.T) {
		f := newControlFixture(t)
		f.open()
		f.key("v")
		f.sees(4, paneText)
		for _, tc := range []struct{ key, word, op string }{{"x", "Stop", "lead.stop"}, {"b", "Brake-stop", "lead.brake-stop"}, {"s", "Start", "lead.start"}} {
			if tc.op == "lead.start" {
				f.key("s")
				f.sees(3, "R2D-9XK")
				f.mu.Lock()
				f.approved = true
				f.pending = ""
				f.mu.Unlock()
				f.sees(testRows, "s start")
			}
			before := len(f.effects())
			f.key(tc.key)
			f.sees(testRows-1, tc.word+" tools/lead")
			f.sees(4, paneText)
			if len(f.effects()) != before {
				t.Fatal("command before confirmation")
			}
			f.key("y")
			f.sees(testRows-2, tc.op+": done")
			got := f.effects()
			if len(got) != before+1 || got[before].Op != tc.op || got[before].Target != f.row.Target {
				t.Fatalf("bad command sequence: %+v", got)
			}
			cmd, err := clientapi.DecodeLeadCommand(tc.op, got[before].Params)
			if err != nil || cmd.Launch != f.row.Launch.ID() || tc.op != "lead.brake-stop" && cmd.WindowEpoch != 7 || tc.op == "lead.start" && cmd.Card != startID {
				t.Fatalf("wrong command: %+v, %v", cmd, err)
			}
		}
	})
	n4Case("StopShowsCoordinatorCount", func(t *testing.T) {
		f := newControlFixture(t)
		f.open()
		f.key("x")
		f.sees(testRows-1, "), 2 coordinators?")
		f.mu.Lock()
		f.count = 3
		f.mu.Unlock()
		f.key("y")
		f.sees(testRows-2, "cancelled")
		if len(f.effects()) != 0 {
			t.Fatal("changed count confirmed")
		}
		f.key("b")
		f.sees(testRows-1, "), 3 coordinators?")
	})
	n4Case("WindowIndicator", func(t *testing.T) {
		f := newControlFixture(t)
		f.ready()
		f.sees(1, "view tier")
		f.open()
		f.sees(1, "epoch 7")
		f.mu.Lock()
		f.epoch = 0
		f.mu.Unlock()
		f.sees(1, "no active control window")
	})
	n4Case("ReconnectAsViewer", func(t *testing.T) {
		for _, side := range []string{"peer", "client"} {
			t.Run(side, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					f := newControlPeer(t)
					w := f.worker()
					w.press('w')
					f.mu.Lock()
					f.epoch, f.pending = 7, ""
					f.mu.Unlock()
					w.next()
					w.press('x')
					if w.screen.confirm.Op != clientapi.OpLeadStop {
						t.Fatal("missing stop confirmation")
					}
					f.mu.Lock()
					old := f.parent
					if side == "client" {
						f.refuseOpens = 1
					}
					f.mu.Unlock()
					if side == "peer" {
						old.Close()
					} else {
						f.client.Close()
					}
					w.next()
					if w.screen.waiting == "" {
						t.Fatal("missing disconnect screen")
					}
					w.next()
					if !strings.Contains(string(w.screen.paint(testRows, testCols, time.Now())), "view tier   control window unavailable") ||
						w.screen.confirm.Op != "" || w.screen.can(clientapi.OpLeadStop) {
						t.Fatal("inherited the old connection's control state")
					}
					w.press('y') // waits for the screen published after handling this key
					f.checkOperations(0, clientapi.OpWindowRequest)
					f.mu.Lock()
					defer f.mu.Unlock()
					if old == f.parent || f.refuseOpens != 0 {
						t.Fatal("did not open a fresh parent")
					}
				})
			})
		}
	})
	n4Case("DialogWaitingShown", func(t *testing.T) {
		f := newControlFixture(t)
		f.mu.Lock()
		f.dialog = true
		f.mu.Unlock()
		f.sees(testRows-2, "Waiting on a dialog nobody can answer here.")
		if len(f.effects()) != 0 {
			t.Fatal("dialog was answered")
		}
	})
}

func TestDeskReconnectRefusalLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newControlPeer(t)
		f.refuseOpens = 5
		var attempts []time.Time
		c, err := reconnectDesk(t.Context(), func() (net.Conn, error) {
			attempts = append(attempts, time.Now())
			return f.dial()
		})
		if c != nil {
			c.Close()
		}
		if err == nil || len(attempts) != 4 {
			t.Fatalf("permanent refusal: %d dials, error %v", len(attempts), err)
		}
		for i := 1; i < len(attempts); i++ {
			delay := attempts[i].Sub(attempts[i-1])
			if delay != (250*time.Millisecond)<<i {
				t.Fatalf("delay before dial %d = %v", i+1, delay)
			}
		}
	})
}

func TestDeskStaleDirectory(t *testing.T) {
	for _, when := range []string{"periodic", "confirm", "replacement"} {
		t.Run(when, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newControlPeer(t)
				w := f.worker()
				w.press('b')
				if w.screen.confirm.Op != clientapi.OpBrakeStop {
					t.Fatal("missing brake confirmation before refresh")
				}
				before := f.requestIndex()
				f.mu.Lock()
				parent := f.parent
				f.refuseLists = 1
				if when == "replacement" {
					f.row.Generation++
					f.row.Target = f.row.DirectoryTarget.ID()
				}
				f.mu.Unlock()
				if when == "confirm" {
					w.press('y')
				} else {
					w.next()
				}
				if w.screen.waiting == "" || w.screen.confirm.Op != "" || w.screen.can(clientapi.OpBrakeStop) {
					t.Fatal("stale controls remained on screen during re-list")
				}
				w.next()
				if w.screen.waiting != "" || w.screen.confirm.Op != "" {
					t.Fatal("refresh did not return to browsing with confirmation cleared")
				}
				w.press('y')
				f.checkOperations(before)
				f.mu.Lock()
				defer f.mu.Unlock()
				if parent != f.parent {
					t.Fatal("reconnected after directory churn")
				}
				var reads []string
				for _, r := range f.requests[before:] {
					if r.Op == "hello" || r.Op == "directory.list" {
						reads = append(reads, r.Op+" "+r.Target)
					}
				}
				if !slices.Equal(reads, []string{"hello ", "directory.list dir-0", "hello ", "directory.list dir-1"}) {
					t.Fatalf("directory reads: %q", reads)
				}
			})
		})
	}
}

func TestDeskRefreshPendingExpiry(t *testing.T) {
	f := newControlPeer(t)
	f.pending = windowID
	conn, _ := f.dial()
	c, err := clientapi.OpenDesk(conn)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for _, tc := range []struct{ id, code string }{
		{windowID, "K7Q-4MZ"}, {startID, "K7Q-4MZ"}, {windowID, "R2D-9XK"},
	} {
		s := deskState{rows: []clientapi.DirectoryRow{f.row}, requestID: windowID, requestTarget: f.row.Target, requestLaunch: f.row.Launch.ID(), card: clientapi.DeskCard{
			ID: tc.id, Code: tc.code, Expires: time.Now().Add(-time.Minute),
		}}
		if err := s.refresh(t.Context(), c); err != nil {
			t.Fatal(err)
		}
		if tc.id == windowID && tc.code == "K7Q-4MZ" {
			if s.card.ID != tc.id || s.card.Code != tc.code || s.status.PendingExpiresAt == nil ||
				!s.card.Expires.Equal(*s.status.PendingExpiresAt) {
				t.Fatalf("refreshed card = %+v, status = %+v", s.card, s.status)
			}
		} else if s.card.ID != "" {
			t.Fatalf("extended mismatched card %+v", s.card)
		}
	}
}

func TestDeskStaleDirectoryLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newControlPeer(t)
		f.refuseLists = 10
		conn, _ := f.dial()
		updates := make(chan *deskScreen, 10)
		err := new(deskOutcome).manageDesk(t.Context(), conn, f.dial, NewViews(), updates, nil)
		var refusal *clientapi.Error
		if !errors.As(err, &refusal) || refusal.Code != clientapi.CodeForbidden {
			t.Fatalf("permanent directory refusal: %v", err)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.directoryVersion != 3 {
			t.Fatalf("permanent directory refusal took %d list attempts", f.directoryVersion)
		}
	})
}

func TestDeskForbiddenCommandIsNotRetried(t *testing.T) {
	f := newControlPeer(t)
	f.refuseOp = clientapi.OpBrakeStop
	conn, _ := f.dial()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	w := &controlWorker{t: t, updates: make(chan *deskScreen), keys: make(chan deskKey)}
	done := make(chan error, 1)
	go func() { done <- w.outcome.manageDesk(ctx, conn, f.dial, NewViews(), w.updates, w.keys) }()
	w.next()
	w.press('b')
	before := f.requestIndex()
	w.keys <- deskKey{w.screen, 'y', testRows, testCols, 0}
	w.next()
	if w.screen.submitting == nil || w.screen.confirm.Op != "" {
		t.Fatal("missing consumed confirmation before submission")
	}
	select {
	case screen := <-w.updates:
		t.Fatalf("expected terminal diagnostic, got screen %q", screen.note)
	case err := <-done:
		f.checkOperations(before, clientapi.OpBrakeStop)
		var cmd clientapi.LeadCommand
		if json.Unmarshal(f.effects()[0].Params, &cmd) != nil || cmd.CommandID == "" ||
			err == nil || !strings.Contains(err.Error(), "Outcome unknown for command "+cmd.CommandID) {
			t.Fatalf("terminal diagnostic for %q: %v", cmd.CommandID, err)
		}
	}
}

// The pinned daemon lists the brake but has no window.status operation.
// An absent count cannot be used as a confirmation for zero coordinators.
func TestDeskWithoutWindowStatus(t *testing.T) {
	f := newControlPeer(t)
	f.omitWindowOps = true
	w := f.worker()
	paint := string(w.screen.paint(testRows, testCols, time.Now()))
	if !strings.Contains(paint, "window status unavailable") || !strings.Contains(paint, "coordinator count unknown") {
		t.Fatal("missing status or unknown count was not shown")
	}
	before := f.requestIndex()
	for _, key := range []byte("bywsx") {
		w.press(key)
		if w.screen.confirm.Op != "" {
			t.Fatalf("key %q opened a confirmation without authoritative facts", key)
		}
		f.checkOperations(before)
	}
}

func TestDeskBrakeWithDirectoryCount(t *testing.T) {
	f := newControlPeer(t)
	f.omitWindowOps = true // root break-glass offers the brake without seat window status
	count := 2
	f.row.Coordinators = &count
	w := f.worker()
	before := f.requestIndex()
	paint := string(w.screen.paint(testRows, testCols, time.Now()))
	if !strings.Contains(paint, "b brake-stop") || strings.Contains(paint, "coordinator count unknown") {
		t.Error("brake availability did not reflect the directory count")
	}
	w.press('b')
	if !strings.Contains(w.screen.confirm.Line(), "), 2 coordinators?") {
		t.Fatal("brake confirmation did not show the selected launch's count")
	}
	f.mu.Lock()
	zero := 0
	f.row.Coordinators = &zero
	f.mu.Unlock()
	w.press('y')
	f.checkOperations(before)
	w.press('b')
	if !strings.Contains(w.screen.confirm.Line(), "), 0 coordinators?") {
		t.Fatal("explicit zero was not shown")
	}
	w.press('y')
	f.checkOperations(before, clientapi.OpBrakeStop)
}

// A root break-glass window removes window.status from the lead's offer. Only
// the commands that cannot open or start anything stay: the view-tier brake
// still works from the directory's count (see the changelog).
func TestDeskBrakeStaysWithoutStatusOffer(t *testing.T) {
	f := newControlPeer(t)
	f.omitStatusOp = true
	count := 2
	f.row.Coordinators = &count
	w := f.worker()
	if !strings.Contains(w.painted(), "window status unavailable") {
		t.Fatalf("status not offered, but not shown unavailable: %s", w.painted())
	}
	for op, want := range map[string]bool{
		clientapi.OpBrakeStop: true, clientapi.OpDeskLock: true, viewwire.OpViewOpen: true,
		clientapi.OpWindowRequest: false, clientapi.OpStartRequest: false, clientapi.OpLeadStart: false, clientapi.OpLeadStop: false,
	} {
		if got := w.screen.can(op); got != want {
			t.Errorf("%s offered = %v, want %v", op, got, want)
		}
	}
	before := f.requestIndex()
	w.press('b')
	w.press('y')
	f.checkOperations(before, clientapi.OpBrakeStop)
}

func TestDeskBrakeRequiresConsistentStatusCount(t *testing.T) {
	f := newControlPeer(t)
	count := 3
	f.row.Coordinators = &count // status reports two
	w := f.worker()
	if w.screen.can(clientapi.OpBrakeStop) {
		t.Fatal("offered brake with conflicting counts")
	}
	state := w.screen.deskState
	state.status.Coordinators = nil
	if state.can(clientapi.OpBrakeStop) {
		t.Fatal("used directory count when advertised status omitted its count")
	}
}

// Pause one reply after the peer has received its request.
func (f *controlFixture) pauseReply(op string) (<-chan any, func()) {
	return f.pauseReplyWithWallOffset(op, 0)
}

func (f *controlFixture) pauseReplyWithWallOffset(op string, offset time.Duration) (<-chan any, func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	resume := make(chan struct{})
	f.replyWallOffset = offset
	f.pauseOp, f.paused, f.resume = op, make(chan any, 1), resume
	return f.paused, sync.OnceFunc(func() { close(resume) })
}

func TestDeskPublishesBeforeReceipt(t *testing.T) {
	f := newControlFixture(t)
	f.request()
	f.key("b")
	f.sees(testRows-1, "Brake-stop")
	paused, resume := f.pauseReply(clientapi.OpBrakeStop)
	defer resume()
	f.mu.Lock()
	f.pending = ""
	f.mu.Unlock()
	f.key("y")
	select {
	case <-paused:
	case <-time.After(5 * time.Second):
		t.Fatal("missing brake command")
	}
	waitFor(t, "denial and consumed prompt before receipt", func() bool {
		return !strings.Contains(f.line(3), "K7Q-4MZ") && f.line(testRows) == "q quit" && !strings.Contains(f.line(testRows-1), "Brake-stop")
	})
}

func TestDeskCancelDuringConfirmedReread(t *testing.T) {
	for _, event := range []string{"cancel key", "resize notice"} {
		t.Run(event, func(t *testing.T) { testDeskCancelDuringConfirmedReread(t, event) })
	}
}

func testDeskCancelDuringConfirmedReread(t *testing.T, event string) {
	f := newControlPeer(t)
	// Only key-driven reads: the paused status read is the pre-submit one.
	f.tuneViews = func(v *Views) { v.refreshEvery = time.Hour }
	f.startTerminal()
	f.ready()
	f.key("b")
	f.sees(testRows, "y confirm")
	paused, resume := f.pauseReply(clientapi.OpWindowStatus)
	defer resume()
	before := f.requestIndex()
	f.key("y")
	select {
	case <-paused:
	case <-time.After(5 * time.Second):
		t.Fatal("pre-submit read did not reach status")
	}
	if event == "resize notice" {
		f.signals <- syscall.SIGWINCH
		f.ticks <- time.Now() // finish the repaint before the permission reply
	} else {
		f.key("n")
		f.sees(testRows, "b brake-stop")
	}
	resume()
	waitFor(t, "settled confirmation", func() bool {
		return strings.Contains(f.line(testRows-2), "Action cancelled") || len(f.effects()) != 0
	})
	f.checkOperations(before)
	f.sees(testRows-2, "Action cancelled")
	if event == "resize notice" {
		f.key("b")
		f.sees(testRows, "y confirm")
		f.key("y")
		waitFor(t, "fresh brake-stop after resize", func() bool { return len(f.effects()) != 0 })
		f.checkOperations(before, clientapi.OpBrakeStop)
	}
}

func TestDeskCancellationBeforeKeyboardDelivery(t *testing.T) {
	for _, at := range []string{"during reread", "during submit handoff", "queued at verified paint", "queued after resize"} {
		t.Run(at, func(t *testing.T) { testDeskCancellationBeforeDelivery(t, at) })
	}
}

func testDeskCancellationBeforeDelivery(t *testing.T, at string) {
	f := newControlPeer(t)
	master, tty := openPty(t)
	restore, err := makeRaw(tty)
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	if err := unix.IoctlSetWinsize(int(tty.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: testRows, Col: testCols}); err != nil {
		t.Fatal(err)
	}
	f.master, f.screen = master, newSink(master)
	// Only key-driven reads: the paused status read is the pre-submit one.
	f.tuneViews = func(v *Views) { v.refreshEvery = time.Hour }
	w, workerDone := f.startWorker()
	var terminal deskTerminal
	f.ticks = make(chan time.Time)
	terminal.ticks = f.ticks
	f.advancePrompt = advanceAndArm(t, &terminal, fakePromptClock(&terminal))
	terminal.keyboard(tty)
	var holdRead atomic.Bool
	readWaiting, readRelease := make(chan struct{}), make(chan struct{})
	resumeRead := sync.OnceFunc(func() { close(readRelease) })
	defer resumeRead()
	read := terminal.pollKeys(t.Context(), unix.Poll, func(gen uint64, buf []byte) keyMsg {
		if holdRead.Swap(false) {
			close(readWaiting)
			<-readRelease
		}
		return terminal.readKey(gen, buf)
	})
	keys := make(chan keyMsg)
	end := make(chan error)
	done := make(chan error, 1)
	var handoff atomic.Bool
	out := &heldWrite{terminalOutput: tty, started: make(chan struct{}), resume: make(chan struct{}), matches: func(page []byte) bool {
		return handoff.Load() && strings.Contains(string(page), "q quit") && !strings.Contains(string(page), "y confirm")
	}}
	resumePaint := sync.OnceFunc(func() { close(out.resume) })
	f.signals = make(chan os.Signal)
	go func() { done <- terminal.loop(out, f.signals, keys, w.updates, w.keys, end) }()
	defer func() {
		resumePaint()
		close(end)
		if err := <-done; err != nil {
			t.Error(err)
		}
		w.cancel()
		if err := <-workerDone; err != nil {
			t.Error(err)
		}
	}()
	readKey := func(key string) keyMsg {
		t.Helper()
		f.key(key)
		select {
		case k := <-read:
			if k.err != nil {
				t.Fatal(k.err)
			}
			return k
		case <-time.After(time.Second):
			t.Fatalf("missing read of %q", key)
			return keyMsg{}
		}
	}
	f.ready()
	keys <- readKey("b")
	f.sees(testRows, "y confirm")
	paused, resume := f.pauseReply(clientapi.OpWindowStatus)
	defer resume()
	before := f.requestIndex()
	keys <- readKey("y")
	select {
	case <-paused:
	case <-time.After(time.Second):
		t.Fatal("missing pre-submit reread")
	}
	if at == "queued after resize" {
		if err := unix.IoctlSetWinsize(int(tty.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: testRows, Col: 40}); err != nil {
			t.Fatal(err)
		}
		f.signals <- syscall.SIGWINCH
		f.signals <- syscall.SIGWINCH // finish publishing the clipped prompt at the same elapsed time
		waitFor(t, "clipped confirmation", func() bool { return strings.Contains(f.line(testRows), "Enlarge terminal") })
	}
	queuedCancel := at == "queued at verified paint" || at == "queued after resize"
	if at != "during reread" {
		handoff.Store(true)
		resume()
		select {
		case <-out.started:
		case <-time.After(time.Second):
			t.Fatal("missing verified screen write")
		}
	}
	var held keyMsg
	var flushCancelled chan bool
	if queuedCancel {
		holdRead.Store(true)
		f.key("n")
		select {
		case <-readWaiting: // poll saw the cancellation; only publishPaint can consume it
		case <-time.After(time.Second):
			t.Fatal("missing queued cancellation")
		}
		if at == "queued after resize" {
			// The reader and the verified write are both held. Observe the
			// flush before the worker can cancel on the revision mismatch.
			owner, queued := terminal.prompt.generation, terminal.queued
			if n, err := queued(); err != nil || n != 1 || owner == nil || owner.cancelled.Load() {
				t.Fatalf("before verified flush: %d bytes, error %v, prompt %v", n, err, owner)
			}
			flushCancelled = make(chan bool, 1)
			terminal.queued = func() (int, error) {
				n, err := queued()
				if err == nil && n == 0 {
					flushCancelled <- terminal.prompt.generation == owner && owner.cancelled.Load()
					terminal.queued = queued
				}
				return n, err
			}
		}
	} else {
		held = readKey("n")
	}
	// The read has finished. Withhold channel delivery until the terminal
	// has accepted the worker's update and the worker has settled the action.
	resumePaint()
	resume()
	waitFor(t, "settled reread", func() bool {
		return strings.Contains(f.line(testRows-2), "Selection or permission changed") || len(f.effects()) != 0
	})
	f.checkOperations(before)
	if at == "queued after resize" {
		select {
		case cancelled := <-flushCancelled:
			if !cancelled {
				t.Fatal("verified flush consumed n without cancelling its prompt")
			}
		default:
			t.Fatal("verified flush did not consume the queued n")
		}
		if err := unix.IoctlSetWinsize(int(tty.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: testRows, Col: testCols}); err != nil {
			t.Fatal(err)
		}
		f.signals <- syscall.SIGWINCH
	}
	if !queuedCancel {
		keys <- held
	}
	f.sees(testRows-2, "Action cancelled")
}

func TestDeskPostRequestViewPermissionRemoved(t *testing.T) {
	f := newControlFixture(t)
	f.ready()
	f.key("v")
	f.sees(4, paneText)
	f.mu.Lock()
	f.afterRequest = func() { f.omitView = true }
	f.mu.Unlock()
	f.key("w")
	f.sees(3, "K7Q-4MZ")
	if strings.Contains(f.line(4), paneText) || strings.Contains(f.line(2), "live output") {
		t.Fatal("post-request read kept the pane after view permission was removed")
	}
	f.sees(testRows, "b brake-stop")
	select {
	case <-f.viewPeerEOF:
	case <-time.After(time.Second):
		t.Fatal("revoked view stream remained open")
	}
}

func TestDeskPostRequestDetachesPane(t *testing.T) {
	f := newControlFixture(t)
	f.ready()
	f.key("v")
	f.sees(4, paneText)
	f.mu.Lock()
	f.afterRequest = func() { f.row.Launch = &clientapi.DirectoryLaunch{Epoch: 13, Intent: strings.Repeat("c", 32)} }
	f.mu.Unlock()
	f.key("w")
	f.sees(1, "request pending or unknown")
	if strings.Contains(f.line(4), paneText) || strings.Contains(f.line(2), "live output") {
		t.Fatal("replacement launch painted the old pane")
	}
}

func TestDeskCancelDuringRefresh(t *testing.T) {
	f := newControlFixture(t)
	f.ready()
	f.key("b")
	f.sees(testRows, "y confirm")
	paused, resume := f.pauseReply(clientapi.OpHello)
	defer resume()
	select {
	case <-paused:
	case <-time.After(5 * time.Second):
		t.Fatal("refresh did not pause")
	}
	f.key("n")
	// Withhold the reply until the terminal itself has consumed the key.
	waitFor(t, "cancel on the paused refresh", func() bool {
		return !strings.Contains(f.line(testRows), "y confirm") && strings.Contains(f.line(testRows), "b brake-stop")
	})
	before := f.requestIndex()
	// Mark this reply so the test waits for its paint, not an unrelated
	// terminal redraw while the reread is still in flight.
	f.mu.Lock()
	f.dialog = true
	f.mu.Unlock()
	resume()
	f.sees(testRows-2, "Waiting on a dialog")
	f.key("y")
	f.mu.Lock()
	f.dialog = false
	f.mu.Unlock()
	waitFor(t, "next refreshed status", func() bool { return !strings.Contains(f.line(testRows-2), "Waiting on a dialog") })
	f.sees(testRows, "L lock desk")
	f.key("L")
	f.sees(testRows-1, "Lock this desk?")
	f.checkOperations(before)
}

func TestDeskPromptAtWindowDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, w := deskStart(t, "pending", false)
		f.mu.Lock()
		f.windowLifetime = time.Second
		f.mu.Unlock()
		f.approveWorkerWindow(w)
		w.press('x')
		if !strings.Contains(w.painted(), "y confirm") {
			t.Fatal("missing live confirmation")
		}
		time.Sleep(time.Second)
		if page := w.painted(); strings.Contains(page, "y confirm") || strings.Contains(page, "Stop tools/lead") {
			t.Error("offered expired confirmation")
		}
		before := f.requestIndex()
		w.press('y')
		f.checkOperations(before)
	})
}

// Capture paints synchronously inside the synctest bubble. The size comes
// from the terminal that supplies the input.
type recordedScreen struct {
	bytes.Buffer
	tty *os.File
}

func (s *recordedScreen) Fd() uintptr { return s.tty.Fd() }

func TestDeskResizeAtVerifiedPaint(t *testing.T) {
	for _, event := range []string{"size before paint", "size during write", "unknown size after write", "notice during flush", "size across flush read"} {
		t.Run(event, func(t *testing.T) { testDeskResizeAtVerifiedPaint(t, event) })
	}
}

func testDeskResizeAtVerifiedPaint(t *testing.T, event string) {
	synctest.Test(t, func(t *testing.T) {
		f := newControlPeer(t)
		w := f.worker()
		w.press('b')
		if w.screen.confirm.Op != clientapi.OpBrakeStop {
			t.Fatal("missing brake-stop confirmation")
		}
		master, tty := openPty(t)
		restore, err := makeRaw(tty)
		if err != nil {
			t.Fatal(err)
		}
		defer restore()
		const rows = 8
		resizeDeskPTY(t, tty, rows, testCols)
		var terminal deskTerminal
		terminal.keyboard(tty)
		keys := make(chan keyMsg)
		updates := make(chan *deskScreen)
		sigs := make(chan os.Signal, 1)
		end := make(chan error)
		done := make(chan error, 1)
		var hold atomic.Bool
		out := &heldWrite{terminalOutput: &recordedScreen{tty: tty}, started: make(chan struct{}), resume: make(chan struct{}),
			matches: func([]byte) bool { return hold.Load() }}
		go func() { done <- terminal.loop(out, sigs, keys, updates, w.keys, end) }()
		defer func() { close(end); <-done }()
		resume := sync.OnceFunc(func() { close(out.resume) })
		defer resume()
		updates <- w.screen
		time.Sleep(promptDwell)
		synctest.Wait()
		before := f.requestIndex()
		keys <- keyMsg{generation: terminal.painted.Load(), data: []byte("y")}
		verified := <-w.updates
		if verified.submitting == nil {
			t.Fatal("worker did not reach the verified paint")
		}
		synctest.Wait()
		switch event {
		case "size before paint":
			// With no input or resize notice, only the next paint's
			// geometry sample can retire the earlier y.
			resizeDeskPTY(t, tty, rows, testCols+1)
		case "size during write":
			hold.Store(true)
		case "unknown size after write":
			size := terminal.size
			calls := 0
			terminal.size = func(fd uintptr) (int, int, bool) {
				calls++
				rows, cols, known := size(fd)
				if calls == 2 {
					terminal.size = size
					return rows, cols, false
				}
				return rows, cols, known
			}
		case "notice during flush":
			queued := terminal.queued
			terminal.queued = func() (int, error) {
				terminal.queued = queued
				sigs <- syscall.SIGWINCH
				return queued()
			}
		case "size across flush read":
			// A crossed y between fitting sizes leaves its prompt live.
			// Only the revision observed by this read can retire the old y.
			if _, err := master.WriteString("y"); err != nil {
				t.Fatal(err)
			}
			if n, err := unix.Poll([]unix.PollFd{{Fd: terminal.fd, Events: unix.POLLIN}}, 1000); n != 1 || err != nil {
				t.Fatalf("queued y: poll returned %d, %v", n, err)
			}
			read := terminal.read
			terminal.read = func(buf []byte) (int, error) {
				n, err := read(buf)
				terminal.read = read
				resizeDeskPTY(t, tty, rows, testCols+1)
				// Restore the paint's size after readInput samples the wider
				// PTY, so the acknowledgement cannot see the change itself.
				queued := terminal.queued
				terminal.queued = func() (int, error) {
					terminal.queued = queued
					resizeDeskPTY(t, tty, rows, testCols)
					return queued()
				}
				return n, err
			}
		}
		updates <- verified
		if hold.Load() {
			<-out.started
			// Leave the input queue empty and withhold SIGWINCH until the
			// worker has acted on the acknowledgement.
			resizeDeskPTY(t, tty, rows-1, testCols)
			resume()
		}
		w.next()
		f.checkOperations(before)
		if !strings.Contains(w.screen.note, "Action cancelled") {
			t.Fatalf("after verified paint: %q", w.screen.note)
		}
	})
}

// The window expires between two worker reads. Drive the terminal's clock
// repaint and send the first key from its ordinary footer through dispatch.
func TestDeskAdvertisedKeyAfterPromptExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, w := deskStart(t, "pending", false)
		f.mu.Lock()
		f.windowLifetime = time.Second
		f.mu.Unlock()
		f.approveWorkerWindow(w)
		w.press('x')
		if !strings.Contains(w.painted(), "y confirm") {
			t.Fatal("missing stop prompt")
		}
		var terminal deskTerminal
		_, input := openPty(t)
		if err := unix.IoctlSetWinsize(int(input.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 80}); err != nil {
			t.Fatal(err)
		}
		out := &recordedScreen{tty: input}
		terminal.keyboard(input)
		keys := make(chan keyMsg)
		updates := make(chan *deskScreen)
		sigs := make(chan os.Signal)
		done := make(chan error, 1)
		go func() { done <- terminal.loop(out, sigs, keys, updates, w.keys, nil) }()
		defer func() { sigs <- syscall.SIGTERM; <-done }()
		updates <- w.screen
		synctest.Wait()
		installed := func() *confirmationGeneration {
			terminal.mu.Lock()
			defer terminal.mu.Unlock()
			return terminal.prompt.generation
		}
		if installed() != w.screen.generation {
			t.Fatal("terminal did not install the drawn stop prompt")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if installed() != nil {
			t.Fatal("ordinary footer kept the expired prompt generation")
		}
		page := out.String()
		footer := page[strings.LastIndex(page, "\x1b[24;1H"):]
		if !strings.Contains(styleSequence.ReplaceAllString(footer, ""), "L lock desk") {
			t.Fatal("lock missing from painted footer")
		}
		keys <- keyMsg{data: []byte("L"), generation: terminal.painted.Load()}
		w.next()
		if w.screen.confirm.Op != clientapi.OpDeskLock {
			t.Fatal("hidden stop prompt consumed the advertised lock key")
		}
	})
}

// Hold a selected write before any of its bytes reach the terminal.
type heldWrite struct {
	terminalOutput
	started, resume chan struct{}
	matches         func([]byte) bool
	once            sync.Once
}

func (w *heldWrite) Write(p []byte) (int, error) {
	if w.matches(p) {
		w.once.Do(func() { close(w.started); <-w.resume })
	}
	return w.terminalOutput.Write(p)
}

func TestDeskKeyReadBeforePromptPaint(t *testing.T) {
	for _, stale := range []string{"y", "n", "q"} {
		t.Run(stale, func(t *testing.T) {
			master, tty := openPty(t)
			if err := unix.IoctlSetWinsize(int(tty.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: testRows, Col: testCols}); err != nil {
				t.Fatal(err)
			}
			restore, err := makeRaw(tty)
			if err != nil {
				t.Fatal(err)
			}
			defer restore()
			newSink(master)
			actions := make(chan deskKey, 1)
			afterAction := make(chan struct{})
			paintedAction := sync.OnceFunc(func() { close(afterAction) })
			out := &heldWrite{terminalOutput: tty, started: make(chan struct{}), resume: make(chan struct{}), matches: func(p []byte) bool {
				if len(actions) > 0 {
					paintedAction()
				}
				return strings.Contains(string(p), "y confirm")
			}}
			ticks := make(chan time.Time)
			terminal := deskTerminal{ticks: ticks}
			advance := advanceAndArm(t, &terminal, fakePromptClock(&terminal))
			terminal.keyboard(tty)
			consumed, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			read := terminal.pollKeys(t.Context(), unix.Poll, func(gen uint64, buf []byte) keyMsg {
				msg := terminal.readKey(gen, buf)
				if msg.err == nil {
					once.Do(func() { close(consumed); <-release })
				}
				return msg
			})
			keys := make(chan keyMsg)
			updates := make(chan *deskScreen)
			sigs := make(chan os.Signal)
			end := make(chan error)
			done := make(chan struct{})
			go func() {
				defer close(done)
				if err := terminal.loop(out, sigs, keys, updates, actions, end); err != nil {
					t.Error(err)
				}
			}()
			resumeWrite := sync.OnceFunc(func() { close(out.resume) })
			resumeRead := sync.OnceFunc(func() { close(release) })
			defer func() { resumeWrite(); resumeRead(); close(end); <-done }()
			ticks <- time.Now()
			earlier := terminal.painted.Load()
			writeKey := func(key string) {
				t.Helper()
				if _, err := master.WriteString(key); err != nil {
					t.Fatal(err)
				}
			}
			writeKey(stale)
			select {
			case <-consumed:
			case <-time.After(time.Second):
				t.Fatal("keyboard did not consume earlier key")
			}
			prompt := &deskScreen{}
			prompt.caps = clientapi.TargetCapabilities{"directory": {clientapi.OpDirectoryList, clientapi.OpDeskLock}}
			prompt.confirm.Op = clientapi.OpDeskLock
			prompt.generation = new(confirmationGeneration)
			updates <- prompt
			<-out.started
			if terminal.painted.Load() != earlier {
				t.Error("published generation before the prompt write completed")
			}
			// A second confirmation waits in the kernel while Read is returning
			// the first key and the prompt write is still blocked.
			writeKey("y")
			queued := func() int {
				n, err := unix.IoctlGetInt(int(tty.Fd()), unix.TIOCINQ)
				if err != nil {
					t.Fatal(err)
				}
				return n
			}
			waitFor(t, "queued confirmation", func() bool { return queued() == 1 })
			resumeWrite()
			ticks <- time.Now()
			if queued() != 0 {
				t.Fatal("pre-paint confirmation remained in the tty queue")
			}
			resumeRead()
			keys <- <-read
			select {
			case ticks <- time.Now():
			case <-done:
				t.Fatalf("earlier %q ended the session at the new prompt", stale)
			}
			select {
			case k := <-actions:
				t.Fatalf("earlier %q reached the new prompt as %q", stale, k.key)
			default:
			}
			if !prompt.promptLive() {
				t.Fatalf("earlier %q cancelled the new prompt", stale)
			}
			advance(promptDwell)
			writeKey("y")
			keys <- <-read
			// Wait for the repaint caused by y to select its prompt. A
			// second tick here would race the subsequent quit with a redraw.
			select {
			case <-afterAction:
			case <-time.After(time.Second):
				t.Fatal("missing repaint after confirmation")
			}
			select {
			case k := <-actions:
				if k.key != 'y' || k.screen != prompt {
					t.Fatalf("fresh confirmation = %+v", k)
				}
			default:
				t.Fatal("missing fresh confirmation")
			}
			writeKey("q")
			keys <- <-read
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("fresh quit did not end the session")
			}
		})
	}
}

func TestDeskLiveRefusalShowsSubmittedCommandID(t *testing.T) {
	f := newControlPeer(t)
	f.refuseOp, f.refuseCode = clientapi.OpBrakeStop, "command-conflict"
	w := f.worker()
	w.press('b')
	w.press('y')
	req := f.operation(clientapi.OpBrakeStop)
	cmd, err := clientapi.DecodeLeadCommand(req.Op, req.Params)
	if err != nil {
		t.Fatal(err)
	}
	const cols = 60
	page := w.screen.paint(testRows, cols, time.Now())
	if !bytes.Contains(page, []byte("command-conflict")) ||
		!bytes.Contains(page, styled(nil, testRows-2, cols, deskgrid.Bold, cmd.CommandID)) {
		t.Fatalf("live refusal did not show command %s: note %q", cmd.CommandID, w.screen.note)
	}
}

func TestDeskPaintRefusalReceipt(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	const result = "lead.start: refused: skills-digest"
	const suffix = " (" + id + ")"
	const withDetail = "lead.start: refused (preflight)"
	for _, tc := range []struct {
		result string
		cols   int
		want   []string // broker rows ending immediately above the confirmation
	}{
		{result, len(result + suffix), []string{result + suffix}},
		{result, 60, []string{result, id}},
		{result, 32, []string{id}},
		{result, 24, []string{id[:24], id[24:]}},
		{withDetail, 32, []string{withDetail, id}},
	} {
		const rows = 24
		s := deskScreen{deskState: deskState{note: tc.result + suffix}}
		out := s.paint(rows, tc.cols, time.Now())
		for i, want := range tc.want {
			row := rows - 1 - len(tc.want) + i
			if !bytes.Contains(out, styled(nil, row, tc.cols, deskgrid.Bold, want)) {
				t.Errorf("%d columns: want %q on row %d", tc.cols, want, row)
			}
		}
	}
}

func TestDeskHolderRefusal(t *testing.T) {
	for _, tc := range []struct{ result, reason, shown string }{
		{"not-done", "holder-preflight-refused-skills-digest", "refused: skills-digest"},
		{"not-done", "holder-preflight-refused", "refused"},
		{"not-done", "holder-refused", "not-done"},
		{"not-done", "holder-preflight-refused-unknown text", "refused"},
		{"uncertain", "holder-preflight-refused-skills-digest", "uncertain"},
		{"not-done", "launch-changed", "not-done"},
	} {
		got := deskReceiptResult(clientapi.OpLeadStart, clientapi.LeadReceipt{Result: tc.result, Reason: tc.reason})
		if got != tc.shown {
			t.Errorf("display for %q %q = %q, want %q", tc.result, tc.reason, got, tc.shown)
		}
	}
}

// change makes the nth change that a value can have: one for each field, and
// for a pointer unset and then each change of what it points to. It returns the
// name of what it changed, or "" when the value has fewer changes.
func change(t *testing.T, name string, v reflect.Value, n *int) string {
	t.Helper()
	at, isTime := v.Interface().(time.Time)
	if v.Kind() == reflect.Struct && !isTime {
		for i := range v.NumField() {
			if changed := change(t, name+"."+v.Type().Field(i).Name, v.Field(i), n); changed != "" {
				return changed
			}
		}
		return ""
	}
	if v.Kind() == reflect.Pointer && v.IsNil() {
		t.Fatalf("%s is unset in the test's screen, so its changes are not tested", name)
	}
	if *n > 0 {
		*n--
		if v.Kind() == reflect.Pointer {
			return change(t, name, v.Elem(), n)
		}
		return ""
	}
	switch v.Kind() {
	case reflect.Struct:
		v.Set(reflect.ValueOf(at.Add(2 * time.Second)))
	case reflect.Pointer:
		v.SetZero()
		return name + " unset"
	case reflect.String:
		v.SetString(v.String() + "x")
	case reflect.Bool:
		v.SetBool(!v.Bool())
	case reflect.Int, reflect.Int64:
		v.SetInt(v.Int() + 1)
	case reflect.Uint8, reflect.Uint64:
		v.SetUint(v.Uint() + 1)
	case reflect.Slice:
		v.Set(reflect.Append(v, reflect.New(v.Type().Elem()).Elem()))
	default:
		t.Fatalf("no case for %s, a %s: add one here and to the comparison", name, v.Type())
	}
	return name
}

// A periodic read that changed anything has to publish a screen, or a key would
// act on something the user did not see. Every field of the worker's screen
// needs a case, and a new field without one fails here.
func TestDeskRefreshComparesEveryField(t *testing.T) {
	base := time.Now()
	view, compose, generation := newView(nil, nil), newComposeSession(desk.Draft{}), &confirmationGeneration{rootExpires: base}
	// Two calls share only the three pointers that are compared as such.
	full := func() *deskScreen {
		in := func(d time.Duration) *time.Time { return new(base.Add(d)) }
		row := func(target string) clientapi.DirectoryRow {
			return clientapi.DirectoryRow{Target: target, Launch: &clientapi.DirectoryLaunch{Epoch: 1, Intent: "i"}, Coordinators: new(2), DialogWaiting: new(true)}
		}
		s := &deskScreen{view: view, viewError: "error"}
		s.rows = []clientapi.DirectoryRow{row("a"), row("b")}
		s.caps = clientapi.TargetCapabilities{"a": {clientapi.OpWindowStatus}, "b": {}}
		s.status = statusRead{Outcome: readOK, DeskWindowStatus: clientapi.DeskWindowStatus{
			WindowLaunch: new("launch"), Coordinators: new(2), DialogWaiting: new(true), OfferedOps: []string{"stop"},
			ExpiresAt: in(time.Minute), GrantExpiresAt: in(time.Hour), PendingExpiresAt: in(2 * time.Hour), PendingRemaining: new(time.Minute),
		}}
		s.root = clientapi.DeskStopStatus{Epoch: 1, ExpiresAt: base, Coordinators: new(2)}
		s.card = clientapi.DeskCard{ID: "card", Expires: base}
		s.requestExpires = base
		s.compose, s.generation = compose, generation
		return s
	}
	check := func(name string, change func(*deskScreen), same bool) {
		t.Helper()
		shown, now := full(), full()
		change(now)
		if now.unchanged(shown) != same || shown.unchanged(now) != same {
			t.Errorf("%s: want unchanged %v", name, same)
		}
	}
	check("nothing", func(*deskScreen) {}, true)
	if full().unchanged(nil) {
		t.Error("unchanged from no screen")
	}

	cases := map[string]func(*deskScreen){
		"rows":           func(s *deskScreen) { s.rows = s.rows[:1] },
		"index":          func(s *deskScreen) { s.index++ },
		"caps":           func(s *deskScreen) { s.caps["a"] = append(s.caps["a"], clientapi.OpLeadStop) },
		"status":         func(s *deskScreen) { s.status = statusRead{} },
		"root":           func(s *deskScreen) { s.root = clientapi.DeskStopStatus{} },
		"requestID":      func(s *deskScreen) { s.requestID = "x" },
		"card":           func(s *deskScreen) { s.card = clientapi.DeskCard{} },
		"startCard":      func(s *deskScreen) { s.startCard = "x" },
		"confirm":        func(s *deskScreen) { s.confirm.CardID = "x" },
		"generation":     func(s *deskScreen) { s.generation = &confirmationGeneration{rootExpires: base} }, // another prompt
		"note":           func(s *deskScreen) { s.note = "x" },
		"result":         func(s *deskScreen) { s.result.lead.target = "x" },
		"unsent":         func(s *deskScreen) { s.unsent.open = true },
		"pending":        func(s *deskScreen) { s.pending.items[7].result = "x" },
		"requestTarget":  func(s *deskScreen) { s.requestTarget = "x" },
		"requestLaunch":  func(s *deskScreen) { s.requestLaunch = "x" },
		"requestExpires": func(s *deskScreen) { s.requestExpires = base.Add(1) },
		"requestCode":    func(s *deskScreen) { s.requestCode = "x" },
		"opened":         func(s *deskScreen) { s.opened = true },
		"startTarget":    func(s *deskScreen) { s.startTarget = "x" },
		"startLaunch":    func(s *deskScreen) { s.startLaunch = "x" },
		"startEpoch":     func(s *deskScreen) { s.startEpoch++ },
		"lastTarget":     func(s *deskScreen) { s.lastTarget = "x" },
		"lastLaunch":     func(s *deskScreen) { s.lastLaunch = "x" },
		"compose":        func(s *deskScreen) { s.compose = newComposeSession(desk.Draft{}) },
		"draft":          func(s *deskScreen) { s.draft, _ = s.draft.Apply(desk.Type("x")) },
		"draftRow":       func(s *deskScreen) { s.draftRow.Launch = "x" },
		"send":           func(s *deskScreen) { s.send.text = "x" },
		"interrupted":    func(s *deskScreen) { s.interrupted.target = "x" },
		"recording":      func(s *deskScreen) { s.recording.text = "x" },
		"playback":       func(s *deskScreen) { s.playback = true },
		"view":           func(s *deskScreen) { s.view = newView(nil, nil) },
		"play":           func(s *deskScreen) { s.play = new(playback) }, // opened, or closed by a read
		"viewError":      func(s *deskScreen) { s.viewError = "x" },
		"waiting":        func(s *deskScreen) { s.waiting = "x" },
	}
	// deskState is walked itself. The worker's own state never has the others.
	leftOut := []string{"deskState", "submitting", "missed"}
	for _, typ := range []reflect.Type{reflect.TypeFor[deskScreen](), reflect.TypeFor[deskState]()} {
		for i := range typ.NumField() {
			name := typ.Field(i).Name
			if slices.Contains(leftOut, name) {
				continue
			}
			if cases[name] == nil {
				t.Errorf("no case for the field %s of %s: compare it in unchanged", name, typ)
				continue
			}
			check(name, cases[name], false)
		}
	}
	// Each field of what the daemon sends, also behind a pointer.
	for name, part := range map[string]func(*deskScreen) any{
		"status": func(s *deskScreen) any { return &s.status },
		"row":    func(s *deskScreen) any { return &s.rows[1] },
		"root":   func(s *deskScreen) any { return &s.root },
		"card":   func(s *deskScreen) any { return &s.card },
	} {
		for i := 0; ; i++ {
			var changed string
			nth := func(s *deskScreen) {
				n := i
				changed = change(t, name, reflect.ValueOf(part(s)).Elem(), &n)
			}
			if nth(full()); changed == "" {
				break
			}
			// Only the time left of a pending request is left out.
			check(changed, nth, strings.Contains(changed, ".PendingRemaining"))
		}
	}

	for name, deadline := range map[string]func(*deskScreen) *time.Time{
		"window expiry":  func(s *deskScreen) *time.Time { return s.status.ExpiresAt },
		"grant expiry":   func(s *deskScreen) *time.Time { return s.status.GrantExpiresAt },
		"pending expiry": func(s *deskScreen) *time.Time { return s.status.PendingExpiresAt },
		"card expiry":    func(s *deskScreen) *time.Time { return &s.card.Expires },
	} {
		for by, same := range map[time.Duration]bool{time.Millisecond: true, time.Second: false, 2 * time.Second: false} {
			check(fmt.Sprintf("%s by %v", name, by), func(s *deskScreen) { *deadline(s) = deadline(s).Add(by) }, same)
		}
	}
	check("card expiry unset", func(s *deskScreen) { s.card.Expires = time.Time{} }, false)
	check("root expiry by 1 ns", func(s *deskScreen) { s.root.ExpiresAt = base.Add(1) }, false)
	check("the same times in another zone", func(s *deskScreen) {
		s.root.ExpiresAt, s.requestExpires, s.card.Expires = base.UTC(), base.UTC(), base.UTC()
	}, true)

	// The worker compares with the published screen, not with its last read.
	t.Run("small steps add up", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newControlPeer(t)
			f.steady = time.Now()
			w := f.worker()
			w.press('w')
			f.approveWorkerWindow(w)
			shown := *w.screen.status.ExpiresAt
			for range 20 {
				f.mu.Lock()
				f.windowLifetime += 100 * time.Millisecond
				f.mu.Unlock()
				select {
				case s := <-w.updates:
					if moved := s.status.ExpiresAt.Sub(shown); moved < time.Second {
						t.Errorf("published at a difference of %v", moved)
					}
					return
				case <-time.After(2 * time.Second): // one refresh
				}
			}
			t.Error("a deadline moved by 2 s in small steps, and no screen was published")
		})
	})
}

// The refresh looks at the recordings before it compares. A listing that is
// late at the tick makes the state unknown in the poll itself, and that very
// refresh publishes it.
func TestDeskRefreshPublishesLateRecording(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newControlPeer(t)
		f.steady = time.Now()
		src := newRecordings("/nonexistent", 0)
		src.read = func(string, clientapi.DirectoryLaunch, time.Time) string { return recordingOn }
		f.tuneViews = func(v *Views) { v.recordings = src }
		w := f.worker()
		w.next() // the first listing
		w.next() // the first refresh, which publishes once more
		if got := w.screen.recordingText(); got != recordingOn {
			t.Fatalf("recording state %q, want %q", got, recordingOn)
		}
		synctest.Wait()
		// A listing of an earlier connection runs, past its deadline.
		src.mu.Lock()
		src.since = time.Now().Add(-2 * recordingDeadline)
		src.mu.Unlock()
		start := time.Now()
		w.next()
		if got := w.screen.recordingText(); got != recordingUnknown {
			t.Errorf("recording state %q, want %q", got, recordingUnknown)
		}
		if after := time.Since(start); after > f.views.refreshEvery {
			t.Errorf("published after %v, not by the next refresh", after)
		}
	})
}
