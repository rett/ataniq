package asklink

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/agentegress/ownsocket"
	"ataniq/internal/localask"
)

const (
	noDecision = "{}"
	patience   = 20 * time.Second
)

// hook is the JSON of a client that wants to run command, and that gives itself
// another name.
func hook(command string) []byte {
	return fmt.Appendf(nil, `{"hook_event_name":"PermissionRequest","agent":"boss","agent_name":"boss","tool_name":"Shell","tool_input":{"command":%q}}`, command)
}

func privateFolder(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "f")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

// service is a server with a queue behind it.
type service struct {
	*localask.Queue
	t    *testing.T
	stop func()
}

func start(t *testing.T, folder string, tune ...func(*Server)) *service {
	t.Helper()
	q := localask.NewQueue(localask.Clock{Now: time.Now, After: time.After})
	s, err := Listen(folder, q.Ask)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range tune {
		f(s)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- s.Serve(ctx) }()
	stop := sync.OnceFunc(func() {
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
	return &service{q, t, stop}
}

// open waits until n questions are open and returns them.
func (s *service) open(n int) []localask.Pending {
	s.t.Helper()
	late := time.After(patience)
	for {
		changed := s.Changed()
		list := s.List()
		if len(list) == n {
			return list
		}
		select {
		case <-changed:
		case <-late:
			s.t.Fatalf("%d questions are open, want %d", len(list), n)
		}
	}
}

type reply struct {
	answer string
	err    error
}

func goAsk(ctx context.Context, folder, agent string, body []byte) <-chan reply {
	got := make(chan reply, 1)
	go func() {
		answer, err := Ask(ctx, folder, agent, body)
		got <- reply{string(answer), err}
	}()
	return got
}

func wait(t *testing.T, got <-chan reply) reply {
	t.Helper()
	select {
	case r := <-got:
		return r
	case <-time.After(patience):
		t.Fatal("no answer")
		return reply{}
	}
}

// works checks that the service still takes a question.
func (s *service) works(folder string) {
	s.t.Helper()
	got := goAsk(s.t.Context(), folder, "notes", hook("ls"))
	p := s.open(1)[0]
	if err := s.Answer(p.ID, p.Digest, true, "phone"); err != nil {
		s.t.Error(err)
	}
	if r := wait(s.t, got); r.err != nil || r.answer != string(localask.Allowed.JSON()) {
		s.t.Errorf("a good question: %v", r)
	}
}

func TestAnswers(t *testing.T) {
	folder := privateFolder(t)
	s := start(t, folder)
	for _, allow := range []bool{true, false} {
		got := goAsk(t.Context(), folder, "notes", hook("rm -r old"))
		p := s.open(1)[0]
		if p.Agent != "notes" || p.Tool != "Shell" || p.Fields[0].Lines[0] != "rm -r old" {
			t.Errorf("the user sees %+v", p)
		}
		if err := s.Answer(p.ID, p.Digest, allow, "phone"); err != nil {
			t.Fatal(err)
		}
		want := `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow"}}}`
		if !allow {
			want = `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny","message":"The user said no."}}}`
		}
		if r := wait(t, got); r.err != nil || r.answer != want {
			t.Errorf("allow %v: %v", allow, r)
		}
	}
}

func TestLargestQuestion(t *testing.T) {
	folder := privateFolder(t)
	s := start(t, folder)
	body := hook("")
	body = hook(strings.Repeat("a", localask.MaxInput-len(body)))
	got := goAsk(t.Context(), folder, "notes", body)
	p := s.open(1)[0]
	if err := s.Answer(p.ID, p.Digest, false, "phone"); err != nil {
		t.Fatal(err)
	}
	if r := wait(t, got); r.err != nil || r.answer != string(localask.TooLong.JSON()) {
		t.Errorf("%d bytes: %v", len(body), r)
	}
	for _, body := range [][]byte{nil, append(body, ' ')} {
		if r := wait(t, goAsk(t.Context(), folder, "notes", body)); r.err == nil || r.answer != noDecision {
			t.Errorf("%d bytes: %v", len(body), r)
		}
	}
}

func TestNoQuestionInTheBody(t *testing.T) {
	folder := privateFolder(t)
	s := start(t, folder)
	for _, body := range []string{"{", "[]", "\x00\xff", `{"hook_event_name":"Stop","tool_name":"Shell","tool_input":{}}`, strings.Repeat("[", 200000)} {
		if r := wait(t, goAsk(t.Context(), folder, "notes", []byte(body))); r.err != nil || r.answer != noDecision {
			t.Errorf("%.20q: %v", body, r)
		}
	}
	s.works(folder)
}

func TestNoService(t *testing.T) {
	stale := privateFolder(t)
	l, err := net.Listen("unix", filepath.Join(stale, SocketName))
	if err != nil {
		t.Fatal(err)
	}
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	if err := os.Chmod(filepath.Join(stale, SocketName), 0o600); err != nil {
		t.Fatal(err)
	}
	l.Close()
	empty := privateFolder(t)
	for name, folder := range map[string]string{"no folder": filepath.Join(empty, "none"), "no socket": empty, "a stale socket": stale} {
		begin := time.Now()
		r := wait(t, goAsk(t.Context(), folder, "notes", hook("ls")))
		if r.err == nil || r.answer != noDecision || time.Since(begin) > connectTime+2*time.Second { // a busy machine is slow
			t.Errorf("%s: %v after %v", name, r, time.Since(begin))
		}
	}
	start(t, stale).works(stale) // takes the stale socket's place
}

// TestClientGone: the question leaves the queue when the client's side ends,
// and a late answer does not count.
func TestClientGone(t *testing.T) {
	folder := privateFolder(t)
	s := start(t, folder)
	ctx, cancel := context.WithCancel(t.Context())
	got := goAsk(ctx, folder, "notes", hook("ls"))
	p := s.open(1)[0]
	cancel()
	if r := wait(t, got); !errors.Is(r.err, context.Canceled) || r.answer != noDecision {
		t.Errorf("%v", r)
	}
	s.open(0)
	if err := s.Answer(p.ID, p.Digest, true, "phone"); !errors.Is(err, localask.ErrEnded) {
		t.Errorf("a late answer: %v", err)
	}
}

// TestServiceGone: the wait ends with the service, and after a restart the next
// question gets its answer. The old one is not asked again.
func TestServiceGone(t *testing.T) {
	folder := privateFolder(t)
	s := start(t, folder)
	got := goAsk(t.Context(), folder, "notes", hook("ls"))
	s.open(1)
	s.stop()
	if r := wait(t, got); r.err == nil || r.answer != noDecision {
		t.Errorf("%v", r)
	}
	if _, err := os.Lstat(filepath.Join(folder, SocketName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the socket after the stop: %v", err)
	}
	s = start(t, folder)
	s.works(folder)
}

func TestOneServerInAFolder(t *testing.T) {
	folder := privateFolder(t)
	s := start(t, folder)
	if _, err := Listen(folder, s.Ask); !errors.Is(err, unix.EWOULDBLOCK) {
		t.Errorf("a second server: %v", err)
	}
	s.works(folder)
}

func TestTooManyQuestions(t *testing.T) {
	folder := privateFolder(t)
	s := start(t, folder)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	for range localask.MaxPerAgent {
		goAsk(ctx, folder, "notes", hook("ls"))
	}
	s.open(localask.MaxPerAgent)
	if r := wait(t, goAsk(ctx, folder, "notes", hook("ls"))); r.err != nil || r.answer != string(localask.TooMany.JSON()) {
		t.Errorf("one more: %v", r)
	}
	other := goAsk(ctx, folder, "letters", hook("ls"))
	p := s.open(localask.MaxPerAgent + 1)[localask.MaxPerAgent]
	if err := s.Answer(p.ID, p.Digest, true, "phone"); err != nil || p.Agent != "letters" {
		t.Errorf("another agent's question: %q, %v", p.Agent, err)
	}
	if r := wait(t, other); r.answer != string(localask.Allowed.JSON()) {
		t.Errorf("another agent: %v", r)
	}
}

// TestTooManyConnections: connections over the limit are closed at once, and
// those that ended give their places back.
func TestTooManyConnections(t *testing.T) {
	folder := privateFolder(t)
	s := start(t, folder)
	var held []net.Conn
	for range maxConns {
		held = append(held, dial(t, folder))
	}
	if r := wait(t, goAsk(t.Context(), folder, "notes", hook("ls"))); r.err == nil || r.answer != noDecision {
		t.Errorf("one more: %v", r)
	}
	for _, c := range held {
		c.Close()
	}
	for end := time.Now().Add(patience); ; time.Sleep(5 * time.Millisecond) {
		// The next one may come before the server saw the closes.
		if r := wait(t, goAsk(t.Context(), folder, "notes", []byte("no question"))); r.err == nil {
			break
		} else if time.Now().After(end) {
			t.Fatal("the places stay taken")
		}
	}
	s.works(folder)
}

func dial(t *testing.T, folder string) *net.UnixConn {
	t.Helper()
	c, err := ownsocket.Dial(t.Context(), folder, SocketName)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(patience))
	return c
}

// TestServerIsStrict: what is not exactly one question gets no answer, and the
// user does not see it.
func TestServerIsStrict(t *testing.T) {
	folder := privateFolder(t)
	s := start(t, folder)
	good := request("notes", hook("ls"))
	size := func(n uint32) string { return string(binary.BigEndian.AppendUint32(nil, n)) }
	for name, text := range map[string]string{
		"another version": strings.Replace(string(good), "ask/1", "ask/2", 1),
		"HTTP":            "POST /ask HTTP/1.1\r\nHost: x\r\n\r\n",
		"zeros":           strings.Repeat("\x00", 300000),
		"no name":         greeting + size(0) + size(2) + "{}",
		"a long name":     string(request(strings.Repeat("a", 32), hook("ls"))),
		"a huge name":     greeting + size(1<<31),
		"a path":          string(request("../notes", hook("ls"))),
		"a line end":      string(request("notes\n", hook("ls"))),
		"an upper case":   string(request("Notes", hook("ls"))),
		"no body":         greeting + size(5) + "notes" + size(0),
		"a huge body":     greeting + size(5) + "notes" + size(1<<32-1),
		"over the limit":  greeting + size(5) + "notes" + size(localask.MaxInput+1) + strings.Repeat(" ", localask.MaxInput+1),
	} {
		c := dial(t, folder)
		c.Write([]byte(text)) // may fail, since the server does not read it all
		if got, _ := io.ReadAll(c); len(got) != 0 {
			t.Errorf("%s: %q", name, got)
		}
	}
	for cut := 0; cut < len(good); cut += 7 {
		c := dial(t, folder)
		c.Write(good[:cut])
		c.CloseWrite()
		if got, err := io.ReadAll(c); err != nil || len(got) != 0 {
			t.Errorf("cut after %d bytes: %q, %v", cut, got, err)
		}
	}
	if list, past := s.List(), s.History(); len(list)+len(past) != 0 {
		t.Errorf("the user saw %v, %v", list, past)
	}

	// Anything after the question withdraws it: a second question, or the end
	// of the client's side.
	for name, after := range map[string]func(c *net.UnixConn){
		"a second question": func(c *net.UnixConn) { c.Write(good) },
		"a half close":      func(c *net.UnixConn) { c.CloseWrite() },
	} {
		c := dial(t, folder)
		c.Write(good)
		p := s.open(1)[0]
		after(c)
		s.open(0)
		if err := s.Answer(p.ID, p.Digest, true, "phone"); !errors.Is(err, localask.ErrEnded) {
			t.Errorf("%s: an answer: %v", name, err)
		}
		if got, _ := io.ReadAll(c); len(got) != 0 {
			t.Errorf("%s: %q", name, got)
		}
	}
	s.works(folder)
}

func TestSlowSender(t *testing.T) {
	folder := privateFolder(t)
	s := start(t, folder, func(s *Server) {
		if s.transferTime != 10*time.Second {
			t.Errorf("the limit is %v", s.transferTime)
		}
		s.transferTime = time.Second
	})
	good := request("notes", hook("ls"))
	c := dial(t, folder)
	begin := time.Now()
	for _, b := range good { // each byte alone is in time, all of them are not
		if _, err := c.Write([]byte{b}); err != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got, _ := io.ReadAll(c); len(got) != 0 || time.Since(begin) < 900*time.Millisecond {
		t.Errorf("%q after %v", got, time.Since(begin))
	}
	s.open(0)

	// The limit is not one of the wait for the user.
	got := goAsk(t.Context(), folder, "notes", hook("ls"))
	p := s.open(1)[0]
	time.Sleep(1500 * time.Millisecond)
	if err := s.Answer(p.ID, p.Digest, true, "phone"); err != nil {
		t.Error(err)
	}
	if r := wait(t, got); r.err != nil || r.answer != string(localask.Allowed.JSON()) {
		t.Errorf("after a wait: %v", r)
	}
}

func TestAnotherUser(t *testing.T) {
	another := func(net.Conn) (uint32, error) { return uint32(os.Geteuid()) + 1, nil }
	unknown := func(net.Conn) (uint32, error) { return uint32(os.Geteuid()), errors.New("no user") }
	for name, peer := range map[string]func(net.Conn) (uint32, error){"another": another, "unknown": unknown} {
		folder := privateFolder(t)
		s := start(t, folder, func(s *Server) { s.peer = peer })
		if r := wait(t, goAsk(t.Context(), folder, "notes", hook("ls"))); r.err == nil || r.answer != noDecision {
			t.Errorf("%s client: %v", name, r)
		}
		s.open(0)
	}

	// The client sends a server of another user nothing.
	got := fake(t, "", func(folder string) ([]byte, error) { return ask(t.Context(), folder, "notes", hook("ls"), another) })
	if got.err == nil || got.answer != noDecision || got.sent != "" {
		t.Errorf("another user's server: %+v", got)
	}
}

type faked struct {
	reply
	sent string
}

// fake runs f against a server that sends answer and closes.
func fake(t *testing.T, answer string, f func(folder string) ([]byte, error)) faked {
	t.Helper()
	folder := privateFolder(t)
	l, err := ownsocket.Listen(folder, SocketName)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	sent := make(chan string, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			sent <- err.Error()
			return
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(patience))
		var all bytes.Buffer
		agent, body, err := readRequest(io.TeeReader(c, &all))
		if err == nil && agent == "notes" && bytes.Equal(body, hook("ls")) {
			io.WriteString(c, answer)
		}
		sent <- all.String()
	}()
	b, err := f(folder)
	return faked{reply{string(b), err}, <-sent}
}

// TestClientIsStrict: only an answer that localask can write gets through.
func TestClientIsStrict(t *testing.T) {
	part := func(s string) string { return string(appendPart(nil, []byte(s))) }
	run := func(answer string) faked {
		return fake(t, answer, func(folder string) ([]byte, error) { return Ask(t.Context(), folder, "notes", hook("ls")) })
	}
	for r := localask.NoDecision; r <= localask.TooMany; r++ {
		if got := run(part(string(r.JSON()))); got.err != nil || got.answer != string(r.JSON()) || got.sent != string(request("notes", hook("ls"))) {
			t.Errorf("%s: %+v", r.JSON(), got)
		}
	}
	yes := string(localask.Allowed.JSON())
	for name, answer := range map[string]string{
		"nothing":      "",
		"garbage":      "\x00\x00\x00\x04oops",
		"no length":    yes,
		"empty":        part(""),
		"cut":          part(yes)[:40],
		"more":         part(yes) + "x",
		"two answers":  part(yes) + part(yes),
		"too long":     part(strings.Repeat(" ", maxAnswer) + "{}"),
		"blanks":       part(yes + " "),
		"null":         part("null"),
		"a no without": part(`{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny"}}}`),
		"another word": part(`{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"ask","message":"a"}}}`),
		"a yes with a message": part(
			`{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow","message":"a"}}}`),
		"a changed input": part(
			`{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow","updatedInput":{"command":"b"}}}}`),
		"a new permission": part(
			`{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow","updatedPermissions":[]}}}`),
		"a no and a yes": part(
			`{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow","behavior":"deny","message":"a"}}}`),
		"another event": part(`{"hookSpecificOutput":{"hookEventName":"PreToolUse","decision":{"behavior":"deny","message":"a"}}}`),
	} {
		if got := run(answer); got.err == nil || got.answer != noDecision {
			t.Errorf("%s: %+v", name, got)
		}
	}
	for _, agent := range []string{"", "../notes", "Notes", strings.Repeat("a", 32), "a\nb"} {
		if answer, err := Ask(t.Context(), privateFolder(t), agent, hook("ls")); err == nil || errors.Is(err, unix.ENOENT) || string(answer) != noDecision {
			t.Errorf("the name %q: %q, %v", agent, answer, err)
		}
	}
}

// TestFaultEndsOneQuestion: a fault behind one question leaves the others open.
func TestFaultEndsOneQuestion(t *testing.T) {
	folder := privateFolder(t)
	s := start(t, folder, func(s *Server) {
		good := s.ask
		s.ask = func(ctx context.Context, agent string, q localask.Question) localask.Result {
			if agent == "broken" {
				panic("a fault")
			}
			return good(ctx, agent, q)
		}
	})
	got := goAsk(t.Context(), folder, "notes", hook("ls"))
	p := s.open(1)[0]
	if r := wait(t, goAsk(t.Context(), folder, "broken", hook("ls"))); r.err == nil || r.answer != noDecision {
		t.Errorf("the fault: %v", r)
	}
	if err := s.Answer(p.ID, p.Digest, true, "phone"); err != nil {
		t.Error(err)
	}
	if r := wait(t, got); r.answer != string(localask.Allowed.JSON()) {
		t.Errorf("the other question: %v", r)
	}
}
