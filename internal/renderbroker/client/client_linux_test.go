package client

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/peeradmit"
	"ataniq/internal/peercred"
	"ataniq/internal/renderbroker/ipc"
	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbstate"
)

// The tests serve package ipc's server on temporary sockets with a fake
// broker and a fake key store: the operator socket admits the test's process
// through a peercred fake naming root, the gate socket through peeradmit's
// fake. The server's hello carries the test process's own credentials, so
// the broker's account is the test's user. Nothing reaches a real broker,
// systemd or root.

type deadlineFailure struct {
	net.Conn
	closed bool
}

func (*deadlineFailure) SetDeadline(time.Time) error { return io.ErrClosedPipe }
func (c *deadlineFailure) Close() error              { c.closed = true; return nil }

func TestInitialDeadlineFailure(t *testing.T) {
	c, err := New(Config{Path: "unused", Socket: ipc.Operator})
	if err != nil {
		t.Fatal(err)
	}
	body, err := ipc.EncodeRequest(ipc.Request{Kind: ipc.KindEnterKey, Label: "sample", Key: ipc.Secret("fixture")}, ipc.Operator)
	if err != nil {
		t.Fatal(err)
	}
	conn := new(deadlineFailure)
	dial := func(context.Context, string, string) (net.Conn, error) { return conn, nil }
	_, err = c.exchange(t.Context(), body, time.Now().Add(time.Minute), dial)
	if !errors.Is(err, io.ErrClosedPipe) || !conn.closed || !bytes.Equal(body, make([]byte, len(body))) {
		t.Errorf("deadline failure: err=%v closed=%t cleared=%t", err, conn.closed, bytes.Equal(body, make([]byte, len(body))))
	}
}

// call is one operation the fake broker ran, with the bytes it was given.
type call struct {
	op       string
	record   []byte
	deferred bool
}

// fakeBroker records each call and answers what answer makes of it.
type fakeBroker struct {
	mu     sync.Mutex
	calls  []call
	answer func(op string, record []byte) rbstate.Answer
}

func okAnswer(kind string) rbstate.Answer {
	return rbstate.Answer{Kind: kind, Receipts: []json.RawMessage{}, Returned: []int64{}}
}

func (f *fakeBroker) do(op string, record []byte, deferred bool) rbstate.Answer {
	f.mu.Lock()
	f.calls = append(f.calls, call{op, bytes.Clone(record), deferred})
	answer := f.answer
	f.mu.Unlock()
	if answer == nil {
		return okAnswer("ack")
	}
	return answer(op, record)
}

func (f *fakeBroker) got() []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *fakeBroker) Launch(r []byte, d bool) rbstate.Answer { return f.do("Launch", r, d) }
func (f *fakeBroker) Execute(e, a string) rbstate.Answer     { return f.do("Execute", nil, false) }
func (f *fakeBroker) Status(r []byte, d bool) rbstate.Answer { return f.do("Status", r, d) }
func (f *fakeBroker) Complete(h string) rbstate.Answer       { return f.do("Complete", nil, false) }
func (f *fakeBroker) Receipts(r []byte) rbstate.Answer       { return f.do("Receipts", r, false) }
func (f *fakeBroker) Output(r []byte) rbstate.Answer         { return f.do("Output", r, false) }
func (f *fakeBroker) Stop(r []byte) rbstate.Answer           { return f.do("Stop", r, false) }
func (f *fakeBroker) Register(r []byte) rbstate.Answer       { return f.do("Register", r, false) }
func (f *fakeBroker) Reconcile(r []byte) rbstate.Answer      { return f.do("Reconcile", r, false) }
func (f *fakeBroker) JobLookup(r []byte) rbstate.Answer      { return f.do("JobLookup", r, false) }
func (f *fakeBroker) Release(r []byte) rbstate.Answer        { return f.do("Release", r, false) }
func (f *fakeBroker) Qualify(r []byte) rbstate.Answer        { return f.do("Qualify", r, false) }
func (f *fakeBroker) Operator(c []byte) rbstate.Answer       { return f.do("Operator", c, false) }
func (f *fakeBroker) Import(string, [][]byte) rbstate.Answer { return f.do("Import", nil, false) }

// fakeKeys is a key store that keeps the keys it is given, or fails with err.
type fakeKeys struct {
	mu   sync.Mutex
	keys map[string]string
	err  error
}

func (k *fakeKeys) Enter(label string, key []byte) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.err != nil {
		return k.err
	}
	if k.keys == nil {
		k.keys = map[string]string{}
	}
	k.keys[label] = string(key)
	return nil
}

const (
	gateUID   = 4242
	gateGroup = "/qargi.slice/qargi-gate.service"
	project   = "alpha"
	role      = "gate"
)

// socketDir is a private folder with a short path, so that a socket in it
// fits an address.
func socketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "rbcl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// serverConfig serves b: the operator socket admits the test's process as
// root, the gate socket admits it as the gate peer of project and role.
func serverConfig(b ipc.Broker, keys ipc.KeyStore) ipc.Config {
	return ipc.Config{Broker: b, Keys: keys,
		GatePeers: []ipc.GatePeer{{Project: project, Role: role, UID: gateUID, Cgroup: gateGroup}},
		Peer:      &peercred.Fake{Cred: peercred.Cred{UID: 0, PID: 1}},
		Evidence:  peeradmit.NewFake(gateUID, 77, 2, gateGroup)}
}

// serve starts a server of cfg for socket on a temporary path and returns
// the path. It is stopped at the end of the test.
func serve(t *testing.T, cfg ipc.Config, socket ipc.Socket) string {
	t.Helper()
	srv, err := ipc.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(socketDir(t), "s.sock")
	l, err := ipc.Listen(path, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, l, socket) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
	return path
}

func self() uint32 { return uint32(os.Geteuid()) }

func newClient(t *testing.T, path string, socket ipc.Socket) *Client {
	t.Helper()
	cfg := Config{Path: path, Socket: socket, BrokerUID: self(), Timeout: 10 * time.Second}
	if socket == ipc.Gate {
		cfg.Project, cfg.Role = project, role
	}
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestNewRefuses(t *testing.T) {
	for name, cfg := range map[string]Config{
		"no path":           {Socket: ipc.Operator},
		"no socket":         {Path: "/x"},
		"gate without role": {Path: "/x", Socket: ipc.Gate, Project: project},
		"gate bad project":  {Path: "/x", Socket: ipc.Gate, Project: "Alpha", Role: role},
		"operator binding":  {Path: "/x", Socket: ipc.Operator, Project: project, Role: role},
		"negative timeout":  {Path: "/x", Socket: ipc.Operator, Timeout: -time.Second},
		"tiny reply":        {Path: "/x", Socket: ipc.Operator, MaxReply: 10},
		"huge reply":        {Path: "/x", Socket: ipc.Operator, MaxReply: MaxReply + 1},
	} {
		if _, err := New(cfg); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// Every record reaches the broker byte for byte, whatever its white space,
// and an answer of the operation's success kind is returned; another kind is
// a *Refusal with its code.
func TestRecordsPassUnchanged(t *testing.T) {
	record := []byte("{ \"format\" :\"render-release/1\",\n\t\"x\":\"a\\u0031\" }\n")
	for _, tc := range []struct {
		kind ipc.Kind
		op   string
		ok   string
	}{
		{ipc.KindRegister, "Register", "ack"},
		{ipc.KindReconcile, "Reconcile", "receipt"},
		{ipc.KindReconcile, "Reconcile", "stored"},
		{ipc.KindRelease, "Release", "receipt"},
		{ipc.KindRelease, "Release", "stored"},
		{ipc.KindQualify, "Qualify", "qualified"},
		{ipc.KindOperator, "Operator", "ok"},
	} {
		fake := &fakeBroker{answer: func(string, []byte) rbstate.Answer { return okAnswer(tc.ok) }}
		c := newClient(t, serve(t, serverConfig(fake, nil), ipc.Operator), ipc.Operator)
		a, err := c.SendRecord(t.Context(), tc.kind, record)
		if err != nil || a.Kind != tc.ok {
			t.Fatalf("%s: answer %q, %v", tc.kind, a.Kind, err)
		}
		if got := fake.got(); len(got) != 1 || got[0].op != tc.op || !bytes.Equal(got[0].record, record) {
			t.Fatalf("%s: the broker got %+v", tc.kind, got)
		}
	}

	code := rbrecord.Code("OWNER_SIGNATURE")
	fake := &fakeBroker{answer: func(string, []byte) rbstate.Answer { return rbstate.Refuse(code) }}
	c := newClient(t, serve(t, serverConfig(fake, nil), ipc.Operator), ipc.Operator)
	_, err := c.SendRecord(t.Context(), ipc.KindRegister, record)
	var r *Refusal
	if !errors.As(err, &r) || r.IPC || r.Kind != "error" || r.Code != "OWNER_SIGNATURE" || err.Error() != "refused: OWNER_SIGNATURE" {
		t.Fatalf("refusal %#v (%v)", r, err)
	}

	// A registration conflict answers its stop receipt: not done.
	stop := rbrecord.Code("REGISTRATION_CONFLICT")
	fake.answer = func(string, []byte) rbstate.Answer { a := okAnswer("receipt"); a.Code = &stop; return a }
	if _, err := c.SendRecord(t.Context(), ipc.KindRegister, record); !errors.As(err, &r) || r.Kind != "receipt" || r.Code != "REGISTRATION_CONFLICT" {
		t.Fatalf("conflict: %v", err)
	}

	// The gate socket does not serve an operator change: nothing is sent.
	gate := &fakeBroker{}
	g := newClient(t, serve(t, serverConfig(gate, nil), ipc.Gate), ipc.Gate)
	if _, err := g.SendRecord(t.Context(), ipc.KindOperator, record); err == nil || !strings.Contains(err.Error(), "does not serve") {
		t.Fatalf("operator on the gate: %v", err)
	}
	if _, err := c.SendRecord(t.Context(), ipc.KindLaunch, record); err == nil {
		t.Fatal("a launch passed through as an owner record")
	}
	if n := len(gate.got()); n != 0 {
		t.Fatalf("the gate's broker ran %d operations", n)
	}
}

// A code or a kind that is not of its form is not reported.
func TestRefusalShowsOnlyCodes(t *testing.T) {
	planted := rbrecord.Code("https://planted.example/x?k=sk-planted")
	fake := &fakeBroker{answer: func(string, []byte) rbstate.Answer {
		a := rbstate.Refuse(planted)
		a.Kind = "error https://planted.example"
		return a
	}}
	c := newClient(t, serve(t, serverConfig(fake, nil), ipc.Operator), ipc.Operator)
	_, err := c.SendRecord(t.Context(), ipc.KindRelease, []byte("{}"))
	var r *Refusal
	if !errors.As(err, &r) || r.Code != "" || r.Kind != "" || strings.Contains(err.Error(), "planted") {
		t.Fatalf("refusal %#v: %v", r, err)
	}
	for _, s := range []string{"OWNER_KEY", "IPC_NOT_HERE", "KEY_NO_STORE", "IPC_REPLY_TOO_LARGE", "OWNER_RELEASED",
		"PROVIDER_REJECTED_BILLING_UNKNOWN"} {
		if ShownCode(s) != s {
			t.Errorf("code %s not shown", s)
		}
	}
	// The second-model review: any text of a code's shape was shown, so a
	// server could put a word of its choosing in front of the owner. Only
	// the codes of the specification and the server's own are shown.
	for _, s := range []string{"", "AB", "owner_key", "OWNER KEY", "OWNER_KEY\n", strings.Repeat("A", 41), "UNRECOGNIZED",
		"NOT_IMPLEMENTED", "SAMPLE_VALUE", "OWNER_KEYS"} {
		if ShownCode(s) != "" {
			t.Errorf("code %q shown", s)
		}
	}
	for _, s := range []string{"qualified", "ack", "admitted", "pending", "polling", "receipt", "stored", "history",
		"output", "lookup", "error", "recovered", "ok", "restored"} {
		if ShownKind(s) != s {
			t.Errorf("kind %s not shown", s)
		}
	}
	for _, s := range []string{"", "unrecognized", "crash", "hello", "sample_value", "Receipt", "receipt ", "answer"} {
		if ShownKind(s) != "" {
			t.Errorf("kind %q shown", s)
		}
	}
}

// The hello must name the socket meant and come from the broker's account.
func TestHelloChecks(t *testing.T) {
	path := serve(t, serverConfig(&fakeBroker{}, nil), ipc.Operator)
	c, err := New(Config{Path: path, Socket: ipc.Operator, BrokerUID: self() + 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.SendRecord(t.Context(), ipc.KindRegister, []byte("{}")); !errors.Is(err, ErrNotBroker) {
		t.Fatalf("another account's hello: %v", err)
	}
	gate := &fakeBroker{}
	gatePath := serve(t, serverConfig(gate, nil), ipc.Gate)
	op := newClient(t, gatePath, ipc.Operator)
	if _, err := op.SendRecord(t.Context(), ipc.KindRegister, []byte("{}")); !errors.Is(err, ErrNotBroker) {
		t.Fatalf("the gate's hello for the operator socket: %v", err)
	}
	if n := len(gate.got()); n != 0 {
		t.Fatalf("a request after a wrong hello ran %d operations", n)
	}
}

// A socket that does not admit the process closes before its hello.
func TestNotAdmitted(t *testing.T) {
	fake := &fakeBroker{}
	cfg := serverConfig(fake, nil)
	cfg.Peer = &peercred.Fake{Cred: peercred.Cred{UID: 1000, PID: 1}}
	c := newClient(t, serve(t, cfg, ipc.Operator), ipc.Operator)
	if _, err := c.SendRecord(t.Context(), ipc.KindRegister, []byte("{}")); !errors.Is(err, ErrNotAdmitted) {
		t.Fatalf("not root: %v", err)
	}
	cfg = serverConfig(fake, nil)
	cfg.Evidence = peeradmit.NewFake(gateUID, 77, 2, "/other.slice/other.service")
	g := newClient(t, serve(t, cfg, ipc.Gate), ipc.Gate)
	if _, err := g.Receipts(t.Context(), []byte("{}")); !errors.Is(err, ErrNotAdmitted) {
		t.Fatalf("not a gate peer: %v", err)
	}
	if n := len(fake.got()); n != 0 {
		t.Fatalf("%d operations ran", n)
	}
}

// A request over the limit is refused before a byte is sent; a reply over
// the limit is refused.
func TestBounds(t *testing.T) {
	fake := &fakeBroker{answer: func(string, []byte) rbstate.Answer {
		a := okAnswer("ack")
		a.Ack = json.RawMessage(`{"x":"` + strings.Repeat("a", 1000) + `"}`)
		return a
	}}
	path := serve(t, serverConfig(fake, nil), ipc.Operator)
	c := newClient(t, path, ipc.Operator)
	if _, err := c.SendRecord(t.Context(), ipc.KindRegister, make([]byte, MaxRequest)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("a large request: %v", err)
	}
	if n := len(fake.got()); n != 0 {
		t.Fatalf("a large request ran %d operations", n)
	}
	small, err := New(Config{Path: path, Socket: ipc.Operator, BrokerUID: self(), MaxReply: 256})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := small.SendRecord(t.Context(), ipc.KindRegister, []byte("{}")); !errors.Is(err, ErrReply) {
		t.Fatalf("a large reply: %v", err)
	}
	if _, err := c.SendRecord(t.Context(), ipc.KindRegister, []byte("{}")); err != nil {
		t.Fatalf("the same reply under the default limit: %v", err)
	}
}

// silentServer accepts connections and writes nothing until the test ends.
func silentServer(t *testing.T) string {
	t.Helper()
	path := filepath.Join(socketDir(t), "s.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	var conns []net.Conn
	var mu sync.Mutex
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		l.Close()
		mu.Lock()
		for _, c := range conns {
			c.Close()
		}
		mu.Unlock()
	})
	return path
}

// A server that never greets ends the exchange at the deadline or when the
// context ends.
func TestDeadlines(t *testing.T) {
	path := silentServer(t)
	c, err := New(Config{Path: path, Socket: ipc.Operator, BrokerUID: self(), Timeout: 200 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := c.SendRecord(t.Context(), ipc.KindRegister, []byte("{}")); err == nil || !strings.Contains(err.Error(), "time limit") {
		t.Fatalf("no hello: %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("the deadline took %v", d)
	}
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(100*time.Millisecond, cancel)
	long := newClient(t, path, ipc.Operator)
	if _, err := long.SendRecord(ctx, ipc.KindRegister, []byte("{}")); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
}

// The second-model review: the reply's first byte started a new wait of the
// whole remaining time, so a server that sent one byte just before the limit
// had the exchange run to nearly twice it. The reply is now read by the
// exchange's one deadline: a reply whose first byte comes in time and whose
// rest comes after the limit is refused at the limit.
func TestReplyByOneDeadline(t *testing.T) {
	const limit = time.Second
	path := filepath.Join(socketDir(t), "s.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	reply, err := ipc.EncodeAnswer(okAnswer("ack"))
	if err != nil {
		t.Fatal(err)
	}
	var framed bytes.Buffer
	if err := ipc.WriteFrame(&framed, reply, len(reply)); err != nil {
		t.Fatal(err)
	}
	hello, err := helloFrame(ipc.Operator)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	served := make(chan struct{})
	go func() {
		defer close(served)
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		if _, err := conn.Write(hello); err != nil {
			return
		}
		var head [headerLen]byte
		if _, err := io.ReadFull(conn, head[:]); err != nil {
			return
		}
		if _, err := io.ReadFull(conn, make([]byte, binary.BigEndian.Uint32(head[:]))); err != nil {
			return
		}
		time.Sleep(time.Until(start.Add(600 * time.Millisecond)))
		conn.Write(framed.Bytes()[:1])
		time.Sleep(time.Until(start.Add(1300 * time.Millisecond)))
		conn.Write(framed.Bytes()[1:])
	}()
	c, err := New(Config{Path: path, Socket: ipc.Operator, BrokerUID: self(), Timeout: limit})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.SendRecord(t.Context(), ipc.KindRegister, []byte("{}"))
	took := time.Since(start)
	if err == nil || !strings.Contains(err.Error(), "time limit") {
		t.Fatalf("a reply whose rest came after the limit: %v", err)
	}
	if took >= 1300*time.Millisecond {
		t.Fatalf("the exchange took %v, past its limit of %v", took, limit)
	}
	<-served
}

// A key reaches the key store; refusals come back as codes; no error holds
// the key.
func TestEnterKey(t *testing.T) {
	const key = "sk-planted-" + "Zq81Lr0Xw2Kd93Hs7Pq4Vn6Ty5"
	keys := &fakeKeys{}
	path := serve(t, serverConfig(&fakeBroker{}, keys), ipc.Operator)
	c := newClient(t, path, ipc.Operator)
	buf := []byte(key)
	if err := c.EnterKey(t.Context(), "image-prepaid", buf); err != nil {
		t.Fatal(err)
	}
	if keys.keys["image-prepaid"] != key || string(buf) != key {
		t.Fatalf("the store holds %v", keys.keys)
	}
	var r *Refusal
	for _, tc := range []struct {
		label, key, code string
	}{
		{"Not-A-Label", key, ipc.RefusedKeyLabel},
		{"image-prepaid", key + " x", ipc.RefusedKeyInvalid},
	} {
		err := c.EnterKey(t.Context(), tc.label, []byte(tc.key))
		if !errors.As(err, &r) || !r.IPC || r.Code != tc.code || strings.Contains(err.Error(), key) {
			t.Errorf("%s: %v", tc.code, err)
		}
	}
	keys.err = fmt.Errorf("disk full while writing %s", key)
	if err := c.EnterKey(t.Context(), "image-prepaid", []byte(key)); !errors.As(err, &r) || r.Code != ipc.RefusedKeyStore || strings.Contains(err.Error(), key) {
		t.Fatalf("store failure: %v", err)
	}
	none := newClient(t, serve(t, serverConfig(&fakeBroker{}, nil), ipc.Operator), ipc.Operator)
	if err := none.EnterKey(t.Context(), "image-prepaid", []byte(key)); !errors.As(err, &r) || r.Code != ipc.RefusedKeyNoStore {
		t.Fatalf("no store: %v", err)
	}
	gate := newClient(t, serve(t, serverConfig(&fakeBroker{}, keys), ipc.Gate), ipc.Gate)
	if err := gate.EnterKey(t.Context(), "image-prepaid", []byte(key)); err == nil || strings.Contains(err.Error(), key) {
		t.Fatalf("on the gate: %v", err)
	}
}

// pageRecord is a render-receipts/1 request from sequence from. The fake
// broker reads its from_sequence; nothing signs it.
func pageRecord(from int64) []byte {
	return fmt.Appendf(nil, `{"format":"render-receipts/1","envelope":{"id":"renv-a"},"from_sequence":%d}`, from)
}

// receipt is a stand-in receipt naming its sequence.
func receipt(sequence int64) json.RawMessage {
	return fmt.Appendf(nil, `{"format":"render-receipt/1","sequence":%d}`, sequence)
}

// pages answers render-receipts/1 requests over a ledger of n receipts in
// pages of size, as the broker does, through change for a test's damage.
func pages(n, size int64, change func(from int64, a *rbstate.Answer)) func(string, []byte) rbstate.Answer {
	return func(op string, record []byte) rbstate.Answer {
		obj, err := rbjson.Parse(record)
		if op != "Receipts" || err != nil {
			return rbstate.Refuse(rbrecord.Malformed)
		}
		from := obj["from_sequence"].(int64)
		a := okAnswer("history")
		state := "open"
		a.EnvelopeState = &state
		a.History = []json.RawMessage{}
		for s := from; s <= n && s < from+size; s++ {
			a.Returned = append(a.Returned, s)
			a.History = append(a.History, receipt(s))
		}
		if last := from + int64(len(a.Returned)); last <= n {
			a.NextSequence = &last
		}
		if change != nil {
			change(from, &a)
		}
		return a
	}
}

func TestLedger(t *testing.T) {
	fake := &fakeBroker{answer: pages(250, 100, nil)}
	c := newClient(t, serve(t, serverConfig(fake, nil), ipc.Gate), ipc.Gate)
	var asked []int64
	sign := func(from int64) ([]byte, error) { asked = append(asked, from); return pageRecord(from), nil }
	l, err := c.Ledger(t.Context(), 1, sign)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(asked, []int64{1, 101, 201}) || len(l.Receipts) != 250 || l.EnvelopeState == nil || *l.EnvelopeState != "open" {
		t.Fatalf("asked %v, %d receipts", asked, len(l.Receipts))
	}
	for i, r := range l.Receipts {
		if !bytes.Equal(r, receipt(int64(i+1))) {
			t.Fatalf("receipt %d is %s", i+1, r)
		}
	}
	for _, got := range fake.got() {
		if got.op != "Receipts" {
			t.Fatalf("the broker ran %s", got.op)
		}
	}

	// From the middle, and an empty ledger.
	if l, err := c.Ledger(t.Context(), 150, sign); err != nil || len(l.Receipts) != 101 {
		t.Fatalf("from 150: %d, %v", len(l.Receipts), err)
	}
	empty := newClient(t, serve(t, serverConfig(&fakeBroker{answer: pages(0, 100, nil)}, nil), ipc.Gate), ipc.Gate)
	if l, err := empty.Ledger(t.Context(), 1, sign); err != nil || len(l.Receipts) != 0 {
		t.Fatalf("empty: %d, %v", len(l.Receipts), err)
	}
	if _, err := c.Ledger(t.Context(), 0, sign); !errors.Is(err, ErrLedger) {
		t.Fatalf("from 0: %v", err)
	}

	// The signer's error comes back with the pages read so far.
	stopAt := errors.New("no more requests")
	l, err = c.Ledger(t.Context(), 1, func(from int64) ([]byte, error) {
		if from > 1 {
			return nil, stopAt
		}
		return pageRecord(from), nil
	})
	if !errors.Is(err, stopAt) || len(l.Receipts) != 100 {
		t.Fatalf("signer error: %d, %v", len(l.Receipts), err)
	}

	for name, change := range map[string]func(int64, *rbstate.Answer){
		"gap":            func(from int64, a *rbstate.Answer) { a.Returned[1]++ },
		"wrong start":    func(from int64, a *rbstate.Answer) { a.Returned[0]-- },
		"missing record": func(from int64, a *rbstate.Answer) { a.History = a.History[1:] },
		"next skips": func(from int64, a *rbstate.Answer) {
			if a.NextSequence != nil {
				n := *a.NextSequence + 1
				a.NextSequence = &n
			}
		},
		"next on an empty page": func(from int64, a *rbstate.Answer) {
			a.Returned, a.History = []int64{}, []json.RawMessage{}
			n := from
			a.NextSequence = &n
		},
		// The second-model review: the returned list was checked, the
		// receipts in its places were not.
		"receipts swapped": func(from int64, a *rbstate.Answer) { a.History[0], a.History[1] = a.History[1], a.History[0] },
		"another receipt":  func(from int64, a *rbstate.Answer) { a.History[2] = receipt(from + 50) },
		"no sequence":      func(from int64, a *rbstate.Answer) { a.History[0] = json.RawMessage(`{"format":"render-receipt/1"}`) },
		"not a receipt":    func(from int64, a *rbstate.Answer) { a.History[0] = json.RawMessage(`[1]`) },
	} {
		bad := newClient(t, serve(t, serverConfig(&fakeBroker{answer: pages(250, 100, change)}, nil), ipc.Gate), ipc.Gate)
		if _, err := bad.Ledger(t.Context(), 1, sign); !errors.Is(err, ErrLedger) {
			t.Errorf("%s: %v", name, err)
		}
	}

	refused := newClient(t, serve(t, serverConfig(&fakeBroker{answer: func(string, []byte) rbstate.Answer {
		return rbstate.Refuse(rbrecord.StoreStale)
	}}, nil), ipc.Gate), ipc.Gate)
	var r *Refusal
	if _, err := refused.Ledger(t.Context(), 1, sign); !errors.As(err, &r) || r.Code != "STORE_STALE" {
		t.Fatalf("refused: %v", err)
	}
}

// A ledger longer than MaxLedger is refused, not collected without end.
func TestLedgerBounded(t *testing.T) {
	c := newClient(t, serve(t, serverConfig(&fakeBroker{answer: pages(MaxLedger+500, 4096, nil)}, nil), ipc.Gate), ipc.Gate)
	if _, err := c.Ledger(t.Context(), 1, func(from int64) ([]byte, error) { return pageRecord(from), nil }); !errors.Is(err, ErrLedger) {
		t.Fatalf("a long ledger: %v", err)
	}
}

func TestStatus(t *testing.T) {
	record := []byte(`{"format":"render-status/1"}`)
	fake := &fakeBroker{answer: func(string, []byte) rbstate.Answer { return okAnswer("pending") }}
	c := newClient(t, serve(t, serverConfig(fake, nil), ipc.Gate), ipc.Gate)
	if a, err := c.Status(t.Context(), record, true); err != nil || a.Kind != "pending" {
		t.Fatalf("status: %q, %v", a.Kind, err)
	}
	if got := fake.got(); len(got) != 1 || got[0].op != "Status" || !got[0].deferred || !bytes.Equal(got[0].record, record) {
		t.Fatalf("the broker got %+v", got)
	}
	fake.answer = func(string, []byte) rbstate.Answer { return rbstate.Refuse(rbrecord.BadSignature) }
	var r *Refusal
	if _, err := c.Status(t.Context(), record, false); !errors.As(err, &r) || r.Code != "BAD_SIGNATURE" {
		t.Fatalf("refused status: %v", err)
	}
}

func TestLookup(t *testing.T) {
	jobRef := "sha256:" + strings.Repeat("ab", 32)
	good := `{"attempt_id":"a-1","audit_sequence":7,"envelope_sha256":"sha256:00","job_id":"j","job_ref":"` + jobRef +
		`","key_label":"image-prepaid","recorded":true,"terms":{"declared_on":"2026-01-02","plan_tier":"prepaid-credits","source":"owner-declared","url":"https://terms.example/t"},"vendor":"Image Vendor"}`
	lookup := good
	fake := &fakeBroker{answer: func(string, []byte) rbstate.Answer {
		a := okAnswer("lookup")
		a.Lookup = json.RawMessage(lookup)
		return a
	}}
	c := newClient(t, serve(t, serverConfig(fake, nil), ipc.Operator), ipc.Operator)
	j, a, err := c.Lookup(t.Context(), []byte("{}"))
	if err != nil || a.Kind != "lookup" || j.AuditSequence != 7 || j.Vendor != "Image Vendor" || j.KeyLabel != "image-prepaid" || !j.Recorded {
		t.Fatalf("lookup %+v, %v", j, err)
	}
	if j.JobID == nil || ShownJobID(*j.JobID) != "j" {
		t.Fatalf("the lookup's job id is %v", j.JobID)
	}
	if j.JobRef == nil || *j.JobRef != jobRef || j.AttemptID != "a-1" || j.EnvelopeSHA256 != "sha256:00" ||
		j.Terms.PlanTier != "prepaid-credits" || j.Terms.Source != "owner-declared" || j.Terms.DeclaredOn != "2026-01-02" ||
		j.Terms.URL != "https://terms.example/t" {
		t.Fatalf("lookup %+v", j)
	}
	unrecorded := strings.Replace(strings.Replace(good, `"job_id":"j"`, `"job_id":null`, 1), `"job_ref":"`+jobRef+`"`,
		`"job_ref":null`, 1)
	if j, err := DecodeJobAnswer([]byte(unrecorded)); err != nil || j.JobID != nil || j.JobRef != nil {
		t.Fatalf("a lookup with no job: %+v, %v", j, err)
	}
	terms := good[strings.Index(good, `"terms":{`):strings.Index(good, `,"vendor"`)]
	for name, bad := range map[string]string{
		"extra member":   strings.Replace(good, `"vendor"`, `"url":"x","vendor"`, 1),
		"missing member": strings.Replace(good, `"recorded":true,`, ``, 1),
		"wrong type":     strings.Replace(good, `"audit_sequence":7`, `"audit_sequence":"7"`, 1),
		"not json":       `{"attempt_id":`,
		// The second-model review: the members of the terms were not
		// checked, and names matched in any case.
		"null terms":           strings.Replace(good, terms, `"terms":null`, 1),
		"terms not an object":  strings.Replace(good, terms, `"terms":"x"`, 1),
		"mis-cased terms":      strings.Replace(good, `"plan_tier"`, `"PLAN_TIER"`, 1),
		"extra terms member":   strings.Replace(good, `"source":`, `"note":"x","source":`, 1),
		"missing terms member": strings.Replace(good, `"source":"owner-declared",`, ``, 1),
		"terms member type":    strings.Replace(good, `"declared_on":"2026-01-02"`, `"declared_on":20260102`, 1),
		"mis-cased member":     strings.Replace(good, `"vendor"`, `"Vendor"`, 1),
		"null vendor":          strings.Replace(good, `"vendor":"Image Vendor"`, `"vendor":null`, 1),
		"job id not a string":  strings.Replace(good, `"job_id":"j"`, `"job_id":7`, 1),
		"recorded not boolean": strings.Replace(good, `"recorded":true`, `"recorded":"true"`, 1),
	} {
		lookup = bad
		if _, _, err := c.Lookup(t.Context(), []byte("{}")); !errors.Is(err, ErrReply) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// ShownJobID passes a plain job id as it is and answers "" for one that is not
// plain: empty, over 256 bytes, with a space, a control byte or a byte outside
// ASCII, or holding a URL.
func TestShownJobID(t *testing.T) {
	for _, id := range []string{"j", "3f2a9c1e-7b4d-4e8a-9f6c-2d1b0a9e8c7f", "a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6", "img_01.J-8/x=+:7",
		"~!", strings.Repeat("a", 256)} {
		if got := ShownJobID(id); got != id {
			t.Errorf("%q shown as %q", id, got)
		}
	}
	for _, id := range []string{"", strings.Repeat("a", 257), "a b", " a", "a ", "a\tb", "a\nb", "a\rb", "a\x00b", "a\x1bb", "a\x7fb",
		"j\u00fc", "\u00fc", "https://host.example/job/1", "job-http://host.example", "x://"} {
		if got := ShownJobID(id); got != "" {
			t.Errorf("%q shown as %q", id, got)
		}
	}
}

// ReadRecordFile reads a record file's exact bytes, and refuses one that is
// not a regular file of 1 to MaxRecordFile bytes. No error holds the path:
// the value given in a file's place may be a pasted signed URL.
func TestReadRecordFile(t *testing.T) {
	const pasted = "redaction.invalid"
	dir := filepath.Join(t.TempDir(), "https:", pasted, "sig=sample")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(name string, data []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	exact := []byte(" {\"a\" : 1}\r\n\n")
	if got, err := ReadRecordFile(write("r.json", exact)); err != nil || !bytes.Equal(got, exact) {
		t.Fatalf("exact bytes: %q, %v", got, err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(filepath.Join(dir, "r.json"), link); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{
		"link": link, "fifo": fifo, "folder": dir, "empty": write("empty", nil), "missing": filepath.Join(dir, "none"),
		"a URL": "https://" + pasted + "/missing",
	} {
		_, err := ReadRecordFile(path)
		if err == nil {
			t.Errorf("%s: read", name)
		} else if strings.Contains(err.Error(), pasted) {
			t.Errorf("%s: the error holds the path: %v", name, err)
		}
	}
	if _, err := ReadRecordFile(write("big", make([]byte, MaxRecordFile+1))); !errors.Is(err, ErrTooLarge) ||
		strings.Contains(err.Error(), pasted) {
		t.Fatalf("big: %v", err)
	}
	if got, err := ReadRecordFile(write("max", make([]byte, MaxRecordFile))); err != nil || len(got) != MaxRecordFile {
		t.Fatalf("the largest: %d, %v", len(got), err)
	}
}
