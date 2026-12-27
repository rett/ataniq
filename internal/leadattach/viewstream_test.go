package leadattach_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"

	"ataniq/internal/clientapi"
	"ataniq/internal/leadattach"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/terminalconsole"
	"ataniq/internal/terminalconsole/sessionpane"
	"ataniq/internal/viewwire"
)

// A viewer over a desk view stream. A test-side relay speaks to the client in
// viewwire lines over net.Pipe, as the daemon does, and to the harness's
// holder as the daemon would (a Hello, then it copies the holder's frames).

func TestN4ViewRelay(t *testing.T) {
	t.Run("FreshSnapshotAfterReconnect", testStreamFreshSnapshotAfterReconnect)
	t.Run("ViewRelayNoInput", testStreamNoInput)
	t.Run("OpenFrameExact", testStreamOpenFrameExact)
	t.Run("OpenRefusedWaits", testStreamOpenRefusedWaits)
	t.Run("ViewEndReason", testStreamViewEndReason)
	t.Run("MalformedLineEnds", testStreamMalformedLineEnds)
	t.Run("EpochChangeReselects", testStreamEpochChangeReselects)
}

// vsTokens is a view token source the test fills.
type vsTokens struct {
	mu    sync.Mutex
	queue []string
	given []string
	calls int
	// rest, when not empty, is given at every ask once the queue is empty;
	// repeats counts those asks.
	rest    string
	repeats int
}

func newToken() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func (s *vsTokens) give(tokens ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queue = append(s.queue, tokens...)
	s.given = append(s.given, tokens...)
}

// goOn makes the source go on giving token once the queue is empty.
func (s *vsTokens) goOn(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rest = token
}

func (s *vsTokens) ViewerTicket(context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if len(s.queue) == 0 {
		if s.rest != "" {
			s.repeats++
			return s.rest, nil
		}
		return "", leadattach.ErrNoTicket
	}
	t := s.queue[0]
	s.queue = s.queue[1:]
	return t, nil
}

// vsStream is the daemon's end of one view stream.
type vsStream struct {
	t    *testing.T
	conn net.Conn
	br   *bufio.Reader
	open []byte // the first line the client wrote
	// after collects every byte the client wrote after the open line, until
	// the stream ends; closed when it has.
	afterMu sync.Mutex
	after   []byte
	done    chan struct{}
	wmu     sync.Mutex
	enc     viewwire.Encoder
}

// line writes one line to the client.
func (st *vsStream) line(b []byte) {
	st.t.Helper()
	st.wmu.Lock()
	defer st.wmu.Unlock()
	_ = st.conn.SetWriteDeadline(time.Now().Add(wait))
	if _, err := st.conn.Write(append(append([]byte(nil), b...), '\n')); err != nil {
		st.t.Errorf("relay: write a line: %v", err)
	}
}

// frame writes one holder frame as viewwire lines.
func (st *vsStream) frame(typ byte, payload []byte) error {
	return st.enc.EachLine(typ, payload, func(l []byte) error {
		st.wmu.Lock()
		defer st.wmu.Unlock()
		_ = st.conn.SetWriteDeadline(time.Now().Add(wait))
		_, err := st.conn.Write(append(l, '\n'))
		return err
	})
}

// end writes the end line and closes the stream.
func (st *vsStream) end(reason string) {
	st.t.Helper()
	l, err := st.enc.End(reason)
	if err != nil {
		st.t.Fatal(err)
	}
	st.line(l)
	st.conn.Close()
}

func (st *vsStream) token() string {
	var f struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(st.open, &f)
	return f.Token
}

// afterOpen waits until the stream ended and returns what the client wrote
// after its open line.
func (st *vsStream) afterOpen() []byte {
	st.t.Helper()
	select {
	case <-st.done:
	case <-time.After(wait):
		st.t.Fatal("the client's side of the stream did not end")
	}
	st.afterMu.Lock()
	defer st.afterMu.Unlock()
	return st.after
}

// vsRelay hands the client a stream per dial.
type vsRelay struct {
	t       *testing.T
	streams chan *vsStream
}

func (r *vsRelay) dial(ctx context.Context, path string) (net.Conn, error) {
	if path != "desk" {
		r.t.Errorf("the client dialled %q, not the desk socket it was given", path)
	}
	client, daemon := net.Pipe()
	st := &vsStream{t: r.t, conn: daemon, br: bufio.NewReader(daemon), done: make(chan struct{})}
	go func() {
		_ = daemon.SetReadDeadline(time.Now().Add(wait))
		line, err := st.br.ReadBytes('\n')
		if err != nil {
			close(st.done)
			return
		}
		st.open = bytes.TrimSuffix(line, []byte("\n"))
		_ = daemon.SetReadDeadline(time.Time{})
		r.streams <- st
		rest, _ := io.ReadAll(st.br)
		st.afterMu.Lock()
		st.after = rest
		st.afterMu.Unlock()
		close(st.done)
	}()
	return client, nil
}

// accept returns the next stream the client opened.
func (r *vsRelay) accept() *vsStream {
	r.t.Helper()
	select {
	case st := <-r.streams:
		r.t.Cleanup(func() { st.conn.Close() })
		return st
	case <-time.After(wait):
		r.t.Fatal("the client opened no view stream")
	}
	return nil
}

// answer writes clientapi's answer to the open line: ok, or a refusal.
func (st *vsStream) answer(code string) {
	st.t.Helper()
	var f struct {
		RequestID string `json:"request_id"`
	}
	_ = json.Unmarshal(st.open, &f)
	if code == "" {
		st.line([]byte(`{"protocol":"ataniq.client/2","request_id":"` + f.RequestID + `","ok":true,"result":{"kind":"view-stream","conn":"0a1b2c3d"}}`))
		return
	}
	st.line([]byte(`{"protocol":"ataniq.client/2","request_id":"` + f.RequestID + `","ok":false,"error":{"code":"` + code + `","message":"the managed request is not authorized"}}`))
	st.conn.Close()
}

// relayHolder attaches to the harness's holder with a Hello, as the daemon
// does, and copies its frames onto the stream until the holder closes; then
// it writes holder-ended and closes the stream.
func (st *vsStream) relayHolder(h *holder) *hconn {
	st.t.Helper()
	hcConn, err := h.dial(context.Background(), "pipe")
	if err != nil {
		st.t.Fatal(err)
	}
	hello, err := wire.EncodeHello(wire.Hello{Version: wire.ProtocolVersion, Ticket: strings.Repeat("ab", 32), Name: "relay", Columns: 80, Rows: 24})
	if err != nil {
		st.t.Fatal(err)
	}
	if err := wire.Write(hcConn, wire.ToHolder, wire.TypeHello, hello); err != nil {
		st.t.Fatal(err)
	}
	hc := h.accept()
	go func() {
		rd := wire.NewReader(hcConn, wire.ToClient)
		for {
			f, err := rd.Next()
			if err != nil {
				break
			}
			if st.frame(f.Type, f.Payload) != nil {
				hcConn.Close()
				return
			}
		}
		if l, err := st.enc.End(viewwire.EndHolderEnded); err == nil {
			st.wmu.Lock()
			_ = st.conn.SetWriteDeadline(time.Now().Add(wait))
			_, _ = st.conn.Write(append(l, '\n'))
			st.wmu.Unlock()
		}
		st.conn.Close()
	}()
	return hc
}

type vsEnv struct {
	*env
	relay  *vsRelay
	tokens *vsTokens
}

// newStreamEnv is a viewer over view streams; the client starts and waits for
// a token.
func newStreamEnv(t *testing.T, mutate func(*leadattach.Config)) *vsEnv {
	t.Helper()
	ve := &vsEnv{relay: &vsRelay{t: t, streams: make(chan *vsStream, 8)}, tokens: &vsTokens{}}
	e := &env{t: t, tickets: &tickets{}, clock: &scaledClock{}, wake: make(chan struct{}, 1), h: newPipeHolder(t)}
	e.pane = sessionpane.New(80, 24, sessionpane.Options{})
	t.Cleanup(e.pane.Close)
	cfg := leadattach.Config{Socket: "desk", Name: "test console", Dial: ve.relay.dial, Clock: e.clock}
	if mutate != nil {
		mutate(&cfg)
	}
	e.c = leadattach.NewViewStreamViewer(cfg, ve.tokens)
	t.Cleanup(e.c.Close)
	ve.env = e
	e.start()
	return ve
}

// attachStream gives a token, opens the stream, attaches the holder, welcomes
// the client as the viewer of lead-one at epoch 3 and sends the first
// snapshot.
func (ve *vsEnv) attachStream() (*vsStream, *hconn) {
	ve.t.Helper()
	ve.tokens.give(newToken())
	st := ve.relay.accept()
	st.answer("")
	hc := st.relayHolder(ve.h)
	hc.welcome(wire.RoleViewer)
	hc.snapshot()
	ve.untilConn(terminalconsole.LiveAttached)
	return st, hc
}

func testStreamFreshSnapshotAfterReconnect(t *testing.T) {
	ve := newStreamEnv(t, nil)
	st1, hc1 := ve.attachStream()
	hc1.write("first stream\r\n")
	ve.sameScreen(hc1)
	hc1.nc.Close()
	ve.until("the end of stream 1", func(s terminalconsole.LiveStatus) bool {
		return s.Conn == terminalconsole.LiveWaitingTicket && strings.Contains(s.Reason, viewwire.EndHolderEnded)
	})
	st1.afterOpen()
	// Stream 2: a new token, and the pane is stream 2's snapshot and output.
	ve.tokens.give(newToken())
	st2 := ve.relay.accept()
	if st2.token() == st1.token() || st2.token() != ve.tokens.given[1] {
		t.Fatal("stream 2 did not open with a new token")
	}
	st2.answer("")
	hc2 := st2.relayHolder(ve.h)
	hc2.welcome(wire.RoleViewer)
	hc2.pane.Write([]byte("second stream\r\n"))
	hc2.snapshot()
	hc2.write("more\r\n")
	ve.untilConn(terminalconsole.LiveAttached)
	ve.sameScreen(hc2)
	if txt := paneText(ve.pane); strings.Contains(txt, "first stream") || !strings.Contains(txt, "second stream") {
		t.Fatalf("the pane after the reconnect: %q", txt)
	}
}

func testStreamNoInput(t *testing.T) {
	ve := newStreamEnv(t, nil)
	var streams []*vsStream
	for i := 0; i < 2; i++ {
		st, hc := ve.attachStream()
		streams = append(streams, st)
		ve.sink.Key(keyA)
		ve.sink.Paste("pasted")
		ve.sink.Mouse(uv.MouseClickEvent{X: 1, Y: 1, Button: uv.MouseLeft})
		ve.c.Resize(120, 40)
		ve.until("the refused input", func(s terminalconsole.LiveStatus) bool { return s.RefusedInput >= uint64(3*(i+1)) })
		if i == 0 {
			hc.nc.Close()
			ve.until("the end of stream 1", func(s terminalconsole.LiveStatus) bool {
				return s.Conn == terminalconsole.LiveWaitingTicket
			})
		}
	}
	ve.c.Close()
	for i, st := range streams {
		if after := st.afterOpen(); len(after) != 0 {
			t.Fatalf("stream %d: the client wrote %q after its open line", i, after)
		}
		if !bytes.HasPrefix(st.open, []byte(`{"protocol":"ataniq.client/2","frame":"open"`)) {
			t.Fatalf("stream %d: the first line is %q", i, st.open)
		}
	}
}

func testStreamOpenFrameExact(t *testing.T) {
	ve := newStreamEnv(t, nil)
	tok := newToken()
	ve.tokens.give(tok)
	st := ve.relay.accept()
	var f map[string]any
	if err := json.Unmarshal(st.open, &f); err != nil || len(f) != 5 {
		t.Fatalf("the open line %s: %v", st.open, err)
	}
	id, _ := f["request_id"].(string)
	want, err := viewwire.EncodeOpen(id, tok)
	if err != nil || !bytes.Equal(st.open, want) {
		t.Fatalf("the open line %s, want %s", st.open, want)
	}
	if f["kind"] != clientapi.KindViewStream || f["token"] != tok {
		t.Fatalf("the open line %s", st.open)
	}
	st.answer("forbidden")
	// A malformed token from the source is not sent: no stream opens. The
	// client says why only until its next ask, so the source goes on giving
	// the second form. A second ask for it shows the first was refused.
	ve.tokens.give(strings.Repeat("ab", 32))
	ve.tokens.goOn(strings.ToUpper(newToken()))
	ve.until("the reason", func(s terminalconsole.LiveStatus) bool {
		ve.tokens.mu.Lock()
		defer ve.tokens.mu.Unlock()
		return len(ve.tokens.queue) == 0 && ve.tokens.repeats >= 2 && strings.Contains(s.Reason, "malformed")
	})
	select {
	case st := <-ve.relay.streams:
		t.Fatalf("a malformed token opened a stream: %s", st.open)
	default:
	}
}

// armedClock is the scaled clock, except that the first wait asked after it
// is armed ends only when the test ends it: until then the client stays where
// it is, and so does its status.
type armedClock struct {
	*scaledClock
	armed atomic.Bool
	held  chan chan time.Time
}

func (c *armedClock) NewTimer(d time.Duration) leadattach.Timer {
	if !c.armed.CompareAndSwap(true, false) {
		return c.scaledClock.NewTimer(d)
	}
	c.mu.Lock()
	c.durs = append(c.durs, d)
	c.mu.Unlock()
	ch := make(chan time.Time, 1)
	c.held <- ch
	return heldTimer{ch}
}

func testStreamOpenRefusedWaits(t *testing.T) {
	var clock *armedClock
	ve := newStreamEnv(t, func(c *leadattach.Config) {
		clock = &armedClock{scaledClock: c.Clock.(*scaledClock), held: make(chan chan time.Time, 1)}
		c.Clock = clock
	})
	ve.tokens.give(newToken(), newToken())
	st := ve.relay.accept()
	// The next token is there already, so the next attempt takes the reason
	// away: hold the wait that follows the refusal.
	clock.armed.Store(true)
	st.answer("forbidden")
	ve.until("the refusal", func(s terminalconsole.LiveStatus) bool {
		return strings.Contains(s.Reason, "the daemon refused the view")
	})
	// The client read nothing more and closed the stream.
	if after := st.afterOpen(); len(after) != 0 {
		t.Fatalf("the client wrote %q", after)
	}
	select {
	case end := <-clock.held:
		if waits := ve.clock.asked(); waits[len(waits)-1] != leadattach.TicketPoll {
			t.Fatalf("the client did not wait a poll before the next attempt: %v", waits)
		}
		end <- time.Now()
	case <-time.After(wait):
		t.Fatal("the client did not wait before the next attempt")
	}
	st2 := ve.relay.accept()
	if st2.token() == st.token() {
		t.Fatal("the next attempt used the same token")
	}
}

func testStreamViewEndReason(t *testing.T) {
	ve := newStreamEnv(t, nil)
	for _, reason := range viewwire.EndReasons() {
		ve.tokens.give(newToken())
		st := ve.relay.accept()
		st.answer("")
		st.end(reason)
		ve.until(reason, func(s terminalconsole.LiveStatus) bool {
			return s.Conn == terminalconsole.LiveWaitingTicket && strings.Contains(s.Reason, "the view ended: "+reason)
		})
	}
}

func testStreamMalformedLineEnds(t *testing.T) {
	ve := newStreamEnv(t, nil)
	var enc viewwire.Encoder
	big, err := enc.Frame(wire.TypeSnapshot, make([]byte, wire.MaxHolderPayload+viewwire.MaxPartBytes))
	if err != nil {
		t.Fatal(err)
	}
	over := make([][]byte, len(big))
	for i, l := range big {
		over[i] = bytes.Replace(l, []byte(`"type":"snapshot"`), []byte(`"type":"output"`), 1)
	}
	for i, c := range []struct {
		name  string
		lines [][]byte
		why   string
	}{
		{"BadLine", [][]byte{[]byte(`{"protocol":"ataniq.client/2","frame":"view","seq":1}`)}, "bad view line"},
		{"SeqGap", [][]byte{[]byte(`{"protocol":"ataniq.client/2","frame":"view-end","seq":2,"reason":"closing"}`)}, "bad view line"},
		{"OverCap", over, "over its cap"},
	} {
		ve.tokens.give(newToken())
		st := ve.relay.accept()
		st.answer("")
		go func() {
			for _, l := range c.lines {
				st.wmu.Lock()
				_ = st.conn.SetWriteDeadline(time.Now().Add(wait))
				_, err := st.conn.Write(append(l, '\n'))
				st.wmu.Unlock()
				if err != nil {
					return
				}
			}
		}()
		ve.until(c.name, func(s terminalconsole.LiveStatus) bool {
			return s.Conn == terminalconsole.LiveWaitingTicket && strings.Contains(s.Reason, c.why)
		})
		// The protocol errors back off: the poll times 2, 4, 8.
		want := leadattach.TicketPoll * time.Duration(2<<i)
		found := false
		for _, d := range ve.clock.asked() {
			found = found || d == want
		}
		if !found {
			t.Fatalf("%s: no wait of %v in %v", c.name, want, ve.clock.asked())
		}
	}
}

func testStreamEpochChangeReselects(t *testing.T) {
	ve := newStreamEnv(t, func(c *leadattach.Config) { c.ExpectLead, c.ExpectEpoch = "lead-one", 3 })
	ve.tokens.give(newToken())
	st := ve.relay.accept()
	st.answer("")
	hc := st.relayHolder(ve.h)
	hc.welcomeTarget(wire.RoleViewer, "lead-one", 4)
	ve.untilConn(terminalconsole.LiveStoppedReselect)
	if counter(ve.c.Status(), "client-snapshots") != 0 {
		t.Fatal("a snapshot was applied from another epoch")
	}
}
