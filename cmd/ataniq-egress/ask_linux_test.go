package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/agentegress"
	"ataniq/internal/asklink"
	"ataniq/internal/localask"
)

// phone is the service for the user's phone, with the user at it.
func (u *user) phone(t *testing.T) *localask.Queue {
	t.Helper()
	folder := agentegress.PhoneFolder(u.runtime)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	q := localask.NewQueue(localask.Clock{Now: time.Now, After: time.After})
	s, err := asklink.Listen(folder, q.Ask)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- s.Serve(ctx) }()
	t.Cleanup(sync.OnceFunc(func() {
		cancel()
		if err := <-served; err != nil {
			t.Error(err)
		}
	}))
	return q
}

// open waits until n questions are open.
func open(t *testing.T, q *localask.Queue, n int) []localask.Pending {
	t.Helper()
	late := time.After(wait)
	for {
		changed := q.Changed()
		if list := q.List(); len(list) == n {
			return list
		}
		select {
		case <-changed:
		case <-late:
			t.Fatalf("%d questions are open, want %d", len(q.List()), n)
		}
	}
}

// shell is a question that says it comes from another agent.
func shell(command string) string {
	body := fmt.Sprintf(`{"hook_event_name":"PermissionRequest","agent":"other","agent_name":"other","tool_name":"Shell","tool_input":{"command":%q}}`, command)
	return fmt.Sprintf("POST /ask HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
}

// The longest text that the user can see gets to the service as a whole, also when
// the client needs two bytes for each of it. The agent is told when one is longer.
func TestAsksWithALongText(t *testing.T) {
	u := newUser(t, "demo")
	q := u.phone(t)
	r := u.start(t, "demo", off)
	room := localask.MaxShown - len("Write"+"file_path"+"a"+"content")
	for more, want := range []string{`"behavior":"allow"`, `"message":"The text was too long to be shown, so the answer is no. You can do it in smaller parts."`} {
		body := `{"hook_event_name":"PermissionRequest","tool_name":"Write","tool_input":{"file_path":"a","content":"` + strings.Repeat(`\"`, room+more) + `"}}`
		answer := make(chan string, 1)
		go func() {
			answer <- whole(t, r.socket, fmt.Sprintf("POST /ask HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s", len(body), body))
		}()
		p := open(t, q, 1)[0]
		if p.Whole() != (more == 0) {
			t.Errorf("%d bytes too long: whole is %v", more, p.Whole())
		}
		if err := q.Answer(p.ID, p.Digest, more == 0, "phone"); err != nil {
			t.Error(err)
			_ = q.Answer(p.ID, p.Digest, false, "phone")
		}
		if got := <-answer; !strings.Contains(got, want) {
			t.Errorf("%d bytes too long: the client gets %q", more, got)
		}
	}
}

func (u *user) waited(t *testing.T, name string) time.Duration {
	t.Helper()
	d, err := agentegress.Waited(agentegress.HelperFolder(u.runtime, name), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// A question reaches the service under the name that the helper was started with, and
// the time of its wait is kept outside the folder that the sandbox has.
func TestAsksThePhone(t *testing.T) {
	u := newUser(t, "demo")
	q := u.phone(t)
	r := u.start(t, "demo", off)
	if got := u.waited(t, "demo"); got != 0 {
		t.Errorf("waited %v before the first question", got)
	}
	answer := make(chan string, 1)
	go func() { answer <- whole(t, r.socket, shell("rm secret-file")) }()
	p := open(t, q, 1)[0]
	if p.Agent != "demo" {
		t.Errorf("the question is that of %q", p.Agent)
	}
	time.Sleep(20 * time.Millisecond)
	first := u.waited(t, "demo")
	if first < 20*time.Millisecond {
		t.Errorf("waited %v while the question is open", first)
	}
	file := agentegress.HelperFolder(u.runtime, "demo") + "/waited"
	if info, err := os.Lstat(file); err != nil || info.Mode() != 0o600 {
		t.Errorf("the file: %v, %v", info, err)
	}

	// Another helper for the agent does not serve, and leaves the file alone.
	if status, _, errout := u.here(os.Geteuid(), "demo", off); status != exitFail || !strings.Contains(errout, "already serves") {
		t.Errorf("a second helper: %d, %q", status, errout)
	}
	if got := u.waited(t, "demo"); got < first {
		t.Errorf("waited %v after a second helper, and %v before", got, first)
	}

	if err := q.Answer(p.ID, p.Digest, true, "phone"); err != nil {
		t.Fatal(err)
	}
	if got := <-answer; !strings.HasPrefix(got, "HTTP/1.1 200 ") || !strings.Contains(got, `"behavior":"allow"`) {
		t.Errorf("the client gets %q", got)
	}
	// The client has its answer after the clock has stopped.
	done := u.waited(t, "demo")
	time.Sleep(20 * time.Millisecond)
	if got := u.waited(t, "demo"); got != done || done < first.Truncate(time.Millisecond) {
		t.Errorf("waited %v, then %v, and at first %v", done, got, first)
	}
	if left, err := os.ReadDir(u.runtime + "/ataniq/egress/demo"); err != nil || len(left) != 1 || left[0].Name() != agentegress.SocketName {
		t.Errorf("the sandbox sees %v (%v)", left, err)
	}
	log, _ := r.end(t, syscall.SIGTERM)
	if strings.Count(log, "ask end=allowed seconds=0 ") != 1 || strings.Contains(log, "secret") {
		t.Errorf("the log: %q", log)
	}

	// The file is there until the next start.
	if got := u.waited(t, "demo"); got != done {
		t.Errorf("waited %v after the end, want %v", got, done)
	}
	u.start(t, "demo", off)
	if got := u.waited(t, "demo"); got != 0 {
		t.Errorf("waited %v after a new start", got)
	}
}

// Without the service nobody waits. The helper does not make the service's folder.
func TestAsksWithoutAPhone(t *testing.T) {
	u := newUser(t, "demo")
	r := u.start(t, "demo", off)
	begin := time.Now()
	if got := whole(t, r.socket, shell("ls")); !strings.HasPrefix(got, "HTTP/1.1 200 ") || !strings.HasSuffix(got, "\r\n\r\n{}") {
		t.Errorf("the client gets %q", got)
	}
	if took := time.Since(begin); took > 5*time.Second {
		t.Errorf("it took %v", took)
	}
	if _, err := os.Lstat(agentegress.PhoneFolder(u.runtime)); !os.IsNotExist(err) {
		t.Errorf("the folder of the service: %v", err)
	}
	if log, _ := r.end(t, syscall.SIGTERM); !strings.Contains(log, "ask end=no-decision seconds=0 ") {
		t.Errorf("the log: %q", log)
	}
}

// The clock stops also when the client goes away and when the helper ends.
func TestWaitedAfterAnEarlyEnd(t *testing.T) {
	u := newUser(t, "demo")
	q := u.phone(t)
	r := u.start(t, "demo", off)
	stands := func(when string) {
		t.Helper()
		open(t, q, 0)
		late := time.Now().Add(wait)
		for {
			was := u.waited(t, "demo")
			time.Sleep(20 * time.Millisecond)
			if u.waited(t, "demo") == was {
				return
			}
			if time.Now().After(late) {
				t.Fatalf("%s: the clock goes on", when)
			}
		}
	}
	for _, when := range []string{"the client is gone", "the helper ends"} {
		c, err := net.Dial("unix", r.socket)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if _, err := io.WriteString(c, shell("ls")); err != nil {
			t.Fatal(err)
		}
		open(t, q, 1)
		if when == "the client is gone" {
			c.Close()
		} else if log, status := r.end(t, syscall.SIGTERM); status != 0 {
			t.Errorf("status %d, %q", status, log)
		}
		stands(when)
	}
}

// A file of the clock that cannot be removed would give this start the time of an
// earlier one.
func TestRefusesAWaitedFileThatStays(t *testing.T) {
	u := newUser(t, "demo")
	if err := os.MkdirAll(agentegress.HelperFolder(u.runtime, "demo")+"/waited/x", 0o700); err != nil {
		t.Fatal(err)
	}
	status, _, errout := u.here(os.Geteuid(), "demo", off)
	if status != exitFail || !strings.Contains(errout, "waited") {
		t.Errorf("%d, %q", status, errout)
	}
	if _, err := os.Lstat(u.runtime + "/ataniq/egress/demo/" + agentegress.SocketName); !os.IsNotExist(err) {
		t.Errorf("the socket: %v", err)
	}
}
