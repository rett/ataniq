//go:build linux

package main

import (
	"bytes"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/activation"
	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/serve"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/leadlifecycle"
	"ataniq/internal/leadunit"
)

// The tests of the seam of the optional parts (managed_seam_linux.go). Each
// fake part runs in a released managed start of the serve rig, in place of the
// build's own parts, and the case's step fails, panics or never returns: the
// start goes on, the exit status and the holder's output are those of a holder
// without the part, the holder ends within its bounds, and the event log holds
// the part's one line. The canary build refuses the managed command line
// before it reads anything, so the cases there have nothing to run.

// fakePartOSC is the command number of the fake part's hook: one the pane
// does not know.
const fakePartOSC = 7777

// The behaviours of a fake part's step.
const (
	stepFails  = "fails"
	stepPanics = "panics"
	stepBlocks = "blocks"
)

// fakePart is a part that records its steps, in the rig's order of calls too,
// and acts as its mode says at a step.
type fakePart struct {
	r       *srig
	mode    map[string]string
	release chan struct{} // closed at the test's end: a blocked step returns

	mu     sync.Mutex
	steps  []string
	start  partStart
	ended  time.Time
	cutoff time.Time
}

func newFakePart(t *testing.T, r *srig, mode map[string]string) *fakePart {
	p := &fakePart{r: r, mode: mode, release: make(chan struct{})}
	t.Cleanup(func() { close(p.release) })
	return p
}

func (p *fakePart) record(step string) {
	p.mu.Lock()
	p.steps = append(p.steps, step)
	p.mu.Unlock()
	p.r.note("part " + step)
}

func (p *fakePart) taken() []string { p.mu.Lock(); defer p.mu.Unlock(); return slices.Clone(p.steps) }

func (p *fakePart) act(step string) error {
	switch p.mode[step] {
	case stepFails:
		return errors.New("the fake part fails at " + step)
	case stepPanics:
		panic("the fake part panics at " + step)
	case stepBlocks:
		<-p.release
	}
	return nil
}

// part is the fake as a managed part. Its prepare adds its hook to the copy
// before it acts, so a prepare that does not succeed shows whether the copy
// was dropped.
func (p *fakePart) part() managedPart {
	return managedPart{name: "fake", prepare: func(cfg *session.Config, l partLaunch) (partSteps, error) {
		p.record("prepare")
		cfg.OSC = append(cfg.OSC, session.OSCHook{Cmd: fakePartOSC, Fn: func([]byte) ([]byte, bool) { return nil, false }})
		if err := p.act("prepare"); err != nil {
			return partSteps{}, err
		}
		return partSteps{
			serve: func(*serve.InjectConfig) error { p.record("serve"); return p.act("serve") },
			start: func(st partStart) error {
				p.record("start")
				p.mu.Lock()
				p.start = st
				p.mu.Unlock()
				return p.act("start")
			},
			end: func(deadline time.Time) {
				p.record("end")
				p.mu.Lock()
				p.cutoff = deadline
				p.mu.Unlock()
				_ = p.act("end")
				p.mu.Lock()
				p.ended = time.Now()
				p.mu.Unlock()
			},
		}, nil
	}}
}

// withParts makes parts the build's parts for the test.
func withParts(t *testing.T, parts ...managedPart) {
	old := managedParts
	managedParts = parts
	t.Cleanup(func() { managedParts = old })
}

// seamRig is a serve rig whose start the fake RunHolder releases, with the
// fake part as the only part. It is nil under the canary tag.
func seamRig(t *testing.T, mode map[string]string) (*srig, *fakePart) {
	t.Helper()
	f := newMFix(t)
	if f.underTag(f.lineArgs()...) {
		return nil, nil
	}
	r := newSRig(t, f)
	r.start, r.serveEndsWithSession = releaseStart, true
	p := newFakePart(t, r, mode)
	withParts(t, p.part())
	return r, p
}

// releasedRun runs the rig's holder through a released start to the end of
// its terminal, and requires exit 0 and no output: the end of a holder that
// has no part.
func releasedRun(t *testing.T, r *srig) {
	t.Helper()
	r.serving()
	r.open(serve.ProvenAgreement)
	starter := starterOf(t, r)
	r.stillServing()
	if _, err := starter.Write([]byte{1}); err != nil {
		t.Fatalf("the starter's connection is closed while the terminal lives: %v", err)
	}
	r.slave.Close()
	r.endedWith(exitOK, "", "")
}

// starterOf waits, for at most 20 s, for the starter's connection that the
// rig's released start hands over, and fails the test when the holder ends
// first or the start is not released in that time.
func starterOf(t *testing.T, r *srig) net.Conn {
	t.Helper()
	select {
	case c := <-r.started:
		return c
	case c := <-r.exit:
		t.Fatalf("the holder ended with %d before the start was released: %q", c, r.stderr())
	case <-time.After(20 * time.Second):
		t.Fatal("the start was not released")
	}
	return nil
}

// partLines are the reasons of the event lines of the fake part.
func partLines(r *srig) []string {
	var out []string
	for _, e := range r.events() {
		if e.Event == eventlog.EventState && e.State == partStatePrefix+"fake" {
			out = append(out, e.Reason)
		}
	}
	return out
}

// hasFakeHook says the session's configuration holds the fake part's hook.
func hasFakeHook(r *srig) bool {
	c := r.sessionConfig()
	return c != nil && slices.ContainsFunc(c.OSC, func(h session.OSCHook) bool { return h.Cmd == fakePartOSC })
}

// TestManagedSeamStepsInOrder: a part that succeeds takes its four steps in
// order, each where the seam says: prepare before the session starts, with its
// hook in the session's configuration; serve before the service is made; start
// after RunHolder released, with the session, the service and the launch; end
// once the session is done, with a deadline of partEndWait. Nothing of it
// shows in the holder's output or its exit status.
func TestManagedSeamStepsInOrder(t *testing.T) {
	r, p := seamRig(t, nil)
	if r == nil {
		return
	}
	releasedRun(t, r)
	if got, want := p.taken(), []string{"prepare", "serve", "start", "end"}; !slices.Equal(got, want) {
		t.Fatalf("the part took %v, want %v", got, want)
	}
	calls := r.calls()
	at := func(s string) int { return slices.Index(calls, s) }
	if !(at("part prepare") < at("newServer") && at("part serve") < at("newServer") && at("RunHolder") < at("part start")) {
		t.Errorf("the calls were %v", calls)
	}
	if !hasFakeHook(r) {
		t.Error("the session's configuration does not hold the hook the part added")
	}
	p.mu.Lock()
	st, cutoff, ended := p.start, p.cutoff, p.ended
	p.mu.Unlock()
	if st.Session == nil || st.Server == nil || st.Launch.Record.LaunchIntent != r.base.LaunchIntent || st.Launch.Layout.RecordingsDir == "" ||
		st.Launch.Root != r.root || st.Launch.Note == nil || st.Launch.Activation.Digest != r.digest {
		t.Errorf("start was given %+v", st)
	}
	if !isClosed(st.Session.Done()) {
		t.Error("the session is not done after the end")
	}
	if st.Stopped == nil || isClosed(st.Stopped) {
		t.Error("a start step that succeeded was not given an open Stopped")
	}
	if d := cutoff.Sub(ended); cutoff.IsZero() || d < 0 || d > partEndWait {
		t.Errorf("end was given the deadline %v, %v after it returned", cutoff, d)
	}
	if lines := partLines(r); len(lines) != 0 {
		t.Errorf("the event log holds the part's lines %v", lines)
	}
}

// TestManagedSeamNote: a part's own line is one event line of its state with
// its code word.
func TestManagedSeamNote(t *testing.T) {
	r, _ := seamRig(t, nil)
	if r == nil {
		return
	}
	withParts(t, managedPart{name: "fake", prepare: func(cfg *session.Config, l partLaunch) (partSteps, error) {
		l.Note("prepared")
		return partSteps{start: func(st partStart) error { st.Launch.Note("started"); return nil }}, nil
	}})
	releasedRun(t, r)
	if got, want := partLines(r), []string{"prepared", "started"}; !slices.Equal(got, want) {
		t.Errorf("the part's lines are %v, want %v", got, want)
	}
}

// journalSocket is a holder's standard error that is a socket, as the
// journal's stream is, so that the parts' journal lines (partSend) are sent.
// The test reads what came through it.
type journalSocket struct {
	w       *os.File
	buf     syncBuf
	done    chan struct{}
	flushes int
}

// newJournalSocket makes a socket pair and reads its other end until the
// test ends.
func newJournalSocket(t *testing.T) *journalSocket {
	t.Helper()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	j := &journalSocket{w: os.NewFile(uintptr(fds[0]), "journal"), done: make(chan struct{})}
	rd := os.NewFile(uintptr(fds[1]), "journal-reader")
	go func() {
		defer close(j.done)
		b := make([]byte, 4096)
		for {
			n, err := rd.Read(b)
			j.buf.Write(b[:n])
			if err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() { j.w.Close(); <-j.done; rd.Close() })
	return j
}

// journalFlush starts the line the test sends, numbered, so that what came
// before it has been read once it is. A line of the holder may come after it.
const journalFlush = "\x00flush "

// text returns what came through the socket so far, without the test's own
// lines: it sends a new journalFlush line and waits, for at most 10 s, until
// it was read. Only the test's goroutine calls it.
func (j *journalSocket) text(t *testing.T) string {
	t.Helper()
	j.flushes++
	mark := journalFlush + strconv.Itoa(j.flushes) + "\n"
	if _, err := j.w.Write([]byte(mark)); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if s := j.buf.String(); strings.Contains(s, mark) {
			var b strings.Builder
			for line := range strings.Lines(s) {
				if !strings.HasPrefix(line, journalFlush) {
					b.WriteString(line)
				}
			}
			return b.String()
		}
	}
	t.Fatal("the journal's socket was not read")
	return ""
}

// rigJournal gives the rig's holder a journal socket as its standard error.
// Call it before the rig begins; the holder's output is then in the socket,
// not in the rig's stderr.
func rigJournal(t *testing.T, r *srig) *journalSocket {
	t.Helper()
	j := newJournalSocket(t)
	inner := r.mfix.tweak
	r.mfix.tweak = func(d *deps) {
		if inner != nil {
			inner(d)
		}
		d.stderr = j.w
	}
	return j
}

// TestManagedSeamJournal: a part's journal line is one send on a holder's
// standard error that is a socket, with the part's own name, its code word and
// its counts in key order; a code or a key that is not a code word, or a line
// longer than partLineMax, is written as bad-line and never as given; a
// standard error that is not a file, or is a pipe, gets no byte. On a socket
// whose reader never reads, the sends return at once once it is full, and the
// reader gets whole lines only. In a released start each of two parts writes under its own name, from
// its prepare and from its start, and the exit status is the one without the
// parts.
func TestManagedSeamJournal(t *testing.T) {
	sock := newJournalSocket(t)
	j := partJournal(holderOut{sock.w})
	j("fake", "recording", map[string]uint64{"segments": 2, "bytes": 1024, "bytes-per-hour": 7})
	j("fake", "ended", nil)
	j("fake", "Not A Word", map[string]uint64{"bytes": 1})
	j("fake", "recording", map[string]uint64{"/tmp/x": 1})
	j("fake", "", nil)
	j("fake", strings.Repeat("a", partWordMax+1), nil)
	long := map[string]uint64{}
	for i := range 40 {
		long["key-"+strconv.Itoa(i)] = ^uint64(0)
	}
	j("fake", "recording", long) // over partLineMax: 40 counts of 27 bytes and more
	j("Fake Name", "recording", nil)
	want := "ataniq-holder: part-fake: recording bytes=1024 bytes-per-hour=7 segments=2\n" +
		"ataniq-holder: part-fake: ended\n" +
		"ataniq-holder: part-fake: bad-line\n" +
		"ataniq-holder: part-fake: bad-line\n" +
		"ataniq-holder: part-fake: bad-line\n" +
		"ataniq-holder: part-fake: bad-line\n" +
		"ataniq-holder: part-fake: bad-line\n" +
		"ataniq-holder: part-bad-line\n"
	if got := sock.text(t); got != want {
		t.Errorf("the journal holds\n%s\nwant\n%s", got, want)
	}
	var buf bytes.Buffer
	partJournal(holderOut{&buf})("fake", "recording", nil)
	if buf.Len() != 0 {
		t.Errorf("a standard error that is not a file got %q", buf.String())
	}
	t.Run("a full socket", journalFullSocket)
	t.Run("a pipe", func(t *testing.T) {
		pr, pw, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer pr.Close()
		partJournal(holderOut{pw})("fake", "recording", map[string]uint64{"bytes": 1})
		pw.Close()
		if got, err := io.ReadAll(pr); err != nil || len(got) != 0 {
			t.Errorf("a pipe as standard error got %q: %v", got, err)
		}
	})

	r, _ := seamRig(t, nil)
	if r == nil {
		return
	}
	journal := rigJournal(t, r)
	part := func(name string) managedPart {
		return managedPart{name: name, prepare: func(cfg *session.Config, l partLaunch) (partSteps, error) {
			l.Journal("prepared", nil)
			return partSteps{start: func(st partStart) error {
				st.Launch.Journal("started", map[string]uint64{"n": 1})
				return nil
			}}, nil
		}}
	}
	withParts(t, part("fake"), part("other"))
	r.serving()
	r.open(serve.ProvenAgreement)
	starterOf(t, r)
	r.stillServing()
	r.slave.Close()
	if code := r.ended(); code != exitOK {
		t.Errorf("exit %d, want %d; the journal %q", code, exitOK, journal.text(t))
	}
	lines := strings.Split(strings.TrimSuffix(journal.text(t), "\n"), "\n")
	slices.Sort(lines)
	if want := []string{
		"ataniq-holder: part-fake: prepared",
		"ataniq-holder: part-fake: started n=1",
		"ataniq-holder: part-other: prepared",
		"ataniq-holder: part-other: started n=1",
	}; !slices.Equal(lines, want) {
		t.Errorf("the journal holds %q, want %q", lines, want)
	}
	if r.stderr() != "" {
		t.Errorf("the rig's stderr holds %q", r.stderr())
	}
	if got := partLines(r); len(got) != 0 {
		t.Errorf("the event log holds the part's lines %v", got)
	}
}

// journalFullSocket: on a socket with the smallest send buffer, whose reader
// does not read until the sends are over, a run of journal lines returns at
// once although the socket is full after a few lines (a send that waited
// would wait for ever), the lines that did not fit are dropped, and what the
// reader gets is whole lines, in the order sent.
func journalFullSocket(t *testing.T) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.SetsockoptInt(fds[0], syscall.SOL_SOCKET, syscall.SO_SNDBUF, 1); err != nil {
		t.Fatal(err)
	}
	w := os.NewFile(uintptr(fds[0]), "journal")
	rd := os.NewFile(uintptr(fds[1]), "journal-reader")
	// Closing the reader ends a send that waits, should one wait.
	defer rd.Close()
	const sends = 2000
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		j := partJournal(holderOut{w})
		for i := range sends {
			j("fake", "recording", map[string]uint64{"n": uint64(i), "bytes-per-hour": 1 << 40})
		}
	}()
	select {
	case <-sent:
	case <-time.After(2 * time.Second):
		t.Fatal("the sends on a full socket did not return within 2 s")
	}
	w.Close()
	got, err := io.ReadAll(rd)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) == 0 || got[len(got)-1] != '\n' {
		t.Fatalf("the reader got %d bytes, which do not end a line", len(got))
	}
	lines := strings.Split(strings.TrimSuffix(string(got), "\n"), "\n")
	if len(lines) >= sends {
		t.Fatalf("all %d lines fitted: the socket was never full", len(lines))
	}
	last := -1
	for _, l := range lines {
		n, ok := strings.CutPrefix(l, "ataniq-holder: part-fake: recording bytes-per-hour="+strconv.FormatUint(1<<40, 10)+" n=")
		i, err := strconv.Atoi(n)
		if !ok || err != nil || i <= last {
			t.Fatalf("the reader got the line %q after the line of %d", l, last)
		}
		last = i
	}
}

// seamCase is one step's misbehaviour: the steps the part takes, and its line.
type seamCase struct {
	step, how string
	taken     []string
	line      string
}

// seamCases are the cases of one step.
func seamCases(step string, taken []string) []seamCase {
	out := []seamCase{}
	for _, how := range []string{stepFails, stepPanics, stepBlocks} {
		word := map[string]string{stepFails: partFailed, stepPanics: partPanicked, stepBlocks: partLate}[how]
		out = append(out, seamCase{step: step, how: how, taken: taken, line: step + "-" + word})
	}
	return out
}

// runSeamCase runs one case through a released start.
func runSeamCase(t *testing.T, c seamCase) {
	r, p := seamRig(t, map[string]string{c.step: c.how})
	if r == nil {
		return
	}
	begun := time.Now()
	releasedRun(t, r)
	if c.step == "end" && c.how == stepBlocks {
		// The holder returned while the end still blocks, within its bound
		// and a margin for a loaded host.
		if d := time.Since(begun); d > 10*time.Second {
			t.Errorf("the holder took %v", d)
		}
	}
	if got := p.taken(); !slices.Equal(got, c.taken) {
		t.Errorf("the part took %v, want %v", got, c.taken)
	}
	if got := partLines(r); !slices.Equal(got, []string{c.line}) {
		t.Errorf("the part's lines are %v, want %q", got, c.line)
	}
	if c.step == "prepare" && hasFakeHook(r) {
		t.Error("the hook of a prepare that did not succeed is in the session's configuration")
	}
	if c.step != "prepare" && !hasFakeHook(r) {
		t.Error("the hook of a prepare that succeeded is not in the session's configuration")
	}
	if c.step == "start" {
		// The seam closed the step's Stopped before it wrote the line.
		p.mu.Lock()
		stopped := p.start.Stopped
		p.mu.Unlock()
		if stopped == nil || !isClosed(stopped) {
			t.Error("the Stopped of a start step that did not succeed is not closed")
		}
	}
}

// TestManagedSeamPrepare: a prepare that fails, panics or never returns
// neither refuses nor delays the start: the session starts without what it
// added, the part takes no other step, and the exit status is 0.
func TestManagedSeamPrepare(t *testing.T) {
	for _, c := range seamCases("prepare", []string{"prepare"}) {
		t.Run(c.how, func(t *testing.T) { runSeamCase(t, c) })
	}
}

// TestManagedSeamServe: a serve that fails, panics or never returns does not
// keep the service from being made; the part takes its end and no start.
func TestManagedSeamServe(t *testing.T) {
	for _, c := range seamCases("serve", []string{"prepare", "serve", "end"}) {
		t.Run(c.how, func(t *testing.T) { runSeamCase(t, c) })
	}
}

// TestManagedSeamStart: a start that fails, panics or never returns changes
// nothing of the released lead's run or its end; the part takes its end.
func TestManagedSeamStart(t *testing.T) {
	for _, c := range seamCases("start", []string{"prepare", "serve", "start", "end"}) {
		t.Run(c.how, func(t *testing.T) { runSeamCase(t, c) })
	}
}

// TestManagedSeamEnd: an end that panics or never returns does not change the
// exit status, and the holder returns at the latest at its deadline. An end
// has no error to fail with: the fails case is an end that returns, with no
// line.
func TestManagedSeamEnd(t *testing.T) {
	for _, c := range seamCases("end", []string{"prepare", "serve", "start", "end"}) {
		if c.how == stepFails {
			continue
		}
		t.Run(c.how, func(t *testing.T) { runSeamCase(t, c) })
	}
}

// TestManagedSeamRefusedStart: a refused start takes no start step, the part
// still ends, and the refusal is the holder's as without the part.
func TestManagedSeamRefusedStart(t *testing.T) {
	r, p := seamRig(t, nil)
	if r == nil {
		return
	}
	r.start = nil // the rig's RunHolder refuses gate-silent
	r.serving()
	r.open(serve.ProvenAgreement)
	r.endedWith(exitRefuse, codeStartRefused, "gate-silent")
	if got, want := p.taken(), []string{"prepare", "serve", "end"}; !slices.Equal(got, want) {
		t.Errorf("the part took %v, want %v", got, want)
	}
}

// TestManagedSeamStoppedStart: a stop signal after the release ends the lead
// as without the part, and an end that never returns does not keep the holder.
func TestManagedSeamStoppedStart(t *testing.T) {
	r, p := seamRig(t, map[string]string{"end": stepBlocks})
	if r == nil {
		return
	}
	r.serving()
	r.open(serve.ProvenAgreement)
	starterOf(t, r)
	r.stillServing()
	r.signal(syscall.SIGTERM)
	r.endedWith(exitOK, "", "")
	if got := partLines(r); !slices.Equal(got, []string{"end-" + partLate}) {
		t.Errorf("the part's lines are %v", got)
	}
	if got, want := p.taken(), []string{"prepare", "serve", "start", "end"}; !slices.Equal(got, want) {
		t.Errorf("the part took %v, want %v", got, want)
	}
}

// TestManagedSeamBoundedSteps: the waits of the seam, without a holder. Steps
// run together share one deadline, each word is its step's, and a step that
// never returns is late at the deadline.
func TestManagedSeamBoundedSteps(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	begun := time.Now()
	words := boundedSteps(begun.Add(50*time.Millisecond), []func() error{
		func() error { return nil },
		func() error { return errors.New("fails") },
		func() error { panic("panics") },
		func() error { <-block; return nil },
		func() error { <-block; return nil },
	})
	if want := []string{"", partFailed, partPanicked, partLate, partLate}; !slices.Equal(words, want) {
		t.Errorf("the words are %q, want %q", words, want)
	}
	if d := time.Since(begun); d > 5*time.Second {
		t.Errorf("the steps took %v", d)
	}
}

// finalRecordRoom is the part of the stop time that the holder's waits leave
// for the session's final record and the closes, at the least.
const finalRecordRoom = 500 * time.Millisecond

// TestManagedSeamStopBudget: the holder's waits on the stop path, the parts'
// end among them, leave finalRecordRoom of the stop time, whoever stops the
// unit (systemd by TimeoutStopSec, the daemon by leadlifecycle.TermWait). A
// stop signal that comes during the start steps is taken only after their
// wait (partStepWait), so each path begins with it. Then a live terminal: the
// wait for its stream (the final record is written after it), the wait for
// the start-end line after the session's close, then the parts' end. An ended
// terminal: the wait for the service, the two waits for the start-end line,
// then the parts' end. The prepare and serve steps, which run before the
// start is released, are not on that path.
func TestManagedSeamStopBudget(t *testing.T) {
	var stop time.Duration
	for _, p := range leadunit.FixedProperties() {
		if p.Name == "TimeoutStopSec" {
			var err error
			if stop, err = time.ParseDuration(p.Value); err != nil {
				t.Fatal(err)
			}
		}
	}
	if stop <= 0 {
		t.Fatal("the unit has no TimeoutStopSec")
	}
	limit := min(stop, leadlifecycle.TermWait)
	live := partStepWait + managedStreamWait + startEndWait + partEndWait
	ended := partStepWait + serveReturnWait + 2*startEndWait + partEndWait
	if worst := max(live, ended); worst+finalRecordRoom > limit {
		t.Errorf("the waits on the stop path take %v (a live terminal %v, an ended one %v), "+
			"leaving %v of a stop time of %v (unit) and %v (daemon), less than the final record's %v",
			worst, live, ended, limit-worst, stop, leadlifecycle.TermWait, finalRecordRoom)
	}
}

// partNamePattern is the form of a part's name.
var partNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// TestManagedSeamNames: the build's parts have names of the form, each once,
// and each has a prepare step.
func TestManagedSeamNames(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range managedParts {
		if !partNamePattern.MatchString(p.name) || seen[p.name] || p.prepare == nil {
			t.Errorf("the part %q is not named of the form, is named twice or has no prepare step", p.name)
		}
		seen[p.name] = true
	}
}

// TestManagedSeamReleaseClosure holds that a build without the dev launch tag,
// the release build among them, holds no optional part: in this test binary,
// when it is not a dev launch build, the list is empty; and, in every build,
// each file of the command that appends to managedParts is a file the go
// command leaves out of the untagged build and of the canary build, by go list
// offline, on the pattern of TestImportGuard.
func TestManagedSeamReleaseClosure(t *testing.T) {
	if !devLaunchStamp(activation.Verified{}).DevLaunchMode && len(managedParts) != 0 {
		t.Errorf("this build without the dev launch tag has the parts %d", len(managedParts))
	}
	adders := partAdders(t)
	for _, tags := range [][]string{nil, {"-tags", canaryTagName}} {
		files := goFilesOf(t, tags)
		for _, a := range adders {
			if slices.Contains(files, a) {
				t.Errorf("the build with the flags %q holds %s, which adds a part", tags, a)
			}
		}
	}
	for _, a := range partAddersWanted {
		if !slices.Contains(adders, a) {
			t.Errorf("%s does not add a part: the check above proves nothing of it", a)
		}
		if !slices.Contains(goFilesOf(t, []string{"-tags", devLaunchTagName}), a) {
			t.Errorf("the dev launch build does not hold %s", a)
		}
	}
}

// The tags the closure test names.
const (
	canaryTagName    = "ataniq_canary"
	devLaunchTagName = "ataniq_devlaunch"
)

// partAddersWanted are the files that must add a part, so that the closure
// test is not empty: the file whose one init adds the dev launch build's
// parts, the capture, the inject, the interrupt and the record part, in their
// order.
var partAddersWanted = []string{"managed_inject_linux.go"}

// partAdders lists the non-test Go files of the command that assign to
// managedParts.
func partAdders(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		ast.Inspect(f, func(n ast.Node) bool {
			if as, ok := n.(*ast.AssignStmt); ok {
				for _, l := range as.Lhs {
					if id, ok := l.(*ast.Ident); ok && id.Name == "managedParts" {
						found = true
					}
				}
			}
			return !found
		})
		if found {
			out = append(out, name)
		}
	}
	return out
}

// goFilesOf lists the Go files of the command's package in the build of the
// flags, by go list offline.
func goFilesOf(t *testing.T, flags []string) []string {
	t.Helper()
	args := append(append([]string{"list"}, flags...), "-f", `{{join .GoFiles " "}}`, ".")
	cmd := exec.Command(guardGoTool(t), args...)
	cmd.Env = guardGoEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
	}
	files := strings.Fields(string(out))
	if !slices.Contains(files, "managed_seam_linux.go") {
		t.Fatalf("go %s lists %q, without the seam", strings.Join(args, " "), files)
	}
	return files
}
