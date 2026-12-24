//go:build linux && (ataniq_canary || ataniq_devlaunch)

package main

// The status-report and recording code that canary mode (canary_linux.go) and
// the dev launch build's managed capture (managed_capture_linux.go) share: the
// session's counters of the status protocol and their pump, the hook that
// gives the recorder each OSC 7501 payload, and the start of a recorder's
// watch. No build without either tag holds it.

import (
	"bytes"
	"strconv"
	"sync"
	"time"

	"ataniq/internal/inject/osc7501"
	"ataniq/internal/leadholder/injectbridge"
	"ataniq/internal/leadholder/screenrec"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/terminalconsole/sessionpane"
)

// The session's counters of the status protocol.
const (
	counterQueries = "osc7501-queries"
	counterReports = "osc7501-reports"
	counterInvalid = "osc7501-invalid"
)

// oscPrefix is the command number and its separator, which the emulator
// hands the hook before the payload.
var oscPrefix = []byte(strconv.Itoa(injectbridge.OSCCommand) + ";")

// recordingHook gives each payload of the status protocol to the recorder,
// which copies at most screenrec.MaxPayload bytes and returns, and then to the
// hook, whose answer is the answer. The recorder is given the payload after
// "7501;", as the recorded payloads of internal/inject/osc7501/testdata are
// written; the hook is given the string as it was.
func recordingHook(h session.OSCHook, rec *screenrec.Recorder) session.OSCHook {
	next := h.Fn
	h.Fn = func(data []byte) ([]byte, bool) {
		rec.OSC7501(bytes.TrimPrefix(data, oscPrefix))
		return next(data)
	}
	return h
}

// startRecorder makes the recording's folder with open, which is rec's Open
// or OpenAt, calls started, when it is set, and watches the session's pane
// until the session is over, in a goroutine of its own. It returns the channel
// that closes when the watch has returned, its writer done, or open's error,
// which names a step and an errno and never a path; then nothing is recorded
// and started is not called. It writes no line.
func startRecorder(rec *screenrec.Recorder, open func() error, sess *session.Session, started func(*screenrec.Recorder)) (<-chan struct{}, error) {
	if err := open(); err != nil {
		return nil, err
	}
	if started != nil {
		started(rec)
	}
	screen := func(fn func(screenrec.Pane, uint64)) {
		sess.Screen(func(p *sessionpane.Pane, pos uint64) { fn(p, pos) })
	}
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		rec.Watch(screen, sess.Done())
	}()
	return watched, nil
}

// counterPump copies the increases of the tracker's totals into the session's
// counters, where the control status answer, the exit event and the final
// record show them.
type counterPump struct {
	tracker *osc7501.Tracker
	sess    *session.Session
	// stopped is closed when run returns.
	stopped chan struct{}

	mu   sync.Mutex
	last injectbridge.Totals
}

// copy adds what the totals grew by since the last copy.
func (p *counterPump) copy() {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := injectbridge.Counts(p.tracker)
	for _, c := range []struct {
		name      string
		now, last uint64
	}{
		{counterQueries, now.Queries, p.last.Queries},
		{counterReports, now.Reports, p.last.Reports},
		{counterInvalid, now.Invalid, p.last.Invalid},
	} {
		if c.now > c.last {
			_ = p.sess.AddCount(c.name, c.now-c.last)
		}
	}
	p.last = now
}

// run copies every interval and stops with the session.
func (p *counterPump) run(every time.Duration) {
	defer close(p.stopped)
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-p.sess.Done():
			return
		case <-t.C:
			p.copy()
		}
	}
}
