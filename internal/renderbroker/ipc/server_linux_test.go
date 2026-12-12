package ipc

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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"ataniq/internal/peeradmit"
	"ataniq/internal/peercred"
	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbstate"
)

// call is one operation the fake broker was asked to run, with the exact
// bytes it was given.
type call struct {
	op                string
	record            []byte
	deferred          bool
	envelope, attempt string
	handle            string
	receipts          [][]byte
}

// fakeBroker records every call and answers answer. With block set, each
// call waits for it after it has said so on entered.
type fakeBroker struct {
	mu      sync.Mutex
	calls   []call
	answer  rbstate.Answer
	entered chan struct{}
	block   chan struct{}
}

func newFake() *fakeBroker {
	return &fakeBroker{answer: rbstate.Answer{Kind: "ack", Receipts: []json.RawMessage{}, Returned: []int64{}}}
}

func (f *fakeBroker) do(c call) rbstate.Answer {
	c.record = bytes.Clone(c.record)
	f.mu.Lock()
	f.calls = append(f.calls, c)
	a := f.answer
	f.mu.Unlock()
	if f.entered != nil {
		f.entered <- struct{}{}
	}
	if f.block != nil {
		<-f.block
	}
	return a
}

func (f *fakeBroker) got() []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *fakeBroker) Launch(r []byte, d bool) rbstate.Answer {
	return f.do(call{op: "Launch", record: r, deferred: d})
}
func (f *fakeBroker) Execute(e, a string) rbstate.Answer {
	return f.do(call{op: "Execute", envelope: e, attempt: a})
}
func (f *fakeBroker) Status(r []byte, d bool) rbstate.Answer {
	return f.do(call{op: "Status", record: r, deferred: d})
}
func (f *fakeBroker) Complete(h string) rbstate.Answer { return f.do(call{op: "Complete", handle: h}) }
func (f *fakeBroker) Receipts(r []byte) rbstate.Answer { return f.do(call{op: "Receipts", record: r}) }
func (f *fakeBroker) Output(r []byte) rbstate.Answer   { return f.do(call{op: "Output", record: r}) }
func (f *fakeBroker) Stop(r []byte) rbstate.Answer     { return f.do(call{op: "Stop", record: r}) }
func (f *fakeBroker) Register(r []byte) rbstate.Answer { return f.do(call{op: "Register", record: r}) }
func (f *fakeBroker) Reconcile(r []byte) rbstate.Answer {
	return f.do(call{op: "Reconcile", record: r})
}
func (f *fakeBroker) JobLookup(r []byte) rbstate.Answer {
	return f.do(call{op: "JobLookup", record: r})
}
func (f *fakeBroker) Release(r []byte) rbstate.Answer { return f.do(call{op: "Release", record: r}) }
func (f *fakeBroker) Import(e string, rs [][]byte) rbstate.Answer {
	return f.do(call{op: "Import", envelope: e, receipts: rs})
}
func (f *fakeBroker) Qualify(r []byte) rbstate.Answer  { return f.do(call{op: "Qualify", record: r}) }
func (f *fakeBroker) Operator(c []byte) rbstate.Answer { return f.do(call{op: "Operator", record: c}) }

const (
	gateUID   = 4242
	gateGroup = "/qargi.slice/qargi-gate.service"
)

func gatePeer() GatePeer {
	return GatePeer{Project: "alpha", Role: "gate", UID: gateUID, Cgroup: gateGroup}
}

// gateCred is the credentials of an admitted gate peer.
func gateCred() peercred.Cred { return peercred.Cred{UID: gateUID, PID: 77, Cgroup: gateGroup} }

// socketDir is a private folder with a short path, so that a socket in it
// fits an address.
func socketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "rbipc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// serve starts a server of cfg on a temporary socket and returns its path.
// The server is stopped and waited for at the end of the test.
func serve(t *testing.T, cfg Config, socket Socket) string {
	t.Helper()
	srv, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(socketDir(t), "s.sock")
	l, err := Listen(path, 0o660)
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

// gateConfig serves b to the one peer of cred: the operator socket reads it
// through a peercred fake, the gate socket's admission walk through the
// evidence of a live process of cred's user with two threads, both in cred's
// cgroup; a cgroup error is the error of reading the leader's cgroup.
func gateConfig(b Broker, cred peercred.Cred) Config {
	return Config{Broker: b, GatePeers: []GatePeer{gatePeer()}, Peer: &peercred.Fake{Cred: cred}, Evidence: evidence(cred)}
}

func evidence(cred peercred.Cred) *peeradmit.Fake {
	f := peeradmit.NewFake(cred.UID, cred.PID, 2, cred.Cgroup)
	if cred.CgroupErr != nil {
		f.TaskErrs = map[string]error{strconv.Itoa(cred.PID): cred.CgroupErr}
	}
	return f
}

func dial(t *testing.T, path string) net.Conn {
	t.Helper()
	c, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(10 * time.Second))
	return c
}

func readReply(t *testing.T, c net.Conn) Reply {
	t.Helper()
	body, err := readFrame(c, defaultMaxReply, nil)
	if err != nil {
		t.Fatalf("reading a frame: %v", err)
	}
	r, err := DecodeReply(body)
	if err != nil {
		t.Fatalf("decoding %s: %v", body, err)
	}
	return r
}

// hello reads the hello and checks that it names socket.
func hello(t *testing.T, c net.Conn, socket Socket) {
	t.Helper()
	if r := readReply(t, c); !r.Hello || r.Socket != socket.String() {
		t.Fatalf("first frame = %+v, want the %s hello", r, socket)
	}
}

// offer writes a request to a server that may already have closed the
// connection: a refused peer's write may meet a broken pipe.
func offer(c net.Conn, body []byte) { _ = WriteFrame(c, body, len(body)) }

func send(t *testing.T, c net.Conn, body []byte) {
	t.Helper()
	if err := WriteFrame(c, body, len(body)); err != nil {
		t.Fatal(err)
	}
}

// exchange sends one request body on a new connection and returns the reply.
func exchange(t *testing.T, path string, socket Socket, body []byte) Reply {
	t.Helper()
	c := dial(t, path)
	hello(t, c, socket)
	send(t, c, body)
	return readReply(t, c)
}

func encode(t *testing.T, r Request, socket Socket) []byte {
	t.Helper()
	body, err := EncodeRequest(r, socket)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// closedSilently checks that the server closes c with nothing written.
func closedSilently(t *testing.T, c net.Conn) {
	t.Helper()
	got, err := io.ReadAll(c)
	// A server that closes with a request unread makes Linux report a reset
	// once the data written before it has been read.
	if err != nil && !errors.Is(err, syscall.ECONNRESET) {
		t.Fatalf("read: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("the server wrote %q to a refused peer", got)
	}
}

func refusedWith(t *testing.T, r Reply, code string) {
	t.Helper()
	if !r.Refused || r.Code != code {
		t.Fatalf("reply = %+v, want refused %s", r, code)
	}
}

// A non-canonical record, with white space, members out of order and an
// escape a canonical encoding would not write, reaches the broker byte for
// byte, and every record of the answer reaches the client byte for byte.
func TestRecordBytesPreserved(t *testing.T) {
	record := []byte("{ \"format\" :\"render-launch/1\",\n\t\"attempt_id\":\"a\\u0031\" }\n")
	fake := newFake()
	seq := int64(7)
	code := rbrecord.Code("ATTEMPT_REPLAY")
	state := "open"
	handle := "i1-op2"
	fake.answer = rbstate.Answer{
		Kind: "receipt", Code: &code, EnvelopeState: &state, Handle: &handle,
		Ack:      json.RawMessage("{ \"z\":1,\"a\":2 }"),
		Receipts: []json.RawMessage{json.RawMessage("{\"b\" : 1}"), json.RawMessage("[\"\\u2028\"]")},
		Returned: []int64{1, 3}, NextSequence: &seq,
		History: []json.RawMessage{json.RawMessage(" {} ")},
		Output:  json.RawMessage("{\"body_b64\":\"AAEC\",  \"slot\":\"s\"}"),
		Lookup:  json.RawMessage("{\"job_id\":null}"),
		Err:     errors.New("internal: never sent"),
	}
	var logged []string
	var mu sync.Mutex
	cfg := gateConfig(fake, gateCred())
	cfg.Log = func(format string, a ...any) {
		mu.Lock()
		logged = append(logged, format)
		mu.Unlock()
	}
	path := serve(t, cfg, Gate)
	r := exchange(t, path, Gate, encode(t, Request{Kind: KindLaunch, Project: "alpha", Role: "gate", Record: record, Defer: true}, Gate))
	calls := fake.got()
	if len(calls) != 1 || calls[0].op != "Launch" || !bytes.Equal(calls[0].record, record) || !calls[0].deferred {
		t.Fatalf("calls = %+v, want one Launch with the exact record, deferred", calls)
	}
	want := fake.answer
	want.Err = nil
	if r.Refused || r.Hello {
		t.Fatalf("reply = %+v", r)
	}
	got, _ := json.Marshal(r.Answer)
	wantJSON, _ := json.Marshal(want)
	if !bytes.Equal(got, wantJSON) {
		t.Fatalf("answer\n got %s\nwant %s", got, wantJSON)
	}
	for i := range want.Receipts {
		if !bytes.Equal(r.Answer.Receipts[i], want.Receipts[i]) {
			t.Fatalf("receipt %d = %q, want %q", i, r.Answer.Receipts[i], want.Receipts[i])
		}
	}
	for _, pair := range [][2][]byte{{r.Answer.Ack, want.Ack}, {r.Answer.Output, want.Output}, {r.Answer.Lookup, want.Lookup},
		{r.Answer.History[0], want.History[0]}} {
		if !bytes.Equal(pair[0], pair[1]) {
			t.Fatalf("got %q, want %q", pair[0], pair[1])
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.ContainsFunc(logged, func(s string) bool { return strings.Contains(s, "%v") }) {
		t.Fatalf("the answer's internal error was not logged: %q", logged)
	}
}

// Every kind reaches its own operation with its arguments, on each socket
// that serves it.
func TestEveryKindReachesItsOperation(t *testing.T) {
	rec := []byte(`{"x":1}`)
	receipts := [][]byte{[]byte(`{"r":1}`), []byte(` {"r":2} `)}
	cases := []struct {
		req  Request
		want call
	}{
		{Request{Kind: KindLaunch, Record: rec}, call{op: "Launch", record: rec}},
		{Request{Kind: KindExecute, EnvelopeID: "env-1", AttemptID: "att-1"}, call{op: "Execute", envelope: "env-1", attempt: "att-1"}},
		{Request{Kind: KindStatus, Record: rec, Defer: true}, call{op: "Status", record: rec, deferred: true}},
		{Request{Kind: KindComplete, Handle: "i3-op4"}, call{op: "Complete", handle: "i3-op4"}},
		{Request{Kind: KindReceipts, Record: rec}, call{op: "Receipts", record: rec}},
		{Request{Kind: KindOutput, Record: rec}, call{op: "Output", record: rec}},
		{Request{Kind: KindStop, Record: rec}, call{op: "Stop", record: rec}},
		{Request{Kind: KindRegister, Record: rec}, call{op: "Register", record: rec}},
		{Request{Kind: KindReconcile, Record: rec}, call{op: "Reconcile", record: rec}},
		{Request{Kind: KindLookup, Record: rec}, call{op: "JobLookup", record: rec}},
		{Request{Kind: KindRelease, Record: rec}, call{op: "Release", record: rec}},
		{Request{Kind: KindImport, EnvelopeID: "env-1", Receipts: receipts}, call{op: "Import", envelope: "env-1", receipts: receipts}},
		{Request{Kind: KindQualify, Record: rec}, call{op: "Qualify", record: rec}},
		{Request{Kind: KindOperator, Record: rec}, call{op: "Operator", record: rec}},
	}
	// enter_key never reaches the broker (TestEnterKey).
	if len(cases) != len(kindSpecs)-1 {
		t.Fatalf("%d cases for %d kinds", len(cases), len(kindSpecs))
	}
	for _, socket := range []Socket{Gate, Operator} {
		fake := newFake()
		cred := gateCred()
		if socket == Operator {
			cred = peercred.Cred{UID: 0, PID: 1}
		}
		path := serve(t, gateConfig(fake, cred), socket)
		served := 0
		for _, tc := range cases {
			if !tc.req.Kind.Served(socket) {
				continue
			}
			served++
			req := tc.req
			if socket == Gate {
				req.Project, req.Role = "alpha", "gate"
			}
			r := exchange(t, path, socket, encode(t, req, socket))
			if r.Refused || r.Answer.Kind != "ack" {
				t.Fatalf("%s %s: reply %+v", socket, req.Kind, r)
			}
			calls := fake.got()
			got := calls[len(calls)-1]
			if got.op != tc.want.op || !bytes.Equal(got.record, tc.want.record) || got.deferred != tc.want.deferred ||
				got.envelope != tc.want.envelope || got.attempt != tc.want.attempt || got.handle != tc.want.handle ||
				!slices.EqualFunc(got.receipts, tc.want.receipts, bytes.Equal) {
				t.Fatalf("%s %s: call %+v, want %+v", socket, req.Kind, got, tc.want)
			}
		}
		if len(fake.got()) != served || served == 0 {
			t.Fatalf("%s: %d calls for %d served kinds", socket, len(fake.got()), served)
		}
	}
}

type keyFrameConn struct {
	net.Conn
	body []byte
}

func (c *keyFrameConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if len(p) > headerLen {
		c.body = p
	}
	return n, err
}

type frameCheckingStore struct {
	conn    *keyFrameConn
	cleared bool
	key     []byte
}

func (s *frameCheckingStore) Enter(_ string, key []byte) error {
	s.cleared = len(s.conn.body) > 0 && bytes.Equal(s.conn.body, make([]byte, len(s.conn.body)))
	s.key = key
	return nil
}

func TestCompleteKeyFrameClearedBeforeStorage(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	c := &keyFrameConn{Conn: server}
	store := &frameCheckingStore{conn: c}
	cfg := operatorConfig(store, &logLines{})
	cfg.Greet = func(c net.Conn, p []byte) error { _, err := c.Write(p); return err }
	srv, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); srv.ServeConn(t.Context(), c, Operator) }()
	hello(t, client, Operator)
	send(t, client, encode(t, Request{Kind: KindEnterKey, Label: "sample", Key: Secret(plantedKey)}, Operator))
	reply := readReply(t, client)
	<-done
	if reply.Answer.Kind != AnswerKeyEntered || !store.cleared || len(store.key) != len(plantedKey) || !bytes.Equal(store.key, make([]byte, len(store.key))) {
		t.Fatalf("reply %s, received frame cleared before store %v", reply.Answer.Kind, store.cleared)
	}
}

// A peer whose user is no gate peer's, root included, is closed with nothing
// written, before a byte is read.
func TestGateRefusesWrongUID(t *testing.T) {
	for _, uid := range []uint32{gateUID + 1, 0} {
		fake := newFake()
		cred := gateCred()
		cred.UID = uid
		path := serve(t, gateConfig(fake, cred), Gate)
		c := dial(t, path)
		offer(c, encode(t, Request{Kind: KindStop, Project: "alpha", Role: "gate", Record: []byte("{}")}, Gate))
		closedSilently(t, c)
		if n := len(fake.got()); n != 0 {
			t.Fatalf("uid %d: the broker was called %d times", uid, n)
		}
	}
}

// The peer's cgroup must be the gate peer's unit, or below it only when the
// gate peer says so; a cgroup that cannot be read refuses the peer.
func TestGateCgroupRule(t *testing.T) {
	below := gatePeer()
	below.Below = true
	cases := []struct {
		name  string
		peer  GatePeer
		group string
		err   error
		admit bool
	}{
		{"exact", gatePeer(), gateGroup, nil, true},
		{"exact refuses below", gatePeer(), gateGroup + "/sub", nil, false},
		{"below admits below", below, gateGroup + "/sub", nil, true},
		{"below refuses control byte", below, gateGroup + "/sub\x1b", nil, false},
		{"below admits exact", below, gateGroup, nil, true},
		{"prefix is not below", below, gateGroup + "x", nil, false},
		{"other unit", gatePeer(), "/qargi.slice/other.service", nil, false},
		{"unclean", below, gateGroup + "/../other.service", nil, false},
		{"gone", gatePeer(), gateGroup, peercred.ErrGone, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFake()
			cred := gateCred()
			cred.Cgroup, cred.CgroupErr = tc.group, tc.err
			cfg := gateConfig(fake, cred)
			cfg.GatePeers = []GatePeer{tc.peer}
			path := serve(t, cfg, Gate)
			c := dial(t, path)
			if !tc.admit {
				closedSilently(t, c)
				return
			}
			hello(t, c, Gate)
			send(t, c, encode(t, Request{Kind: KindStop, Project: "alpha", Role: "gate", Record: []byte("{}")}, Gate))
			if r := readReply(t, c); r.Refused {
				t.Fatalf("reply = %+v", r)
			}
		})
	}
}

// A peer whose credentials cannot be read is closed with nothing written.
func TestPeerUnreadable(t *testing.T) {
	for _, socket := range []Socket{Gate, Operator} {
		fake := newFake()
		cfg := gateConfig(fake, gateCred())
		cfg.Peer = &peercred.Fake{Err: peercred.ErrNoPidfd}
		ev := evidence(gateCred())
		ev.CredErr = peercred.ErrNoPidfd
		cfg.Evidence = ev
		c := dial(t, serve(t, cfg, socket))
		closedSilently(t, c)
	}
}

// The gate's admission walk refuses a process of the gate peer's user in the
// gate peer's group whose leader is dead or a zombie, one of whose threads
// is outside the group, which has too many threads or whose process is gone
// by the end of the walk; it is closed with nothing written, the broker
// is not called, and the walk's pidfd is closed.
func TestGateAdmissionWalk(t *testing.T) {
	below := gatePeer()
	below.Below = true
	pid := strconv.Itoa(gateCred().PID)
	worker := strconv.Itoa(gateCred().PID + 1)
	cases := []struct {
		name  string
		peer  GatePeer
		set   func(*peeradmit.Fake)
		admit bool
	}{
		{"admitted", gatePeer(), func(*peeradmit.Fake) {}, true},
		{"thread outside the unit", gatePeer(), func(f *peeradmit.Fake) {
			f.TaskGroups = map[string]string{worker: "/qargi.slice/other.service"}
		}, false},
		{"thread below the exact unit", gatePeer(), func(f *peeradmit.Fake) {
			f.TaskGroups = map[string]string{worker: gateGroup + "/sub"}
		}, false},
		{"thread below, below allowed", below, func(f *peeradmit.Fake) {
			f.TaskGroups = map[string]string{worker: gateGroup + "/sub"}
		}, true},
		{"thread outside, below allowed", below, func(f *peeradmit.Fake) {
			f.TaskGroups = map[string]string{worker: "/qargi.slice/other.service"}
		}, false},
		{"leader outside the unit", gatePeer(), func(f *peeradmit.Fake) {
			f.TaskGroups = map[string]string{pid: "/qargi.slice/other.service"}
		}, false},
		{"zombie leader", gatePeer(), func(f *peeradmit.Fake) { f.ProcStat = pid + " (gate) Z 1" }, false},
		{"dead leader", gatePeer(), func(f *peeradmit.Fake) { f.ProcStat = pid + " (gate) X 1" }, false},
		{"process gone", gatePeer(), func(f *peeradmit.Fake) { f.Dead = true }, false},
		{"too many threads", gatePeer(), func(f *peeradmit.Fake) {
			f.ProcStatus = "Threads:\t" + strconv.Itoa(peeradmit.MaxThreads+1) + "\n"
		}, false},
		{"threads grew past the limit", gatePeer(), func(f *peeradmit.Fake) {
			for i := range peeradmit.MaxThreads {
				f.Tasks = append(f.Tasks, strconv.Itoa(gateCred().PID+2+i))
			}
			f.ProcStatus = "Threads:\t2\n"
		}, false},
		{"leader task missing", gatePeer(), func(f *peeradmit.Fake) { f.Tasks = []string{worker} }, false},
		{"pidfd of another process", gatePeer(), func(f *peeradmit.Fake) { f.Info = "Pid:\t9\n" }, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFake()
			cfg := gateConfig(fake, gateCred())
			cfg.GatePeers = []GatePeer{tc.peer}
			ev := evidence(gateCred())
			tc.set(ev)
			cfg.Evidence = ev
			var mu sync.Mutex
			var logged []string
			cfg.Log = func(format string, a ...any) {
				mu.Lock()
				logged = append(logged, fmt.Sprintf(format, a...))
				mu.Unlock()
			}
			path := serve(t, cfg, Gate)
			c := dial(t, path)
			if tc.admit {
				hello(t, c, Gate)
				send(t, c, encode(t, Request{Kind: KindStop, Project: "alpha", Role: "gate", Record: []byte("{}")}, Gate))
				if r := readReply(t, c); r.Refused {
					t.Fatalf("reply = %+v", r)
				}
			} else {
				offer(c, encode(t, Request{Kind: KindStop, Project: "alpha", Role: "gate", Record: []byte("{}")}, Gate))
				closedSilently(t, c)
				if n := len(fake.got()); n != 0 {
					t.Fatalf("the broker was called %d times", n)
				}
				mu.Lock()
				defer mu.Unlock()
				if !slices.ContainsFunc(logged, func(s string) bool { return strings.Contains(s, "peeradmit: peer refused") }) {
					t.Fatalf("no walk refusal was logged: %q", logged)
				}
			}
			if n := ev.Open(); n != 0 {
				t.Fatalf("%d pidfds of the walk left open", n)
			}
		})
	}
}

// Gate peers of one user and one group share one walk; a peer on another
// group of the same user is walked on its own rule.
func TestGateWalkPerRule(t *testing.T) {
	fake := newFake()
	cfg := gateConfig(fake, gateCred())
	second := gatePeer()
	second.Project = "beta"
	other := gatePeer()
	other.Project, other.Cgroup = "gamma", "/qargi.slice/other.service"
	cfg.GatePeers = append(cfg.GatePeers, second, other)
	walks := &countingEvidence{Fake: evidence(gateCred())}
	cfg.Evidence = walks
	path := serve(t, cfg, Gate)
	r := exchange(t, path, Gate, encode(t, Request{Kind: KindStop, Project: "beta", Role: "gate", Record: []byte("{}")}, Gate))
	if r.Refused {
		t.Fatalf("reply = %+v", r)
	}
	if n := walks.pidfds.Load(); n != 2 {
		t.Fatalf("%d walks, want 2: one per distinct rule", n)
	}
	refusedWith(t, exchange(t, path, Gate, encode(t, Request{Kind: KindStop, Project: "gamma", Role: "gate", Record: []byte("{}")}, Gate)), RefusedBinding)
}

type countingEvidence struct {
	*peeradmit.Fake
	pidfds atomic.Int64
}

func (e *countingEvidence) PIDFD(c net.Conn) (int, error) {
	e.pidfds.Add(1)
	return e.Fake.PIDFD(c)
}

// The operator socket admits root alone.
func TestOperatorRefusesNonRoot(t *testing.T) {
	fake := newFake()
	path := serve(t, gateConfig(fake, gateCred()), Operator)
	c := dial(t, path)
	offer(c, encode(t, Request{Kind: KindOperator, Record: []byte("{}")}, Operator))
	closedSilently(t, c)
	if n := len(fake.got()); n != 0 {
		t.Fatalf("the broker was called %d times", n)
	}
}

// An operator or qualify request on the gate socket is refused before the
// broker sees it, and so is a gate request on the operator socket.
func TestKindOnTheWrongSocket(t *testing.T) {
	notHere := func(kind Kind) []byte {
		obj := map[string]any{"format": Format, "kind": string(kind), "record": "e30=", "change": "e30=", "defer": false,
			"envelope_id": "e", "attempt_id": "a", "handle": "h"}
		body, err := canonical(obj)
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	fake := newFake()
	gate := serve(t, gateConfig(fake, gateCred()), Gate)
	operator := serve(t, gateConfig(fake, peercred.Cred{UID: 0}), Operator)
	for _, kind := range []Kind{KindOperator, KindQualify} {
		refusedWith(t, exchange(t, gate, Gate, notHere(kind)), RefusedNotHere)
		if _, err := EncodeRequest(Request{Kind: kind}, Gate); !errors.Is(err, ErrNotHere) {
			t.Fatalf("EncodeRequest(%s, gate) = %v", kind, err)
		}
	}
	for _, kind := range []Kind{KindLaunch, KindExecute, KindStatus, KindComplete, KindReceipts, KindOutput, KindStop} {
		refusedWith(t, exchange(t, operator, Operator, notHere(kind)), RefusedNotHere)
	}
	if n := len(fake.got()); n != 0 {
		t.Fatalf("the broker was called %d times", n)
	}
}

// A gate request must carry the project and role of a gate peer that
// admitted the connection.
func TestGateBinding(t *testing.T) {
	fake := newFake()
	cfg := gateConfig(fake, gateCred())
	other := gatePeer()
	other.Project = "beta"
	elsewhere := gatePeer()
	elsewhere.Project, elsewhere.Cgroup = "gamma", "/qargi.slice/other.service"
	someone := gatePeer()
	someone.Project, someone.UID = "delta", gateUID+1
	cfg.GatePeers = append(cfg.GatePeers, other, elsewhere, someone)
	path := serve(t, cfg, Gate)
	stop := func(project, role string) Reply {
		return exchange(t, path, Gate, encode(t, Request{Kind: KindStop, Project: project, Role: role, Record: []byte("{}")}, Gate))
	}
	for _, ok := range [][2]string{{"alpha", "gate"}, {"beta", "gate"}} {
		if r := stop(ok[0], ok[1]); r.Refused {
			t.Fatalf("%v: %+v", ok, r)
		}
	}
	for _, bad := range [][2]string{{"alpha", "lead"}, {"gamma", "gate"}, {"delta", "gate"}, {"omega", "gate"}} {
		refusedWith(t, stop(bad[0], bad[1]), RefusedBinding)
	}
	if n := len(fake.got()); n != 2 {
		t.Fatalf("the broker was called %d times, want 2", n)
	}
}

// A frame over the limit is refused after its four length bytes, before the
// server reads or allocates the body.
func TestOversizeFrame(t *testing.T) {
	fake := newFake()
	cfg := gateConfig(fake, gateCred())
	cfg.Limits.MaxRequest = 1024
	path := serve(t, cfg, Gate)
	c := dial(t, path)
	hello(t, c, Gate)
	var head [4]byte
	binary.BigEndian.PutUint32(head[:], 1025)
	if _, err := c.Write(head[:]); err != nil {
		t.Fatal(err)
	}
	refusedWith(t, readReply(t, c), RefusedTooLarge)
	if n := len(fake.got()); n != 0 {
		t.Fatalf("the broker was called %d times", n)
	}
	// At the limit it is served.
	req := encode(t, Request{Kind: KindStop, Project: "alpha", Role: "gate", Record: bytes.Repeat([]byte(" "), 600)}, Gate)
	if len(req) > 1024 {
		t.Fatalf("request of %d bytes", len(req))
	}
	if r := exchange(t, path, Gate, req); r.Refused {
		t.Fatalf("reply = %+v", r)
	}
}

// A reply that does not fit is refused; the operation has run.
func TestReplyTooLarge(t *testing.T) {
	fake := newFake()
	fake.answer.Output = json.RawMessage(strings.Repeat("x", 1000))
	cfg := gateConfig(fake, gateCred())
	cfg.Limits.MaxReply = 512
	path := serve(t, cfg, Gate)
	r := exchange(t, path, Gate, encode(t, Request{Kind: KindOutput, Project: "alpha", Role: "gate", Record: []byte("{}")}, Gate))
	refusedWith(t, r, RefusedReplyTooLarge)
}

// Frames and requests outside the closed schema are refused as malformed,
// and the broker never sees them.
func TestMalformedRequests(t *testing.T) {
	fake := newFake()
	path := serve(t, gateConfig(fake, gateCred()), Gate)
	good := encode(t, Request{Kind: KindStop, Project: "alpha", Role: "gate", Record: []byte("{}")}, Gate)
	cases := map[string][]byte{
		"white space":    append([]byte(" "), good...),
		"not canonical":  bytes.Replace(good, []byte(`{"format"`), []byte(`{"kind":"stop","format"`), 1),
		"not an object":  []byte(`[]`),
		"not json":       []byte(`{"format":`),
		"bad format":     bytes.Replace(good, []byte(Format), []byte("render-ipc/2"), 1),
		"unknown kind":   bytes.Replace(good, []byte(`"stop"`), []byte(`"stopx"`), 1),
		"unknown member": bytes.Replace(good, []byte(`"role":"gate"`), []byte(`"role":"gate","zz":1`), 1),
		"missing role":   bytes.Replace(good, []byte(`,"role":"gate"`), nil, 1),
		"bad project":    bytes.Replace(good, []byte(`"alpha"`), []byte(`"Alpha"`), 1),
		"bad base64":     bytes.Replace(good, []byte(`"e30="`), []byte(`"e30"`), 1),
		"empty record":   bytes.Replace(good, []byte(`"e30="`), []byte(`""`), 1),
		"record object":  bytes.Replace(good, []byte(`"e30="`), []byte(`{}`), 1),
	}
	for name, body := range cases {
		if bytes.Equal(body, good) {
			t.Fatalf("%s: the case did not change the request", name)
		}
		refusedWith(t, exchange(t, path, Gate, body), RefusedMalformed)
	}
	c := dial(t, path)
	hello(t, c, Gate)
	if _, err := c.Write([]byte{0, 0, 0, 0}); err != nil {
		t.Fatal(err)
	}
	refusedWith(t, readReply(t, c), RefusedMalformed)
	if n := len(fake.got()); n != 0 {
		t.Fatalf("the broker was called %d times", n)
	}
}

// A request that does not start within the idle limit, or does not complete
// within the started limit, ends the connection with nothing more written.
func TestReadDeadlines(t *testing.T) {
	fake := newFake()
	cfg := gateConfig(fake, gateCred())
	cfg.Limits.Idle, cfg.Limits.Started = 100*time.Millisecond, 100*time.Millisecond
	path := serve(t, cfg, Gate)
	for _, partial := range [][]byte{nil, {0, 0}, {0, 0, 0, 9, '{'}} {
		c := dial(t, path)
		hello(t, c, Gate)
		if partial != nil {
			if _, err := c.Write(partial); err != nil {
				t.Fatal(err)
			}
		}
		start := time.Now()
		closedSilently(t, c)
		if time.Since(start) > 5*time.Second {
			t.Fatal("the deadline did not end the connection")
		}
	}
	if n := len(fake.got()); n != 0 {
		t.Fatalf("the broker was called %d times", n)
	}
}

// Only the first request of a connection is read.
func TestOneRequestPerConnection(t *testing.T) {
	fake := newFake()
	path := serve(t, gateConfig(fake, gateCred()), Gate)
	c := dial(t, path)
	hello(t, c, Gate)
	req := encode(t, Request{Kind: KindStop, Project: "alpha", Role: "gate", Record: []byte("{}")}, Gate)
	var two bytes.Buffer
	for range 2 {
		if err := WriteFrame(&two, req, len(req)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.Write(two.Bytes()); err != nil {
		t.Fatal(err)
	}
	if r := readReply(t, c); r.Refused {
		t.Fatalf("reply = %+v", r)
	}
	// The server closed with the second request unread: the end of the
	// connection, or the reset Linux reports for unread data.
	if _, err := readFrame(c, defaultMaxReply, nil); !errors.Is(err, io.EOF) && !errors.Is(err, syscall.ECONNRESET) {
		t.Fatalf("after the reply: %v, want the end of the connection", err)
	}
	if n := len(fake.got()); n != 1 {
		t.Fatalf("the broker was called %d times, want 1", n)
	}
}

// Connections over the socket's limit are closed at once with nothing
// written, while the limit's connections are served.
func TestConnectionLimit(t *testing.T) {
	fake := newFake()
	fake.entered, fake.block = make(chan struct{}, 1), make(chan struct{})
	cfg := gateConfig(fake, gateCred())
	cfg.Limits.GateConns = 1
	path := serve(t, cfg, Gate)
	first := dial(t, path)
	hello(t, first, Gate)
	send(t, first, encode(t, Request{Kind: KindStop, Project: "alpha", Role: "gate", Record: []byte("{}")}, Gate))
	<-fake.entered
	second := dial(t, path)
	closedSilently(t, second)
	close(fake.block)
	if r := readReply(t, first); r.Refused {
		t.Fatalf("reply = %+v", r)
	}
}

// The server serves a real broker's answer: a broker whose domains cannot be
// read is down and answers BROKER_DOWN.
type brokenDomains struct{}

func (brokenDomains) LoadStore() ([]byte, error)                 { return nil, errors.New("no store") }
func (brokenDomains) SaveStore([]byte) error                     { return errors.New("no store") }
func (brokenDomains) LoadWitness() ([]byte, error)               { return nil, errors.New("no witness") }
func (brokenDomains) SaveWitness([]byte, rbstate.Evidence) error { return errors.New("no witness") }

func TestRealBrokerAnswer(t *testing.T) {
	b := rbstate.New(rbstate.Deps{Store: brokenDomains{}, Witness: brokenDomains{}})
	if !b.Down() {
		t.Fatal("the broker is not down")
	}
	path := serve(t, gateConfig(b, gateCred()), Gate)
	r := exchange(t, path, Gate, encode(t, Request{Kind: KindStop, Project: "alpha", Role: "gate", Record: []byte("{}")}, Gate))
	if r.Refused || r.Answer.Kind != "error" || r.Answer.Code == nil || *r.Answer.Code != rbrecord.BrokerDown {
		t.Fatalf("reply = %+v", r)
	}
}

// Serve ends with its context and returns nil.
func TestServeEndsWithContext(t *testing.T) {
	srv, err := New(gateConfig(newFake(), gateCred()))
	if err != nil {
		t.Fatal(err)
	}
	l, err := Listen(filepath.Join(socketDir(t), "s.sock"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, l, Operator) }()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not end")
	}
	if err := srv.Serve(context.Background(), l, Socket(9)); err == nil {
		t.Fatal("an unknown socket was served")
	}
}

func TestNewRefuses(t *testing.T) {
	peer := func(f func(*GatePeer)) []GatePeer {
		p := gatePeer()
		f(&p)
		return []GatePeer{p}
	}
	cases := map[string]Config{
		"no broker":      {},
		"root":           {Broker: newFake(), GatePeers: peer(func(p *GatePeer) { p.UID = 0 })},
		"own user":       {Broker: newFake(), GatePeers: peer(func(p *GatePeer) { p.UID = uint32(os.Geteuid()) })},
		"bad project":    {Broker: newFake(), GatePeers: peer(func(p *GatePeer) { p.Project = "Alpha" })},
		"no role":        {Broker: newFake(), GatePeers: peer(func(p *GatePeer) { p.Role = "" })},
		"root cgroup":    {Broker: newFake(), GatePeers: peer(func(p *GatePeer) { p.Cgroup = "/" })},
		"relative":       {Broker: newFake(), GatePeers: peer(func(p *GatePeer) { p.Cgroup = "qargi.slice" })},
		"unclean":        {Broker: newFake(), GatePeers: peer(func(p *GatePeer) { p.Cgroup = "/a/../b" })},
		"newline":        {Broker: newFake(), GatePeers: peer(func(p *GatePeer) { p.Cgroup = "/a\nb" })},
		"twice":          {Broker: newFake(), GatePeers: []GatePeer{gatePeer(), gatePeer()}},
		"negative":       {Broker: newFake(), Limits: Limits{GateConns: -1}},
		"negative time":  {Broker: newFake(), Limits: Limits{Idle: -time.Second}},
		"reply too tiny": {Broker: newFake(), Limits: Limits{MaxReply: 10}},
	}
	for name, cfg := range cases {
		if _, err := New(cfg); err == nil {
			t.Errorf("%s: New accepted the configuration", name)
		}
	}
	if _, err := New(Config{Broker: newFake(), GatePeers: []GatePeer{gatePeer()}}); err != nil {
		t.Fatal(err)
	}
}

type replyDomains struct {
	brokenDomains
	store, witness []byte
}

func (d replyDomains) LoadStore() ([]byte, error)   { return d.store, nil }
func (d replyDomains) LoadWitness() ([]byte, error) { return d.witness, nil }

type haltBeforeReply struct {
	net.Conn
	writes int
	halt   func()
}

func (c *haltBeforeReply) SetWriteDeadline(deadline time.Time) error {
	c.writes++
	if c.writes == 2 {
		c.halt()
	}
	return c.Conn.SetWriteDeadline(deadline)
}

func TestHaltFencesReplyAndKeyStore(t *testing.T) {
	store, witness, err := rbstate.NewDomains(rbstate.Config{InstalledPacks: map[string]string{}, KeyEntries: map[string]rbstate.KeyEntry{}})
	if err != nil {
		t.Fatal(err)
	}
	var d replyDomains
	if d.store, err = store.Encode(); err != nil {
		t.Fatal(err)
	}
	if d.witness, err = witness.Encode(); err != nil {
		t.Fatal(err)
	}
	key := keyRequest(t, map[string]any{"label": "sample", "key": "sample-value"})
	for _, tc := range []struct {
		name    string
		body    []byte
		wasDown bool
		writes  int
	}{
		{"malformed", []byte("!"), false, 0},
		{"operation", encode(t, Request{Kind: KindRegister, Record: []byte("{}")}, Operator), false, 0},
		{"halt before rotation", key, false, 0},
		{"key under halt", key, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := rbstate.New(rbstate.Deps{Store: d, Witness: d})
			if b.Down() {
				t.Fatal("test broker did not start")
			}
			if tc.wasDown {
				b.Crash()
			}
			keys := &keyStore{}
			cfg := operatorConfig(keys, &logLines{})
			cfg.Broker = b
			cfg.Greet = func(c net.Conn, p []byte) error { _, err := c.Write(p); return err }
			srv, err := New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			client, server := net.Pipe()
			defer client.Close()
			client.SetDeadline(time.Now().Add(5 * time.Second))
			go srv.ServeConn(t.Context(), &haltBeforeReply{Conn: server, halt: b.Crash}, Operator)
			hello(t, client, Operator)
			send(t, client, tc.body)
			reply := readReply(t, client)
			if reply.Answer.Code == nil || *reply.Answer.Code != rbrecord.BrokerDown || keys.count() != tc.writes {
				t.Fatalf("reply %v, key writes %d, want BROKER_DOWN and %d writes", reply, keys.count(), tc.writes)
			}
		})
	}
}

// Halt at the first opportunity after the key store commits. A second
// fence for the reply would now substitute BROKER_DOWN for success.
type haltAfterKeyWrite struct {
	*fakeBroker
	keys *keyStore
	down bool
}

func (b *haltAfterKeyWrite) WhileServing(f func()) bool {
	if b.down {
		return false
	}
	f()
	b.down = b.keys.count() > 0
	return true
}

func TestHaltAfterKeyWriteKeepsSuccess(t *testing.T) {
	keys := new(keyStore)
	b := &haltAfterKeyWrite{fakeBroker: newFake(), keys: keys}
	cfg := operatorConfig(keys, &logLines{})
	cfg.Broker = b
	srv, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	client.SetDeadline(time.Now().Add(5 * time.Second))
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.enterKey(server, Operator, Request{Kind: KindEnterKey, Label: "sample", Key: Secret("sample-value")})
	}()
	reply := readReply(t, client)
	<-done
	if !b.down || keys.count() != 1 || reply.Answer.Kind != AnswerKeyEntered || reply.Answer.Code != nil {
		t.Fatalf("down %v, key writes %d, answer %s, code %v", b.down, keys.count(), reply.Answer.Kind, reply.Answer.Code)
	}
}

type deadlineProbe struct {
	net.Conn
	failAt    int
	deadlines []time.Time
	writes    []int
}

func (c *deadlineProbe) SetWriteDeadline(d time.Time) error {
	c.deadlines = append(c.deadlines, d)
	if len(c.deadlines) == c.failAt {
		return io.ErrClosedPipe
	}
	return nil
}

func (c *deadlineProbe) Write(p []byte) (int, error) {
	c.writes = append(c.writes, len(p))
	return len(p), nil
}

type slowFirstRotation struct{ keyStore }

func (k *slowFirstRotation) Enter(label string, key []byte) error {
	if k.count() == 0 {
		time.Sleep(3 * time.Second)
	}
	return k.keyStore.Enter(label, key)
}

func TestUnacknowledgedRotationRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		keys := new(slowFirstRotation)
		srv, err := New(operatorConfig(keys, &logLines{}))
		if err != nil {
			t.Fatal(err)
		}
		for i := range 2 {
			client, server := net.Pipe()
			done := make(chan struct{})
			go func() {
				defer close(done)
				defer server.Close()
				srv.enterKey(server, Operator, Request{Kind: KindEnterKey, Label: "sample", Key: Secret("intended-fixture")})
			}()
			body, err := ReadFrameBy(client, 4096, time.Now().Add(5*time.Second))
			client.Close()
			<-done
			if keys.count() != i+1 {
				t.Fatalf("rotation %d did not commit", i+1)
			}
			if i == 0 {
				if !errors.Is(err, io.EOF) {
					t.Fatalf("slow rotation reply: %v", err)
				}
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			reply, err := DecodeReply(body)
			if err != nil || reply.Answer.Kind != AnswerKeyEntered {
				t.Fatalf("retry acknowledgement: %+v, %v", reply, err)
			}
		}
	})
}

func TestRotationWriteDeadlines(t *testing.T) {
	for _, tc := range []struct{ failAt, storeCalls, writes int }{{1, 0, 0}, {2, 1, 1}, {0, 1, 2}} {
		keys := new(keyStore)
		s, err := New(operatorConfig(keys, &logLines{}))
		if err != nil {
			t.Fatal(err)
		}
		c := &deadlineProbe{failAt: tc.failAt}
		s.enterKey(c, Operator, Request{Kind: KindEnterKey, Label: "sample", Key: Secret("fixture")})
		if len(c.deadlines) == 0 || time.Until(c.deadlines[0]) > 2*time.Second || c.deadlines[0].IsZero() {
			t.Errorf("prefix deadline %v", c.deadlines)
		}
		if keys.count() != tc.storeCalls || len(c.writes) != tc.writes || (len(c.writes) > 0 && c.writes[0] != 4) {
			t.Errorf("failed deadline %d: store calls %d, writes %v", tc.failAt, keys.count(), c.writes)
		}
	}
}
