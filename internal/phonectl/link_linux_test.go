package phonectl

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/agentegress/ownsocket"
)

const patience = 20 * time.Second

// fakeService notes its calls.
type fakeService struct {
	mu    sync.Mutex
	calls []string
	err   error
	hold  chan struct{} // TestNotice waits for it, if it is set
}

func (f *fakeService) did(call string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
	return f.err
}

func (f *fakeService) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	calls := f.calls
	f.calls = nil
	return calls
}

var (
	testState = State{
		Version: "1.2.3", Origin: good.Origin, Notices: true, Open: 3,
		Phones: []Phone{{ID: "00112233445566ff", Paired: time.Date(2030, 5, 6, 7, 8, 9, 0, time.UTC)}},
	}
	testPairing = Pairing{Words: "one two three four five six seven eight", ID: "0123456789abcdef"}
)

func (f *fakeService) State() (State, error)         { return testState, f.did("state") }
func (f *fakeService) StartPairing() (string, error) { return "ABCDEFGHJKMNPQRSTVWX", f.did("start") }
func (f *fakeService) Pairing() Pairing              { f.did("pairing"); return testPairing }
func (f *fakeService) Confirm(id string) error       { return f.did("confirm " + id) }
func (f *fakeService) Reject()                       { f.did("reject") }
func (f *fakeService) Forget(id string) error        { return f.did("forget " + id) }
func (f *fakeService) TestNotice(ctx context.Context) (Test, error) {
	err := f.did("test")
	if f.hold != nil {
		select {
		case <-f.hold:
		case <-ctx.Done():
		}
	}
	return Test{Phones: 2, Taken: 1}, err
}

func start(t *testing.T, folder string, f *fakeService, tune ...func(*Server)) (stop func()) {
	t.Helper()
	s, err := Listen(folder, f)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range tune {
		change(s)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- s.Serve(ctx) }()
	stop = sync.OnceFunc(func() {
		cancel()
		select {
		case err := <-served:
			if err != nil {
				t.Errorf("Serve: %v", err)
			}
		case <-time.After(patience):
			t.Error("Serve did not end with its context")
		}
	})
	t.Cleanup(stop)
	return stop
}

func TestCalls(t *testing.T) {
	folder, f := made(t).Control, &fakeService{}
	c := NewClient(folder)
	if _, err := c.State(t.Context()); !errors.Is(err, ErrNotRunning) {
		t.Errorf("without a service: %v", err)
	}
	stop := start(t, folder, f)
	all := map[string]func() (any, error){
		"state":     func() (any, error) { return c.State(t.Context()) },
		"start":     func() (any, error) { return c.StartPairing(t.Context()) },
		"pairing":   func() (any, error) { return c.Pairing(t.Context()) },
		"confirm x": func() (any, error) { return nil, c.Confirm(t.Context(), "x") },
		"reject":    func() (any, error) { return nil, c.Reject(t.Context()) },
		"forget y":  func() (any, error) { return nil, c.Forget(t.Context(), "y") },
		"test":      func() (any, error) { return c.TestNotice(t.Context()) },
	}
	want := map[string]any{"state": testState, "start": "ABCDEFGHJKMNPQRSTVWX", "pairing": testPairing, "test": Test{2, 1}}
	for call, do := range all {
		got, err := do()
		if err != nil || !reflect.DeepEqual(got, want[call]) {
			t.Errorf("%s: %+v, %v", call, got, err)
		}
		if calls := f.take(); !reflect.DeepEqual(calls, []string{call}) {
			t.Errorf("%s: the service did %q", call, calls)
		}
	}

	f.err = errors.New("the list is full")
	for call, do := range all {
		_, err := do()
		var no Refusal
		if fails := call != "pairing" && call != "reject"; fails != (errors.As(err, &no) && no == "the list is full") {
			t.Errorf("%s with an error: %v", call, err)
		}
	}
	// A long text with a letter cut in two and one that is no UTF-8.
	f.err = errors.New(strings.Repeat("\u00e9", maxError) + "\xff")
	if _, err := c.State(t.Context()); err == nil || len(err.Error()) > maxError+10 {
		t.Errorf("a long error: %v", err)
	}
	f.err = nil
	f.take()

	if c.Confirm(t.Context(), "") == nil || c.Forget(t.Context(), "") == nil {
		t.Error("a call without its id was taken")
	}
	if calls := f.take(); calls != nil {
		t.Errorf("the service did %q", calls)
	}

	stop()
	if _, err := c.State(t.Context()); !errors.Is(err, ErrNotRunning) {
		t.Errorf("after the end: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(folder, SocketName)); !os.IsNotExist(err) {
		t.Errorf("the socket after the end: %v", err)
	}
}

func part(s string) string {
	return string(binary.BigEndian.AppendUint32(nil, uint32(len(s)))) + s
}

// What breaks the format gets no answer, and the service does nothing.
func TestBadRequests(t *testing.T) {
	folder, f := made(t).Control, &fakeService{}
	start(t, folder, f)
	for name, message := range map[string]string{
		"nothing":             "",
		"half a greeting":     greeting[:5],
		"another greeting":    "ataniq-phone-control/2\n" + part(`{"call":"start-pairing"}`),
		"a question":          "ataniq-ask/1\n" + part("notes") + part("{}"),
		"HTTP":                "POST /pair HTTP/1.1\r\nHost: localhost\r\n\r\n",
		"no request":          greeting,
		"an empty request":    greeting + part(""),
		"a length too large":  greeting + "\xff\xff\xff\xff",
		"a request too large": greeting + part(`{"call":"`+strings.Repeat("a", maxRequest)+`"}`),
		"half a request":      greeting + part(`{"call":"start-pairing"}`)[:12],
		"no JSON":             greeting + part("start-pairing"),
		"an unknown member":   greeting + part(`{"call":"start-pairing","more":1}`),
		"a double member":     greeting + part(`{"call":"state","call":"start-pairing"}`),
		"another case":        greeting + part(`{"CALL":"start-pairing"}`),
		"a blank":             greeting + part(`{"call": "start-pairing"}`),
		"two requests":        greeting + part(`{"call":"start-pairing"}`) + part(`{"call":"start-pairing"}`),
	} {
		c, err := ownsocket.Dial(t.Context(), folder, SocketName)
		if err != nil {
			t.Fatal(err)
		}
		c.SetDeadline(time.Now().Add(patience))
		io.WriteString(c, message)
		c.CloseWrite()
		// A reset is no answer either.
		if b, err := io.ReadAll(c); len(b) != 0 || errors.Is(err, os.ErrDeadlineExceeded) {
			t.Errorf("%s: answered %q, %v", name, b, err)
		}
		c.Close()
	}
	if calls := f.take(); calls != nil {
		t.Errorf("the service did %q", calls)
	}
	// There is no call for a question, whatever its name.
	c := NewClient(folder)
	for _, call := range []string{"answer", "questions", "allow", "State", ""} {
		_, err := c.call(t.Context(), request{Call: call})
		if no := Refusal(errCall.Error()); err != no {
			t.Errorf("the call %q: %v", call, err)
		}
	}
	if calls := f.take(); calls != nil {
		t.Errorf("the service did %q", calls)
	}
}

// Another user can be at neither end.
func TestOtherUsers(t *testing.T) {
	folder, f := made(t).Control, &fakeService{}
	other := func(net.Conn) (uint32, error) { return uint32(os.Geteuid()) + 1, nil }
	unknown := func(net.Conn) (uint32, error) { return uint32(os.Geteuid()), errors.New("no answer") }
	for _, peer := range []func(net.Conn) (uint32, error){other, unknown} {
		stop := start(t, folder, f, func(s *Server) { s.peer = peer })
		if code, err := NewClient(folder).StartPairing(t.Context()); err == nil || code != "" {
			t.Errorf("another user at the client's end got %q, %v", code, err)
		}
		stop()
		stop = start(t, folder, f)
		if err := (&Client{folder, peer}).Confirm(t.Context(), "x"); err == nil {
			t.Error("the client spoke to another user")
		}
		stop()
	}
	if calls := f.take(); calls != nil {
		t.Errorf("the service did %q", calls)
	}
}

func TestUnsafeSocketPlaces(t *testing.T) {
	folder := made(t).Control
	if err := os.Chmod(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if s, err := Listen(folder, &fakeService{}); err == nil {
		s.Close()
		t.Error("the server took a folder that others can open")
	}
	if err := os.Chmod(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	start(t, folder, &fakeService{})
	if info, err := os.Lstat(filepath.Join(folder, SocketName)); err != nil || info.Mode() != os.ModeSocket|0o600 {
		t.Errorf("the socket: %v, %v", info, err)
	}
	if _, err := Listen(folder, &fakeService{}); !errors.Is(err, unix.EWOULDBLOCK) {
		t.Errorf("a second server: %v", err)
	}
	if err := os.Chmod(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := NewClient(folder).State(t.Context()); err == nil || errors.Is(err, ErrNotRunning) {
		t.Errorf("the client took a folder that others can open: %v", err)
	}
}

// A client that sends nothing is cut off.
func TestSlowClient(t *testing.T) {
	folder := made(t).Control
	start(t, folder, &fakeService{}, func(s *Server) { s.transferTime = 20 * time.Millisecond })
	c, err := ownsocket.Dial(t.Context(), folder, SocketName)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(patience))
	if _, err := c.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("the connection is still open: %v", err)
	}
}

// Neither a call that hangs nor many connections keep the service from its end,
// and a client waits no longer than its user.
func TestHangingCalls(t *testing.T) {
	folder, f := made(t).Control, &fakeService{hold: make(chan struct{})}
	stop := start(t, folder, f)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := NewClient(folder).TestNotice(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a call that was given up: %v", err)
	}
	for range 3 * maxConns {
		c, err := ownsocket.Dial(t.Context(), folder, SocketName)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
	}
	before := time.Now()
	stop()
	if took := time.Since(before); took > transferTime/2 {
		t.Errorf("the end took %s", took)
	}
}

// A server that is not ours cannot make the client take a wrong answer.
func TestBadAnswers(t *testing.T) {
	for name, message := range map[string]string{
		"nothing":           "",
		"too large":         "\x7f\xff\xff\xff",
		"no JSON":           part("yes"),
		"an unknown member": part(`{"more":1}`),
		"no state":          part(`{}`),
		"more than one":     part(`{"state":{"version":"","origin":"","phones":null,"notices":false,"open":0}}`) + "x",
	} {
		folder := made(t).Control
		s, err := ownsocket.Listen(folder, SocketName)
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			c, err := s.Accept()
			if err != nil {
				return
			}
			defer c.Close()
			io.ReadAll(c)
			io.WriteString(c, message)
		}()
		if st, err := NewClient(folder).State(t.Context()); err == nil {
			t.Errorf("%s: %+v", name, st)
		}
		s.Close()
	}
}
