//go:build linux && ataniq_devlaunch

package main

// The interrupt part of the dev launch build's managed session (an optional
// part of managed_seam_linux.go). It is never in a release or canary build. It
// gives the holder's interrupt handler an interrupter for the managed session,
// so that the daemon's request can stop what the lead does now and leave the
// lead running. One request writes one byte, once, or nothing.
//
// The key is Escape. The holder holds back the characters that the terminal
// turns into a signal (ptyhost.Termios.HeldBack), Ctrl+C among them. So Ctrl+C
// is held exactly while it would signal the lead's processes, and where it is
// not held, in a client in raw mode, it is a key whose repetition can end the
// client. Escape is none of the default signal characters. The part does not
// look at the terminal's settings, so a lead whose own settings name Escape as
// a signal character would get that signal from the key. Both recognised
// clients name Escape on their own screens as the key that interrupts a running
// turn, and a dialog names it as the key that cancels, so it approves nothing.
// What an installed client build does with it is not known here: that is shown
// at a sitting. The byte and the gap after it are one constant each, so that a
// sitting's answer changes one line.
//
// The part is on when the tested table (versions.Tested) has the start's
// runtime, at any version. It does not look at the version, the permission
// mode, the settings or the send table: those say whether a text may be typed
// into this client, and a lead that takes no messages can be interrupted too.
// For the same reason it reads no screen and judges no idle state: a busy or
// unrecognised screen is the reason to interrupt. Once the start was released,
// the part's start step writes one journal line, interruptible or
// no-interrupt-runtime, with no value in it.
//
// The key is written only while the part is on: after the start was released,
// until the seam has judged the start not successful (partStart.Stopped) or
// the session is done. The part looks at this again right before the write.
//
// The key takes the session's input lock (session.WithFence), as a send does,
// so it never lands inside a paste. It does not go through Session.Input: it is
// no input of the owner's, so it holds back no later send, and it is written
// beside the filter that holds back the signal keys. The wait for the lock, the
// write and the gap after it are bounded (interruptWait, interruptWrite,
// interruptGap). Terminal replies wait in their queue until the lock is free;
// the part never settles the fence, which would write them right behind the
// key.
//
// The answer says what is known (serve.Interrupter). Nothing was written when
// the lock was not taken in time, the request had ended or the session refused
// the write because it is closed or its input is broken. Any other error of the
// write means that it is not known. The part never tries again.

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"ataniq/internal/inject/versions"
	"ataniq/internal/leadholder/serve"
	"ataniq/internal/leadholder/session"
)

// interruptKey is the one byte an interrupt writes: Escape.
const interruptKey = 0x1b

// The bounds of one interrupt. Together they stay below
// serve.InterruptTimeout.
const (
	// interruptGap is how long the input lock is kept after the key. A
	// terminal reply and a paste start with the same byte, so one that
	// followed at once could be read together with the key as one sequence.
	interruptGap = 150 * time.Millisecond
	// interruptWait is the longest wait for the input lock.
	interruptWait = time.Second
	// interruptWrite is the bound of the write, counted from when the lock
	// was taken.
	interruptWrite = 500 * time.Millisecond
)

// The code words of the part's one journal line of a started launch.
const (
	interruptOnWord    = "interruptible"        // the part is on for this runtime
	interruptNoRuntime = "no-interrupt-runtime" // the tested table does not have the runtime
)

// interruptPart is the part's state for one launch. It is the interrupter the
// handler is given.
type interruptPart struct {
	mu      sync.Mutex
	session *session.Session // nil until the start turned the part on
	done    <-chan struct{}  // the session's Done
	stopped <-chan struct{}  // the start's Stopped
}

// prepareInterrupt gives the part's serve step only when the tested table has
// the start's runtime. It changes nothing of the configuration. The journal
// line is the start step's, so a refused start writes none.
func prepareInterrupt(_ *session.Config, l partLaunch) (partSteps, error) {
	runtime := l.Inputs.Inputs.Runtime
	if !slices.ContainsFunc(versions.Tested(), func(e versions.Entry) bool { return e.Runtime == runtime }) {
		return partSteps{start: func(st partStart) error {
			st.Launch.Journal(interruptNoRuntime, nil)
			return nil
		}}, nil
	}
	p := &interruptPart{}
	return partSteps{serve: p.serve, start: p.start}, nil
}

// serve gives the handler the part as its interrupter, and the status its
// answer.
func (p *interruptPart) serve(ic *serve.InjectConfig) error {
	ic.Interrupter = p
	ic.TakesInterrupt = p.takes
	return nil
}

// start turns the part on over the released session, and writes the part's
// journal line. A start judged late writes the line too, and its part does not
// stay on.
func (p *interruptPart) start(st partStart) error {
	p.on(st.Session, st.Session.Done(), st.Stopped)
	st.Launch.Journal(interruptOnWord, nil)
	return nil
}

// on turns the part on: it writes to s until done or stopped is closed.
func (p *interruptPart) on(s *session.Session, done, stopped <-chan struct{}) {
	p.mu.Lock()
	p.session, p.done, p.stopped = s, done, stopped
	p.mu.Unlock()
}

// live returns the session while the part is on, and nil otherwise. It never
// waits.
func (p *interruptPart) live() *session.Session {
	p.mu.Lock()
	s, done, stopped := p.session, p.done, p.stopped
	p.mu.Unlock()
	if s == nil || isShut(done) || isShut(stopped) {
		return nil
	}
	return s
}

// takes says the holder writes the key now: the status's answer. It is no too
// once the session's input is broken, which never mends: the session then
// refuses every write. It takes no lock but the part's own.
func (p *interruptPart) takes() bool {
	s := p.live()
	return s != nil && !s.InputBroken()
}

// Interrupt writes the key once (see the file's comment). It returns nil, one
// of the server's two errors for nothing written, or the write's own error when
// it is not known whether the key was written.
func (p *interruptPart) Interrupt(ctx context.Context) error {
	s := p.live()
	if s == nil {
		return serve.ErrInterruptOff
	}
	lockCtx, cancel := context.WithTimeout(ctx, interruptWait)
	defer cancel()
	called := false // the write was called
	err := s.WithFence(lockCtx, func(f session.Fenced) error {
		deadline := time.Now().Add(interruptWrite)
		if end, ok := ctx.Deadline(); ok && end.Before(deadline) {
			deadline = end
		}
		err := f.Frozen(deadline, func(_ session.FenceView, write func([]byte) error) error {
			// Frozen can wait for the output lock, so the last look at the
			// part, the request and the bound is here.
			if p.live() == nil {
				return serve.ErrInterruptOff
			}
			if ctx.Err() != nil || !time.Now().Before(deadline) {
				return serve.ErrInterruptNotWritten
			}
			called = true
			return write([]byte{interruptKey})
		})
		if err != nil {
			return err
		}
		// The gap: the input lock is still held, and the output is not
		// frozen any more.
		time.Sleep(interruptGap)
		return nil
	})
	switch {
	case err == nil || errors.Is(err, serve.ErrInterruptOff):
		return err
	case !called || errors.Is(err, session.ErrClosed) || errors.Is(err, session.ErrInputBroken):
		return serve.ErrInterruptNotWritten
	}
	return err
}
