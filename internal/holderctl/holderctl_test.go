package holderctl

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/leadholder/wire"
)

func TestTwoProcessesAskTheStatusAtOnce(t *testing.T) {
	c := newClient(t)
	h := startHolder(t, c, nil)
	a, b := startChild(t, "status", c), startChild(t, "status", c)
	a.stdin.Close()
	b.stdin.Close()
	a.finish(t)
	b.finish(t)
	log, denied := h.seen()
	calls := map[int]int{}
	ids := map[string]bool{}
	for _, s := range log {
		calls[s.pid]++
		ids[s.req.CommandID] = true
	}
	if denied != 0 || calls[a.Process.Pid] != childCalls || calls[b.Process.Pid] != childCalls {
		t.Errorf("calls by pid %v, refused %d; want %d of each child and none refused", calls, denied, childCalls)
	}
	if len(ids) != 2*childCalls {
		t.Errorf("%d command ids for %d calls", len(ids), 2*childCalls)
	}
}

func TestAStopBesideAStatus(t *testing.T) {
	c := newClient(t)
	asked, answer := make(chan struct{}), make(chan struct{})
	h := startHolder(t, c, func(r wire.Request) *wire.Response {
		if r.Op == wire.OpStatus {
			close(asked)
			<-answer
		}
		return okAnswer(r)
	})
	status := make(chan error, 1)
	go func() {
		_, err := c.Status(1)
		status <- err
	}()
	<-asked
	stop := startChild(t, "stop", c)
	time.Sleep(100 * time.Millisecond)
	if log, denied := h.seen(); len(log) != 1 || denied != 0 {
		t.Errorf("the stop did not wait for the status: %+v, refused %d", log, denied)
	}
	close(answer)
	if err := <-status; err != nil {
		t.Errorf("status: %v", err)
	}
	stop.finish(t)
	log, denied := h.seen()
	if len(log) != 2 || denied != 0 || log[1].req.Op != wire.OpStop || log[1].pid != stop.Process.Pid {
		t.Errorf("served %+v, refused %d", log, denied)
	}
}

func TestAHolderThatDoesNotAnswer(t *testing.T) {
	c := newClient(t)
	h := startHolder(t, c, func(wire.Request) *wire.Response { return nil })
	c.Waits = Waits{Lock: 100 * time.Millisecond, Exchange: time.Second}
	first := make(chan error, 1)
	start := time.Now()
	go func() {
		_, err := c.Status(1)
		first <- err
	}()
	for {
		if log, _ := h.seen(); len(log) == 1 {
			break
		}
		if time.Since(start) > 10*time.Second {
			t.Fatal("the request did not arrive")
		}
		time.Sleep(time.Millisecond)
	}
	// A call beside it gives up on the lock.
	err := c.Stop(1)
	if !errors.Is(err, ErrLockTimeout) {
		t.Errorf("a call beside it: %v", err)
	}
	noPath(t, c, err)
	err = <-first
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("the call: %v", err)
	}
	noPath(t, c, err)
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("gave up after %v", d)
	}
	if lockHeld(filepath.Join(c.State, "daemon.lock")) {
		t.Error("the lock was not given back")
	}
}

func TestALockLeftByAProcessThatDied(t *testing.T) {
	c := newClient(t)
	h := startHolder(t, c, nil)
	other := startChild(t, "hold", c)
	other.expect(t, "locked")

	short := c
	short.Waits.Lock = 50 * time.Millisecond
	_, err := short.Status(1)
	if !errors.Is(err, ErrLockTimeout) {
		t.Errorf("while the other lives: %v", err)
	}
	noPath(t, c, err)

	if err := other.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	other.Wait()
	lock := filepath.Join(c.State, "daemon.lock")
	if b, _ := os.ReadFile(lock); string(b) != strconv.Itoa(other.Process.Pid)+"\n" {
		t.Fatalf("the lock file holds %q, want the pid of the dead process", b)
	}
	if _, err := c.Status(1); err != nil {
		t.Errorf("after the other died: %v", err)
	}
	if b, _ := os.ReadFile(lock); string(b) != strconv.Itoa(os.Getpid())+"\n" {
		t.Errorf("the lock file holds %q, want this pid", b)
	}
	if _, denied := h.seen(); denied != 0 {
		t.Errorf("refused %d", denied)
	}
}

func TestTicketAndReleaseWriter(t *testing.T) {
	c := newClient(t)
	h := startHolder(t, c, nil)
	for i, role := range []wire.Role{wire.RoleWriter, wire.RoleViewer} {
		ticket, err := c.Ticket(1, role)
		if err != nil {
			t.Fatal(err)
		}
		log, _ := h.seen()
		if r := log[i].req; r.Op != wire.OpTicket || r.Role != role || r.Ticket != ticket || wire.CheckTicket(ticket) != nil {
			t.Errorf("%s: the holder did not get the ticket that was returned", role)
		}
	}
	if err := c.ReleaseWriter(1); err != nil {
		t.Fatal(err)
	}
	if log, _ := h.seen(); log[2].req.Op != wire.OpReleaseWriter {
		t.Errorf("op %s", log[2].req.Op)
	}
}

func TestARefusalIsTyped(t *testing.T) {
	c := newClient(t)
	startHolder(t, c, nil)
	ticket, err := c.Ticket(9, wire.RoleWriter)
	var r *Refusal
	if !errors.As(err, &r) || r.Code != wire.CodeWrongEpoch || ticket != "" {
		t.Errorf("%v", err)
	}
}

func TestErrorsNameNoPath(t *testing.T) {
	c := newClient(t)
	_, err := c.Status(1)
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("no socket: %v", err)
	}
	noPath(t, c, err)

	gone := Client{State: filepath.Join(c.State, "gone"), Runtime: c.Runtime}
	noPath(t, c, gone.Stop(1))
	_, err = gone.NextEpoch()
	noPath(t, c, err)
	if _, err = gone.Epoch(); err != ErrNeverStarted {
		t.Errorf("no epoch file: %v", err)
	}

	for _, f := range []string{"epoch", "daemon.lock"} {
		path := filepath.Join(c.State, f)
		os.Remove(path)
		if err := os.Symlink("elsewhere", path); err != nil {
			t.Fatal(err)
		}
	}
	noPath(t, c, c.ReleaseWriter(1))
	_, err = c.NextEpoch()
	noPath(t, c, err)
	_, err = c.Epoch()
	noPath(t, c, err)
}

func TestEpoch(t *testing.T) {
	c := newClient(t)
	c.Waits.Lock = 50 * time.Millisecond
	for want := uint64(1); want <= 2; want++ {
		h, err := c.NextEpoch()
		if err != nil || h.N != want {
			t.Fatalf("%+v %v, want %d", h, err, want)
		}
		if _, err := c.Epoch(); err != ErrLockTimeout {
			t.Errorf("a reader beside a start: %v", err)
		}
		if _, err := c.NextEpoch(); err != ErrLockTimeout {
			t.Errorf("a start beside a start: %v", err)
		}
		h.Release()
		if got, err := c.Epoch(); err != nil || got != want {
			t.Errorf("read %d %v, want %d", got, err, want)
		}
	}
	h, err := c.NextEpoch()
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Undo(); err != nil {
		t.Fatal(err)
	}
	h.Release()
	if got, _ := c.Epoch(); got != 2 {
		t.Errorf("after an undo: %d, want 2", got)
	}
	path := filepath.Join(c.State, "epoch")
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("epoch file: %v %v", fi, err)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Epoch(); err != ErrNoEpoch {
		t.Errorf("an empty file: %v", err)
	}
	if err := os.WriteFile(path, []byte("007\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.NextEpoch(); err == nil {
		t.Error("a damaged file was counted up")
	}
}
