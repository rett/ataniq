//go:build linux

package main

// The optional parts of a managed session: the one extension point of
// serveManaged (managed_serve_linux.go) for what a build adds to a released
// managed lead, such as the status-report hook or a recorder. A part lives in
// a build-tagged file of its own, and one init of a build-tagged file appends
// the build's parts to managedParts in their one fixed order (for the dev
// launch build, managed_inject_linux.go); no later part edits
// managed_serve_linux.go. The untagged and canary builds add none, so their
// list is empty and none of this runs there (TestManagedSeamReleaseClosure
// holds that the release binary holds no part).
//
// Each part has four steps, run in this order for one launch:
//
//  1. prepare, before session.Start: it is given a copy of the session's
//     configuration and the launch facts, may add OSC hooks to the copy (a
//     session takes no hook later), wrap those that are there or make the
//     session keep recent rows, and returns
//     the part's other three steps for this launch. The copy becomes the
//     configuration only when prepare returned nil in time;
//  2. serve, once before the attach and control service is made: it may fill
//     a copy of the service's injection seam (serve.InjectConfig), which the
//     service reads only at its making, and the copy is taken only when serve
//     returned nil in time. A part never sees the rest of the service's
//     configuration, the launch's secret among it;
//  3. start, once the start sequence released the start: it is given the
//     session, the service (what a part needs of it, partServer) and the
//     launch facts;
//  4. end, on every path once prepare succeeded, after the session is closed
//     and before the event log is: it is given the deadline it must keep.
//
// No optional part may refuse or delay a start, change the exit status or
// outlive the stop budget. So each step runs in a goroutine of its own, with a
// recovered panic, and the holder waits for it at most partStepWait (prepare
// and serve, the parts one after the other under one deadline; start, the
// parts together) or until the deadline of partEndWait (end, the parts
// together). A step that fails, panics or is late is one event line, the state
// part-<name> with the reason <step>-failed, <step>-panicked or <step>-late,
// and never the error's text; the lead runs on. A part whose prepare did not
// succeed takes no other step; one whose serve or start did not takes no later
// step but its end, and a start step's own partStart.Stopped is closed then. A
// part's own lines (partLaunch.Note) are event lines of the same state with a
// code word of the part's as the reason. A part whose lines must outlive the
// launch folder, where the event log is, writes them to the holder's journal
// instead (partLaunch.Journal): the part's name, a code word and counts only.

import (
	"errors"
	"maps"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/activation"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/hostlayout"
	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadholder/serve"
	"ataniq/internal/leadholder/session"
)

// managedParts are the optional parts of a managed session, in the order the
// one init that appends them gives. Only a build-tagged file appends to it.
var managedParts []managedPart

// managedPart is one optional part of a managed session.
type managedPart struct {
	// name is the part's code word in the event log: lower-case letters,
	// digits and hyphens, unique in the list.
	name string
	// prepare is step 1. It returns the part's other steps for this launch.
	prepare func(cfg *session.Config, l partLaunch) (partSteps, error)
}

// partSteps are the steps 2 to 4 of a part for one launch. Each may be nil.
type partSteps struct {
	serve func(*serve.InjectConfig) error
	start func(partStart) error
	end   func(deadline time.Time)
}

// partLaunch is what a part is told of its launch. It carries no secret.
type partLaunch struct {
	Record     launchrec.Verified
	Activation activation.Verified
	Inputs     sandboxstart.ManagedInputs
	// Root is the prefix of every host-layout path, "" in production, and
	// Layout the build's layout.
	Root   string
	Layout hostlayout.Layout
	// Note writes one event line of the part, the state part-<name> with
	// code as its reason. code is a code word and never a path or a value
	// that was read. It may be called from any goroutine; once the event log
	// is closed it writes nothing.
	Note func(code string)
	// Journal writes one line of the part to the holder's journal, which
	// outlives the launch folder: the part's name, the code word and the
	// counts in key order, as
	//
	//	ataniq-holder: part-<name>: <code> <key>=<value> ...
	//
	// code and each key are code words (lower-case letters, digits and
	// hyphens), and each value is decimal. It never carries a path or a
	// value that was read. A line whose code or a key is not a code word, or
	// that is longer than partLineMax, is not written as given: the line is
	// the fixed word bad-line, without counts. The line is one send on the holder's standard error that does
	// not wait (partSend): it is dropped when standard error is not a socket,
	// as the journal's stream is, or has no room, so it never delays the
	// holder and never mixes into the holder's own output elsewhere. It may
	// be called from any goroutine, also once the event log is closed.
	Journal func(code string, counts map[string]uint64)
}

// partServer is what a part may use of the attach and control service: its
// recorder attach (serve.Server.Record).
type partServer interface {
	Record(net.Conn) error
}

// partStart is what step 3 is given.
type partStart struct {
	Session *session.Session
	Server  partServer
	Launch  partLaunch
	// Stopped is closed once the holder judged this start step failed,
	// panicked or late, before it writes the line that says so; nothing
	// else closes it. A step the holder left running past its wait goes on
	// in its goroutine, so a part that turns something on in its start reads
	// Stopped, without waiting, wherever it acts on that.
	Stopped <-chan struct{}
}

// The bounds of the steps. They are small beside the stop budget of 2 s
// (TestManagedSeamStopBudget). A stop signal that comes during the start
// steps is taken once they have returned or their wait (partStepWait) is
// over. Then the end of a released start takes, for a terminal that still
// lives, at most managedStreamWait and one wait of startEndWait, and for one
// that has ended, at most serveReturnWait and two waits of startEndWait; in
// either case partEndWait follows. So the worst is partStepWait,
// managedStreamWait, startEndWait and partEndWait: 1.45 s of the 2 s.
//
// partStepWait is the longest the holder waits, in all, for the prepare steps
// and again for the serve steps and for the start steps. Of these only the
// start steps' wait is on the stop path. It is a variable only so that a test
// of a part's whole run may raise it on a loaded host; nothing else sets it.
var partStepWait = 100 * time.Millisecond

// partEndWait is the longest the holder waits for the end steps.
const partEndWait = 250 * time.Millisecond

// partEndDeadline is the wait of the end steps: partEndWait. It is a variable
// only so that a test of a part's whole run may raise it on a loaded host;
// nothing else sets it.
var partEndDeadline = partEndWait

// The words of a step that did not succeed.
const (
	partFailed   = "failed"
	partPanicked = "panicked"
	partLate     = "late"
)

// partStatePrefix starts the state of a part's event lines, and the part's
// name in its journal lines.
const partStatePrefix = "part-"

// partBadLine is the journal line of a part whose code or a key of whose
// counts is not a code word, in place of what it gave.
const partBadLine = "bad-line"

// partWordMax is the longest code word of a journal line.
const partWordMax = 64

// partLineMax is the longest text of a journal line after the holder's
// prefix. A send of a line this short on a Unix stream socket is one buffer
// of the socket, sent whole or not at all, whatever send buffer the stream
// has (Linux keeps it at 4608 bytes at least and sends up to half of it less
// 64 bytes in one buffer), so a send that finds too little room never cuts a
// line.
const partLineMax = 1024

// sessionParts are the parts of one launch whose prepare succeeded.
type sessionParts struct {
	launch  partLaunch
	note    func(name, code string)
	journal func(name, code string, counts map[string]uint64)
	live    []*livePart
}

type livePart struct {
	name  string
	steps partSteps
	// stopped is set once a step after prepare did not succeed: the part
	// takes no later step but its end.
	stopped bool
}

// partNote is the note of the parts of a launch: one event line in log.
func partNote(log *eventlog.Log, role, epoch string) func(name, code string) {
	return func(name, code string) {
		_ = log.Append(eventlog.KindHolder, eventlog.EventState, eventlog.Fields{Role: role, Epoch: epoch, State: partStatePrefix + name, Reason: code})
	}
}

// partJournal is the journal of the parts of a launch: one line of the
// holder's journal in out, of the form that partLaunch.Journal names, sent by
// partSend.
func partJournal(out holderOut) func(name, code string, counts map[string]uint64) {
	return func(name, code string, counts map[string]uint64) {
		partSend(out, "ataniq-holder: "+partJournalLine(name, code, counts)+"\n")
	}
}

// partSend sends line as one message on out's stream when it is a file, with
// MSG_DONTWAIT and MSG_NOSIGNAL, as the optional dev lines are sent
// (tryDevJournalText). It is dropped when the stream is not a file or not a
// socket, or when the send fails, and never waits.
func partSend(out holderOut, line string) {
	f, ok := out.w.(*os.File)
	if !ok {
		return
	}
	raw, err := f.SyscallConn()
	if err != nil {
		return
	}
	msg := []byte(line)
	_ = raw.Control(func(fd uintptr) {
		_ = unix.Sendmsg(int(fd), msg, nil, nil, unix.MSG_DONTWAIT|unix.MSG_NOSIGNAL)
	})
}

// partJournalLine is the text of a part's journal line, after the holder's
// prefix: part-<name>: then the code and the counts in key order, or the
// fixed word partBadLine when the code or a key is not a code word or the
// text would be longer than partLineMax. A name that is not one gives
// part-bad-line alone.
func partJournalLine(name, code string, counts map[string]uint64) string {
	if !partCodeWord(name) {
		return partStatePrefix + partBadLine
	}
	head := partStatePrefix + name + ": "
	keys := slices.Sorted(maps.Keys(counts))
	if !partCodeWord(code) || slices.ContainsFunc(keys, func(k string) bool { return !partCodeWord(k) }) {
		return head + partBadLine
	}
	var b strings.Builder
	b.WriteString(head)
	b.WriteString(code)
	for _, k := range keys {
		b.WriteString(" " + k + "=" + strconv.FormatUint(counts[k], 10))
	}
	if b.Len() > partLineMax {
		return head + partBadLine
	}
	return b.String()
}

// partCodeWord says s is a code word of a journal line: 1 to partWordMax
// lower-case letters, digits and hyphens.
func partCodeWord(s string) bool {
	if s == "" || len(s) > partWordMax {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// prepareParts runs step 1 of each part on cfg, one after the other under one
// deadline, and returns the parts that succeeded. note writes a part's event
// lines and journal its journal lines.
func prepareParts(parts []managedPart, cfg *session.Config, l partLaunch, note func(name, code string), journal func(name, code string, counts map[string]uint64)) *sessionParts {
	// Each step is given the note and the journal of its own part.
	l.Note, l.Journal = nil, nil
	s := &sessionParts{launch: l, note: note, journal: journal}
	deadline := time.Now().Add(partStepWait)
	for _, p := range parts {
		pl := l
		name := p.name
		pl.Note = func(code string) { note(name, code) }
		pl.Journal = func(code string, counts map[string]uint64) { journal(name, code, counts) }
		cp := *cfg
		cp.OSC = slices.Clone(cfg.OSC)
		var steps partSteps
		word := boundedStep(deadline, func() error {
			if p.prepare == nil {
				return errNoStep
			}
			var err error
			steps, err = p.prepare(&cp, pl)
			return err
		})
		if word != "" {
			note(name, "prepare-"+word)
			continue
		}
		*cfg = cp
		s.live = append(s.live, &livePart{name: name, steps: steps})
	}
	return s
}

// errNoStep is a part without a prepare step.
var errNoStep = errors.New("the part has no prepare step")

// serveConfig runs step 2 of each part on ic, one after the other under one
// deadline.
func (s *sessionParts) serveConfig(ic *serve.InjectConfig) {
	deadline := time.Now().Add(partStepWait)
	for _, p := range s.live {
		if p.steps.serve == nil {
			continue
		}
		cp := *ic
		serveStep := p.steps.serve
		if word := boundedStep(deadline, func() error { return serveStep(&cp) }); word != "" {
			p.stopped = true
			s.note(p.name, "serve-"+word)
			continue
		}
		*ic = cp
	}
}

// start runs step 3 of each part, the parts together, under one deadline.
func (s *sessionParts) start(sess *session.Session, srv partServer) {
	var steps []func() error
	var names []*livePart
	var stops []chan struct{}
	for _, p := range s.live {
		if p.stopped || p.steps.start == nil {
			continue
		}
		stop := make(chan struct{})
		st := partStart{Session: sess, Server: srv, Launch: s.noted(p), Stopped: stop}
		startStep := p.steps.start
		steps = append(steps, func() error { return startStep(st) })
		names = append(names, p)
		stops = append(stops, stop)
	}
	for i, word := range boundedSteps(time.Now().Add(partStepWait), steps) {
		if word != "" {
			names[i].stopped = true
			close(stops[i])
			s.note(names[i].name, "start-"+word)
		}
	}
}

// end runs step 4 of each part, the parts together, and returns at the latest
// at the deadline of partEndWait (partEndDeadline).
func (s *sessionParts) end() {
	deadline := time.Now().Add(partEndDeadline)
	var steps []func() error
	var names []*livePart
	for _, p := range s.live {
		if p.steps.end == nil {
			continue
		}
		endStep := p.steps.end
		steps = append(steps, func() error { endStep(deadline); return nil })
		names = append(names, p)
	}
	for i, word := range boundedSteps(deadline, steps) {
		if word != "" {
			s.note(names[i].name, "end-"+word)
		}
	}
}

// noted is the launch facts with the note and the journal of part p.
func (s *sessionParts) noted(p *livePart) partLaunch {
	l := s.launch
	name, note, journal := p.name, s.note, s.journal
	l.Note = func(code string) { note(name, code) }
	l.Journal = func(code string, counts map[string]uint64) { journal(name, code, counts) }
	return l
}

// boundedStep runs fn in a goroutine of its own and waits for it until the
// deadline. It returns "" when fn returned nil in time, and otherwise the word
// partFailed, partPanicked or partLate.
func boundedStep(deadline time.Time, fn func() error) string {
	return boundedSteps(deadline, []func() error{fn})[0]
}

// boundedSteps runs each fn in a goroutine of its own, all together, and waits
// for them until the deadline, with the words of boundedStep in their order. A
// step that is late goes on in its goroutine, and nothing waits for it.
func boundedSteps(deadline time.Time, fns []func() error) []string {
	words := make([]string, len(fns))
	done := make([]chan string, len(fns))
	for i, fn := range fns {
		done[i] = make(chan string, 1)
		go func(fn func() error, c chan<- string) {
			word := partPanicked
			defer func() {
				_ = recover()
				c <- word
			}()
			err := fn()
			word = ""
			if err != nil {
				word = partFailed
			}
		}(fn, done[i])
	}
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	expired := false
	for i := range fns {
		if expired {
			select {
			case words[i] = <-done[i]:
			default:
				words[i] = partLate
			}
			continue
		}
		select {
		case words[i] = <-done[i]:
		case <-timer.C:
			expired = true
			select {
			case words[i] = <-done[i]:
			default:
				words[i] = partLate
			}
		}
	}
	return words
}
