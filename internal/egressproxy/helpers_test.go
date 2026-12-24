package egressproxy

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The tests serve the proxy on an in-process listener on 127.0.0.1. The
// dialer is a fake that counts its calls and reaches a second test listener
// (the upstream) or fails or waits. No resolver, no outward network.

const (
	listed    = "api.example.test"
	signature = "egress-test-signature/1"

	// testUID is the account of every client, until a test sets another.
	testUID = 61001
)

// byTest is the uid member of testUID's journal lines.
var byTest = fmt.Sprintf(" uid=%d", testUID)

// journal collects the server's lines.
type journal struct {
	mu    sync.Mutex
	lines []string
}

func (j *journal) add(line string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.lines = append(j.lines, line)
}

func (j *journal) all() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]string(nil), j.lines...)
}

// wait answers the first line that has prefix, within 5 s.
func (j *journal) wait(t *testing.T, prefix string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, l := range j.all() {
			if strings.HasPrefix(l, prefix) {
				return l
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no journal line starts with %q: %q", prefix, j.all())
	return ""
}

// fakeDialer counts its calls. In mode "upstream" it reaches target, in
// "fail" it fails at once and in "hang" it waits for its context's end.
type fakeDialer struct {
	mode   string
	target string
	calls  atomic.Int32

	mu    sync.Mutex
	addrs []string
}

func (d *fakeDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	d.calls.Add(1)
	d.mu.Lock()
	d.addrs = append(d.addrs, network+" "+address)
	mode := d.mode
	d.mu.Unlock()
	switch mode {
	case "fail":
		return nil, errors.New("dial refused by the test")
	case "hang":
		<-ctx.Done()
		return nil, ctx.Err()
	}
	var nd net.Dialer
	return nd.DialContext(ctx, "tcp", d.target)
}

func (d *fakeDialer) setMode(mode string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.mode = mode
}

type harness struct {
	t        *testing.T
	s        *Server
	addr     string
	log      *journal
	dialer   *fakeDialer
	upstream chan net.Conn
	minute   chan time.Time
	stop     func()

	// uid is the account that the fake Caller answers, and with unknown it
	// fails. The server asks once for each connection, after its accept, so
	// a test changes them only when the connection before was admitted or
	// answered.
	uid     atomic.Uint32
	unknown atomic.Bool
}

// caller is the harness's Config.Caller.
func (h *harness) caller(net.Conn) (uint32, error) {
	if h.unknown.Load() {
		return 0, errors.New("no account in this test")
	}
	return h.uid.Load(), nil
}

// counted is what s counts for the account uid, zero when it has no record.
func counted(s *Server, uid uint32) usage {
	s.mu.Lock()
	defer s.mu.Unlock()
	if u := s.usage[account{uid: uid, known: true}]; u != nil {
		return *u
	}
	return usage{}
}

// start serves a proxy for listed with a fake dialer to a test upstream;
// change edits the configuration first.
func start(t *testing.T, change func(*Config)) *harness {
	t.Helper()
	return startClock(t, change, time.Now)
}

// startClock is start with the journal's clock now.
func startClock(t *testing.T, change func(*Config), now func() time.Time) *harness {
	t.Helper()
	up, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, log: &journal{}, upstream: make(chan net.Conn, 128), minute: make(chan time.Time)}
	h.uid.Store(testUID)
	h.dialer = &fakeDialer{mode: "upstream", target: up.Addr().String()}
	go func() {
		for {
			c, err := up.Accept()
			if err != nil {
				return
			}
			h.upstream <- c
		}
	}()
	c := Config{Hosts: []string{listed, "other.example.test"}, Port: 443, Signature: signature, Dialer: h.dialer, Caller: h.caller, Log: h.log.add, DialTime: time.Second}
	if change != nil {
		change(&c)
	}
	if h.s, err = newServer(c, now, h.minute); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	h.addr = l.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- h.s.Serve(ctx, l) }()
	var once sync.Once
	h.stop = func() {
		once.Do(func() {
			cancel()
			select {
			case err := <-served:
				if err != nil {
					t.Errorf("Serve: %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Errorf("Serve did not return after its context ended")
			}
			up.Close()
		})
	}
	t.Cleanup(h.stop)
	return h
}

// dial opens a client connection to the proxy.
func (h *harness) dial() *net.TCPConn {
	h.t.Helper()
	c, err := net.Dial("tcp", h.addr)
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(20 * time.Second))
	return c.(*net.TCPConn)
}

// connect sends a CONNECT for host:443 and the extra bytes, and reads the
// answer's header block.
func (h *harness) connect(host string, extra []byte) (*net.TCPConn, *bufio.Reader, string) {
	h.t.Helper()
	c := h.dial()
	req := "CONNECT " + host + ":443 HTTP/1.1\r\nHost: " + host + ":443\r\n\r\n"
	if _, err := c.Write(append([]byte(req), extra...)); err != nil {
		h.t.Fatal(err)
	}
	r := bufio.NewReader(c)
	return c, r, readAnswer(h.t, r)
}

// takeUpstream answers the next connection the upstream accepted.
func (h *harness) takeUpstream() net.Conn {
	h.t.Helper()
	select {
	case c := <-h.upstream:
		h.t.Cleanup(func() { c.Close() })
		c.SetDeadline(time.Now().Add(20 * time.Second))
		return c
	case <-time.After(5 * time.Second):
		h.t.Fatal("the upstream accepted no connection")
		return nil
	}
}

// readAnswer reads an answer's header block.
func readAnswer(t *testing.T, r *bufio.Reader) string {
	t.Helper()
	var b strings.Builder
	for !strings.HasSuffix(b.String(), "\r\n\r\n") {
		c, err := r.ReadByte()
		if err != nil {
			t.Fatalf("reading the answer after %q: %v", b.String(), err)
		}
		b.WriteByte(c)
	}
	return b.String()
}

func ok200() string {
	return "HTTP/1.1 200 Connection established\r\nAtaniq-Egress: " + signature + "\r\n\r\n"
}

func refusal(code int, reason string) string {
	return "HTTP/1.1 " + strconv.Itoa(code) + " " + reason + "\r\nAtaniq-Egress: " + signature + "\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
}

// expectClosed checks that r ends with no more bytes.
func expectClosed(t *testing.T, r io.Reader) {
	t.Helper()
	b, err := io.ReadAll(r)
	if len(b) != 0 {
		t.Fatalf("read %q after the end", b)
	}
	if err != nil && !errors.Is(err, net.ErrClosed) && !strings.Contains(err.Error(), "reset") {
		t.Fatalf("the connection did not end: %v", err)
	}
}

// helloSpec describes a ClientHello the tests build by hand.
type helloSpec struct {
	names    []string // server_name entries; none omits the extension
	nameType byte
	ech      bool
	extra    []byte // the data of one more extension, type 0x7a7a
}

// helloBody is the handshake message of spec.
func helloBody(spec helloSpec) []byte {
	var exts []byte
	addExt := func(typ uint16, data []byte) {
		exts = binary.BigEndian.AppendUint16(exts, typ)
		exts = binary.BigEndian.AppendUint16(exts, uint16(len(data)))
		exts = append(exts, data...)
	}
	if len(spec.names) > 0 {
		var list []byte
		for _, n := range spec.names {
			list = append(list, spec.nameType)
			list = binary.BigEndian.AppendUint16(list, uint16(len(n)))
			list = append(list, n...)
		}
		addExt(extServerName, append(binary.BigEndian.AppendUint16(nil, uint16(len(list))), list...))
	}
	// supported_versions: TLS 1.3
	addExt(0x002b, []byte{2, 3, 4})
	if spec.ech {
		addExt(extEncryptedHello, []byte{0, 0, 1, 0, 1, 7, 0, 0, 0, 0})
	}
	if spec.extra != nil {
		addExt(0x7a7a, spec.extra)
	}
	var m []byte
	m = append(m, 3, 3)
	m = append(m, make([]byte, 32)...)
	m = append(m, 32)
	m = append(m, make([]byte, 32)...)
	m = append(m, 0, 2, 0x13, 0x01)
	m = append(m, 1, 0)
	m = binary.BigEndian.AppendUint16(m, uint16(len(exts)))
	m = append(m, exts...)
	body := []byte{handshakeClientHello, byte(len(m) >> 16), byte(len(m) >> 8), byte(len(m))}
	return append(body, m...)
}

// record wraps a handshake body in a TLS record.
func record(body []byte) []byte {
	r := []byte{recordHandshake, 3, 1}
	r = binary.BigEndian.AppendUint16(r, uint16(len(body)))
	return append(r, body...)
}

func helloFor(name string) []byte {
	return record(helloBody(helloSpec{names: []string{name}}))
}
