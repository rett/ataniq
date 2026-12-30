//go:build linux && ataniq_devlaunch

package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/inject/sendtable"
	"ataniq/internal/inject/versions"
	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadholder/serve"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/managedprovision"
	"ataniq/internal/terminalconsole/sessionpane"
)

// The tests of the dev launch build's interrupt part
// (managed_interrupt_linux.go): the one byte, the lock and the gap, what each
// failure answers, and when the part is on. They run over a real session and
// read the lead's end of its terminal.

// intrQuiet is how long a test reads on to see that nothing more comes.
const intrQuiet = 100 * time.Millisecond

// intrRaw makes the terminal raw, so that the lead's end reads each byte as it
// was written, with ISIG set when isig is true.
func intrRaw(t *testing.T, slave *os.File, isig bool) {
	t.Helper()
	tio, err := unix.IoctlGetTermios(int(slave.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatal(err)
	}
	tio.Lflag &^= unix.ICANON | unix.ECHO | unix.ISIG | unix.IEXTEN
	if isig {
		tio.Lflag |= unix.ISIG
	}
	tio.Iflag &^= unix.ICRNL | unix.IXON
	tio.Cc[unix.VMIN], tio.Cc[unix.VTIME] = 1, 0
	if err := unix.IoctlSetTermios(int(slave.Fd()), unix.TCSETS, tio); err != nil {
		t.Fatal(err)
	}
}

// intrSession is a session over a new raw terminal pair.
func intrSession(t *testing.T) (*session.Session, *os.File) {
	t.Helper()
	s, slave := partSession(t)
	intrRaw(t, slave, false)
	return s, slave
}

// intrOn is a part that is on over s, with the channels the test holds: done
// for the session's Done and stopped for the start's Stopped.
func intrOn(s *session.Session) (p *interruptPart, done, stopped chan struct{}) {
	p, done, stopped = &interruptPart{}, make(chan struct{}), make(chan struct{})
	p.on(s, done, stopped)
	return p, done, stopped
}

// intrReadable says the lead's end has a byte, or its end, to read within d.
func intrReadable(t *testing.T, slave *os.File, d time.Duration) bool {
	t.Helper()
	for end := time.Now().Add(d); ; {
		fds := []unix.PollFd{{Fd: int32(slave.Fd()), Events: unix.POLLIN}}
		n, err := unix.Poll(fds, int(max(time.Until(end), 0).Milliseconds()))
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		return n > 0
	}
}

// intrRead reads at the lead's end until it has n bytes, for at most 10 s, and
// then until nothing came for intrQuiet or the terminal ended.
func intrRead(t *testing.T, slave *os.File, n int) []byte {
	t.Helper()
	var got []byte
	buf := make([]byte, 4096)
	for end := time.Now().Add(10 * time.Second); ; {
		wait := intrQuiet
		if len(got) < n {
			wait = time.Until(end)
		}
		if !intrReadable(t, slave, wait) {
			return got
		}
		m, err := slave.Read(buf)
		if m == 0 || err != nil {
			return got
		}
		got = append(got, buf[:m]...)
	}
}

// intrWants requires that the lead's end reads exactly want.
func intrWants(t *testing.T, slave *os.File, want string) {
	t.Helper()
	if got := intrRead(t, slave, len(want)); string(got) != want {
		t.Errorf("the lead's end read %q, want %q", got, want)
	}
}

// intrHold takes the session's input lock and returns the function that lets
// it go.
func intrHold(t *testing.T, s *session.Session) (release func()) {
	t.Helper()
	held, letGo, over := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(over)
		_ = s.WithInputLock(func(session.AgentWriter) error {
			close(held)
			<-letGo
			return nil
		})
	}()
	select {
	case <-held:
	case <-time.After(10 * time.Second):
		t.Fatal("the input lock was not taken")
	}
	return func() { close(letGo); <-over }
}

// intrRequest is a request's context that tells when the interrupt has the
// input lock and has set its write's bound. The part asks the context for its
// deadline twice: when it makes the context of the wait for the lock, and right
// after it has set the bound inside the fence. bound is closed at the second.
type intrRequest struct {
	context.Context
	asked atomic.Int32
	bound chan struct{}
}

func (r *intrRequest) Deadline() (time.Time, bool) {
	if r.asked.Add(1) == 2 {
		close(r.bound)
	}
	return r.Context.Deadline()
}

// intrBehindTheScreen calls Interrupt while the test holds the session's output
// lock through Screen, runs meanwhile once the interrupt has the input lock and
// waits for the output lock, and then lets the output lock go. It returns the
// interrupt's answer. meanwhile is given the function that ends the request.
func intrBehindTheScreen(t *testing.T, s *session.Session, p *interruptPart, meanwhile func(cancel func())) error {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := &intrRequest{Context: ctx, bound: make(chan struct{})}
	held, letGo, over := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(over)
		s.Screen(func(*sessionpane.Pane, uint64) { close(held); <-letGo })
	}()
	release := sync.OnceFunc(func() { close(letGo); <-over })
	defer release()
	<-held
	answer := make(chan error, 1)
	go func() { answer <- p.Interrupt(req) }()
	select {
	case <-req.bound:
	case err := <-answer:
		t.Fatalf("the interrupt answered %v while the output lock was held", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the interrupt did not set its write's bound")
	}
	meanwhile(cancel)
	release()
	select {
	case err := <-answer:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("the interrupt did not answer")
	}
	return nil
}

// intrLines are the interrupt part's lines in a journal's text.
func intrLines(text string) []string {
	var out []string
	for line := range strings.Lines(text) {
		if strings.HasPrefix(line, "ataniq-holder: "+partStatePrefix+"interrupt: ") {
			out = append(out, strings.TrimSuffix(line, "\n"))
		}
	}
	return out
}

// TestManagedInterruptKey: one interrupt writes the one byte Escape and
// nothing more, a second one a second byte, and neither counts as the owner's
// input.
func TestManagedInterruptKey(t *testing.T) {
	s, slave := intrSession(t)
	p, _, _ := intrOn(s)
	for i := range 2 {
		if err := p.Interrupt(context.Background()); err != nil {
			t.Fatalf("interrupt %d: %v", i+1, err)
		}
		intrWants(t, slave, "\x1b")
	}
	if at := s.LastWriterInput(); !at.IsZero() {
		t.Errorf("the key counts as the owner's input, at %v", at)
	}
}

// TestManagedInterruptBesideTheFilter: while the terminal has ISIG set the key
// arrives, and the filter of the owner's input still holds Ctrl+C back.
func TestManagedInterruptBesideTheFilter(t *testing.T) {
	s, slave := partSession(t)
	intrRaw(t, slave, true)
	p, _, _ := intrOn(s)
	if err := p.Interrupt(context.Background()); err != nil {
		t.Fatal(err)
	}
	intrWants(t, slave, "\x1b")
	if h := s.Input([]byte{0x03, 'x'}); h.Signal != 1 || h.Written != 1 || h.Err != nil {
		t.Errorf("the owner's Ctrl+C and a letter gave %+v, want one key held and one byte written", h)
	}
	intrWants(t, slave, "x")
}

// TestManagedInterruptHoldsTheGap: a terminal reply that the lead causes when
// it reads the key comes after the key, whole, and not before interruptGap has
// passed since the interrupt began, which is before the key was written. The
// output is not frozen for the gap: the session's screen can be read in it.
func TestManagedInterruptHoldsTheGap(t *testing.T) {
	t.Run("a reply waits", func(t *testing.T) {
		s, slave := intrSession(t)
		p, _, _ := intrOn(s)
		began := time.Now()
		answer := make(chan error, 1)
		go func() { answer <- p.Interrupt(context.Background()) }()
		key := make([]byte, 16)
		if !intrReadable(t, slave, 10*time.Second) {
			t.Fatal("no key came")
		}
		n, err := slave.Read(key)
		if err != nil || string(key[:n]) != "\x1b" {
			t.Fatalf("the lead's end read %q first, want the key alone: %v", key[:n], err)
		}
		if _, err := slave.Write([]byte("\x1b[6n")); err != nil {
			t.Fatal(err)
		}
		if !intrReadable(t, slave, 10*time.Second) {
			t.Fatal("no reply came")
		}
		if after := time.Since(began); after < interruptGap {
			t.Errorf("the reply came %v after the interrupt began, within the gap of %v", after, interruptGap)
		}
		intrWants(t, slave, "\x1b[1;1R")
		if err := <-answer; err != nil {
			t.Errorf("the interrupt: %v", err)
		}
	})
	t.Run("the output is not frozen", func(t *testing.T) {
		s, slave := intrSession(t)
		p, _, _ := intrOn(s)
		// A loaded host can delay one read, never make one early.
		const tries = 10
		for range tries {
			answer := make(chan error, 1)
			go func() { answer <- p.Interrupt(context.Background()) }()
			if !intrReadable(t, slave, 10*time.Second) {
				t.Fatal("no key came")
			}
			came := time.Now()
			s.Screen(func(*sessionpane.Pane, uint64) {})
			took := time.Since(came)
			if err := <-answer; err != nil {
				t.Fatal(err)
			}
			intrWants(t, slave, "\x1b")
			if took < interruptGap/2 {
				return
			}
		}
		t.Errorf("in %d interrupts the screen could not be read within half the gap", tries)
	})
}

// TestManagedInterruptNotWritten: an input lock held elsewhere past
// interruptWait, a request that has ended, a closed session and a broken input
// each answer that nothing was written, and write nothing. So do a write's
// bound that passes, and a request that ends, while the interrupt waits for the
// output lock. A write that ran
// into its bound is neither of the two answers for nothing written: it is not
// known. It breaks the input, and the status then says no.
func TestManagedInterruptNotWritten(t *testing.T) {
	notWritten := func(t *testing.T, err error) {
		t.Helper()
		if !errors.Is(err, serve.ErrInterruptNotWritten) || errors.Is(err, serve.ErrInterruptOff) {
			t.Errorf("the answer is %v, want %v", err, serve.ErrInterruptNotWritten)
		}
	}
	t.Run("the lock is held", func(t *testing.T) {
		s, slave := intrSession(t)
		p, _, _ := intrOn(s)
		release := intrHold(t, s)
		began := time.Now()
		err := p.Interrupt(context.Background())
		if took := time.Since(began); took < interruptWait {
			t.Errorf("the interrupt gave up after %v, before %v", took, interruptWait)
		}
		release()
		notWritten(t, err)
		intrWants(t, slave, "")
	})
	t.Run("the request has ended", func(t *testing.T) {
		s, slave := intrSession(t)
		p, _, _ := intrOn(s)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		notWritten(t, p.Interrupt(ctx))
		intrWants(t, slave, "")
	})
	// The last look, right before the write: the output lock was held until
	// the write's bound had passed, or until the request had ended.
	for _, c := range []struct {
		name      string
		meanwhile func(cancel func())
	}{
		{"the bound passes at the output lock", func(func()) { time.Sleep(interruptWrite) }},
		{"the request ends at the output lock", func(cancel func()) { cancel() }},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, slave := intrSession(t)
			p, _, _ := intrOn(s)
			notWritten(t, intrBehindTheScreen(t, s, p, c.meanwhile))
			if s.InputBroken() {
				t.Error("the input is broken: the write was called")
			}
			intrWants(t, slave, "")
		})
	}
	t.Run("a closed session", func(t *testing.T) {
		s, slave := intrSession(t)
		p, _, _ := intrOn(s) // its done stays open: the session itself refuses
		s.Close()
		notWritten(t, p.Interrupt(context.Background()))
		intrWants(t, slave, "")
	})
	t.Run("a broken input", func(t *testing.T) {
		s, slave := intrSession(t)
		p, _, _ := intrOn(s)
		// More than the terminal takes while nobody reads it.
		big := bytes.Repeat([]byte("x"), 1<<20)
		err := s.WithFence(context.Background(), func(f session.Fenced) error {
			return f.Frozen(time.Now().Add(200*time.Millisecond), func(_ session.FenceView, write func([]byte) error) error { return write(big) })
		})
		if err == nil || !s.InputBroken() {
			t.Fatalf("the input is not broken: %v", err)
		}
		if got := intrRead(t, slave, 1); len(got) == 0 || len(bytes.Trim(got, "x")) != 0 {
			t.Fatalf("the lead's end read %d bytes, not only the test's", len(got))
		}
		notWritten(t, p.Interrupt(context.Background()))
		intrWants(t, slave, "")
	})
	t.Run("a write that is not known", func(t *testing.T) {
		s, fill := intrFullSession(t)
		p, _, _ := intrOn(s)
		var ic serve.InjectConfig
		if err := p.serve(&ic); err != nil {
			t.Fatal(err)
		}
		if !ic.TakesInterrupt() {
			t.Error("before the write the status does not say that the holder takes an interrupt")
		}
		fill()
		began := time.Now()
		err := p.Interrupt(context.Background())
		if err == nil || errors.Is(err, serve.ErrInterruptNotWritten) || errors.Is(err, serve.ErrInterruptOff) {
			t.Errorf("a write that ran into its bound is answered %v", err)
		}
		if took := time.Since(began); took < interruptWrite {
			t.Errorf("the write gave up after %v, before %v", took, interruptWrite)
		}
		if !s.InputBroken() {
			t.Error("the input is not broken after the write failed")
		}
		if ic.TakesInterrupt() {
			t.Error("with a broken input the status says that the holder takes an interrupt")
		}
		notWritten(t, p.Interrupt(context.Background()))
	})
}

// intrFullSession is a session over a raw terminal whose holder's end the test
// has too, and the function that fills the terminal's input until it takes no
// more.
func intrFullSession(t *testing.T) (*session.Session, func()) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	log, err := eventlog.Open(dir, eventlog.Options{})
	if err != nil {
		t.Fatal(err)
	}
	master, slave := openPTY(t)
	intrRaw(t, slave, false)
	fd, err := unix.FcntlInt(master.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	s, err := session.Start(session.Config{
		Role: "demo/lead", Epoch: "1", AdoptedMaster: master, Cols: managedCols, Rows: managedRows,
		RoleLock: filepath.Join(dir, managedRoleLock), StateDir: dir, Log: log, StreamWait: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { slave.Close(); s.Close(); unix.Close(fd); log.Close() })
	return s, func() {
		t.Helper()
		if fl, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0); err != nil || fl&unix.O_NONBLOCK == 0 {
			t.Fatalf("the holder's end is not non-blocking (%#x): %v", fl, err)
		}
		// The kernel can move bytes on after a refused write, so the
		// terminal is full once nothing was taken for a while.
		buf := bytes.Repeat([]byte("x"), 256)
		end, last := time.Now().Add(10*time.Second), time.Now()
		for time.Since(last) < intrQuiet {
			if time.Now().After(end) {
				t.Fatal("the terminal does not fill")
			}
			for size := len(buf); size > 0; size /= 2 {
				if n, _ := unix.Write(fd, buf[:size]); n > 0 {
					last = time.Now()
				}
			}
			time.Sleep(time.Millisecond)
		}
	}
}

// TestManagedInterruptOnlyWhileLive: before the start step, once the start was
// judged not successful and once the session is done, the answer is that the
// holder writes none and the status says no; between them the key is written
// and the status says yes. An interrupt that waits for the lock while the start
// is judged writes nothing either.
func TestManagedInterruptOnlyWhileLive(t *testing.T) {
	prepared := func(t *testing.T) (serve.InjectConfig, func(partStart) error, partLaunch) {
		t.Helper()
		l := partLaunch{Journal: (&injCodes{}).journal}
		l.Inputs.Inputs.Runtime = injTested().Runtime
		steps, err := prepareInterrupt(&session.Config{}, l)
		if err != nil || steps.serve == nil || steps.start == nil {
			t.Fatalf("prepare: %v, a serve step %v, a start step %v", err, steps.serve != nil, steps.start != nil)
		}
		var ic serve.InjectConfig
		if err := steps.serve(&ic); err != nil {
			t.Fatal(err)
		}
		return ic, steps.start, l
	}
	off := func(t *testing.T, when string, ic serve.InjectConfig) {
		t.Helper()
		if ic.TakesInterrupt() {
			t.Errorf("%s the status says that the holder takes an interrupt", when)
		}
		if err := ic.Interrupter.Interrupt(context.Background()); !errors.Is(err, serve.ErrInterruptOff) {
			t.Errorf("%s the answer is %v, want %v", when, err, serve.ErrInterruptOff)
		}
	}
	on := func(t *testing.T, ic serve.InjectConfig, slave *os.File) {
		t.Helper()
		if !ic.TakesInterrupt() {
			t.Error("the status does not say that the holder takes an interrupt")
		}
		if err := ic.Interrupter.Interrupt(context.Background()); err != nil {
			t.Error(err)
		}
		intrWants(t, slave, "\x1b")
	}
	t.Run("until the start is judged", func(t *testing.T) {
		ic, start, l := prepared(t)
		off(t, "before the start", ic)
		s, slave := intrSession(t)
		stopped := make(chan struct{})
		if err := start(partStart{Session: s, Launch: l, Stopped: stopped}); err != nil {
			t.Fatal(err)
		}
		on(t, ic, slave)
		close(stopped)
		off(t, "after the start was judged", ic)
		intrWants(t, slave, "")
	})
	t.Run("until the session is done", func(t *testing.T) {
		ic, start, l := prepared(t)
		s, slave := intrSession(t)
		if err := start(partStart{Session: s, Launch: l, Stopped: make(chan struct{})}); err != nil {
			t.Fatal(err)
		}
		on(t, ic, slave)
		endSession(t, s, slave)
		off(t, "after the session", ic)
	})
	t.Run("judged while it waits", func(t *testing.T) {
		s, slave := intrSession(t)
		p, _, stopped := intrOn(s)
		release := intrHold(t, s)
		answer := make(chan error, 1)
		go func() { answer <- p.Interrupt(context.Background()) }()
		time.Sleep(50 * time.Millisecond) // it waits for the lock
		close(stopped)
		release()
		if err := <-answer; !errors.Is(err, serve.ErrInterruptOff) {
			t.Errorf("the answer is %v, want %v", err, serve.ErrInterruptOff)
		}
		intrWants(t, slave, "")
	})
}

// TestManagedInterruptRuntimes: every runtime of the tested table is on, also
// at a version the table does not have and with a launch that the send table
// refuses; an unknown and an empty runtime are off and give no interrupter. The
// configuration is not changed, and each start writes one journal word. The
// three bounds together are less than the server's time for an interrupt.
func TestManagedInterruptRuntimes(t *testing.T) {
	if sum := interruptWait + interruptWrite + interruptGap; sum >= serve.InterruptTimeout {
		t.Errorf("the bounds take %v, not less than the server's %v", sum, serve.InterruptTimeout)
	}
	type launch struct {
		runtime, version string
		on               bool
	}
	cases := []launch{{runtime: "unknown", version: injTested().Version}, {version: injTested().Version}}
	for _, e := range versions.Tested() {
		cases = append(cases, launch{e.Runtime, e.Version, true}, launch{e.Runtime, e.Version + ".1", true})
	}
	for _, c := range cases {
		t.Run(c.runtime+" "+c.version, func(t *testing.T) {
			if sendtable.Sendable(sendtable.SendKey{Runtime: c.runtime, Version: c.version}) == nil {
				t.Fatal("the send table takes the launch: the case proves nothing of it")
			}
			codes := &injCodes{}
			l := partLaunch{Inputs: sandboxstart.ManagedInputs{Inputs: sandboxstart.Inputs{Runtime: c.runtime, RuntimeVersion: c.version}}, Journal: codes.journal}
			hook := session.OSCHook{Cmd: fakePartOSC}
			cfg := session.Config{Role: "demo/lead", OSC: []session.OSCHook{hook}}
			steps, err := prepareInterrupt(&cfg, l)
			if err != nil || steps.start == nil || steps.end != nil {
				t.Fatalf("prepare: %v, a start step %v, an end step %v", err, steps.start != nil, steps.end != nil)
			}
			if cfg.Role != "demo/lead" || len(cfg.OSC) != 1 || cfg.OSC[0].Cmd != hook.Cmd {
				t.Errorf("the part changed the configuration: %+v", cfg)
			}
			var ic serve.InjectConfig
			if steps.serve != nil {
				if err := steps.serve(&ic); err != nil {
					t.Fatal(err)
				}
			}
			if (ic.Interrupter != nil) != c.on || (ic.TakesInterrupt != nil) != c.on || ic.Deliverer != nil || ic.TakesMessages != nil {
				t.Errorf("the service is given an interrupter %v and a status answer %v, want %v; a deliverer %v",
					ic.Interrupter != nil, ic.TakesInterrupt != nil, c.on, ic.Deliverer != nil)
			}
			if got := codes.got(); len(got) != 0 {
				t.Errorf("the prepare wrote the journal lines %q", got)
			}
			s, _ := partSession(t)
			if err := steps.start(partStart{Session: s, Launch: l, Stopped: make(chan struct{})}); err != nil {
				t.Fatal(err)
			}
			want := interruptNoRuntime
			if c.on {
				want = interruptOnWord
			}
			if got := codes.got(); !slices.Equal(got, []string{want}) {
				t.Errorf("the part's journal lines are %q, want the one line %q", got, want)
			}
		})
	}
}

// TestManagedInterruptFullRun: in a full run of a launch of a tested runtime
// that the send table refuses, the holder gives its service an interrupter and
// no deliverer. The status says yes only once the start was released, one
// interrupt reaches the lead's terminal as the one key, the journal has the
// part's one line, and the part is off after the end.
func TestManagedInterruptFullRun(t *testing.T) {
	r := captureRig(t, nil)
	journal := rigJournal(t, r)
	tested := injTested()
	r.writeInputs(func(inner map[string]any, m *managedprovision.Managed) {
		inner["runtime"], inner["runtime_version"] = tested.Runtime, tested.Version
		m.Agent.Argv = injKitArgv(m.Agent.Argv[0], m.Card.Provider.PermissionMode)
	})
	r.approveInputs()
	r.serving()
	ic := injServed(t, r)
	if ic.Interrupter == nil || ic.TakesInterrupt == nil {
		t.Fatal("the service was given no interrupter")
	}
	if ic.Deliverer != nil || ic.TakesMessages != nil {
		t.Error("the service was given a deliverer")
	}
	if ic.TakesInterrupt() {
		t.Error("before the release the status says that the holder takes an interrupt")
	}
	if err := ic.Interrupter.Interrupt(context.Background()); !errors.Is(err, serve.ErrInterruptOff) {
		t.Errorf("before the release the answer is %v, want %v", err, serve.ErrInterruptOff)
	}
	r.open(serve.ProvenAgreement)
	starterOf(t, r)
	injAwait(t, "the interrupt part on", ic.TakesInterrupt)
	r.stillServing()
	if err := ic.Interrupter.Interrupt(context.Background()); err != nil {
		t.Errorf("the interrupt: %v", err)
	}
	intrWants(t, r.slave, "\x1b")
	r.slave.Close()
	if code := r.ended(); code != exitOK {
		t.Errorf("exit %d, want %d", code, exitOK)
	}
	if ic.TakesInterrupt() {
		t.Error("after the end the status says that the holder takes an interrupt")
	}
	if err := ic.Interrupter.Interrupt(context.Background()); !errors.Is(err, serve.ErrInterruptOff) {
		t.Errorf("after the end the answer is %v, want %v", err, serve.ErrInterruptOff)
	}
	if got, want := intrLines(journal.text(t)), []string{"ataniq-holder: part-interrupt: " + interruptOnWord}; !slices.Equal(got, want) {
		t.Errorf("the part's journal lines are %q, want %q", got, want)
	}
}
