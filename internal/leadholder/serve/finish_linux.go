//go:build linux

package serve

import (
	"slices"
	"time"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/terminalconsole/sessionpane"
)

// timekeeper does what no chunk of output triggers: it takes the snapshots of
// clients that wait for a point when the agent is quiet, sends the checks that
// are due, and follows the lifetime facts while clients are attached.
func (s *Server) timekeeper() {
	defer s.wg.Done()
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(s.nextWake())
		select {
		case <-s.stop:
			return
		case <-s.kick:
		case <-timer.C:
		}
		s.tick()
	}
}

// nextWake is the time to the next thing the timekeeper must look at. The
// facts are followed every PollInterval while an attach client is there; the
// holder's own recorder alone asks only for its slow poll (recordWake), so
// that a holder that nobody views stays quiet. A viewer's check that is due
// waits for a quiet point like a snapshot does, so it asks for the same poll:
// the output can stand in the middle of a sequence for a long time.
func (s *Server) nextWake() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.clients) == 0 || s.finishing {
		return time.Hour
	}
	now := s.now()
	d := recordPoll
	for c := range s.clients {
		if !c.recorder {
			d = s.cfg.PollInterval
			break
		}
	}
	for c := range s.clients {
		switch {
		case c.recorder:
			d = min(d, recordWake(c, now))
		case c.wantSnap:
			d = min(d, snapshotPoll)
		case c.streaming:
			rest := snapshotPoll
			if now.Before(c.nextCheck) {
				rest = max(c.nextCheck.Sub(now), time.Millisecond)
			}
			d = min(d, rest)
		}
	}
	return d
}

// tick follows the facts and takes the points that are due.
func (s *Server) tick() {
	now := s.now()
	s.mu.Lock()
	if s.closed || s.finishing || len(s.clients) == 0 {
		s.mu.Unlock()
		return
	}
	pollFacts := !now.Before(s.nextFacts)
	if pollFacts {
		s.nextFacts = now.Add(s.cfg.PollInterval)
	}
	s.mu.Unlock()
	if pollFacts {
		facts, status := wireFacts(s.sess.Facts()) // outside mu: it may read /proc
		s.mu.Lock()
		s.facts, s.exitStatus = facts, status
		s.mu.Unlock()
	}
	s.mu.Lock()
	due := false
	for c := range s.clients {
		if c.wantSnap || (c.streaming && !now.Before(c.nextCheck)) {
			due = true
		}
	}
	s.mu.Unlock()
	// A point between two chunks is as good as the end of the last one: the
	// output lock is held, so the emulator is at rest.
	s.sess.Screen(func(p *sessionpane.Pane, pos uint64) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closed || s.finishing || len(s.clients) == 0 {
			return
		}
		if due {
			s.pointLocked(p, pos, s.now())
		} else {
			s.syncStateLocked(p)
		}
	})
}

// finishSession ends the session for the clients: each gets a State and then
// the Exit record, and is closed after it took them (or after FlushWait). The
// listeners are closed first, so that nobody new attaches to a finished
// session. The recent rows that still wait in a client's queue are dropped, so
// that a slow viewer's time goes to the Exit record and not to its older rows.
// A History that the sender already took cannot be dropped: it goes out first.
//
// It also waits for the control answers that are owed (Server.answer), at most
// answerWait. That time starts with the clients' FlushWait and runs beside it:
// with clients the whole takes at most FlushWait and a second, answers or not,
// and without clients at most answerWait. With neither it returns at once, and
// Close ends the wait at once.
func (s *Server) finishSession() {
	s.attachLn.Close()
	s.controlLn.Close()
	s.unsub() // outside mu
	rec, _ := s.sess.Final()
	facts, status := wireFacts(rec.Facts)
	counters := s.allCounters()

	title := ""
	if s.pane != nil {
		title = wire.Sanitize(s.pane.Title(), wire.MaxTitle, false)
	}
	statePayload, _ := wire.EncodeState(wire.State{Facts: facts, ExitStatus: status, Idle: wire.IdleUnknown, Title: title})
	exit := wire.Exit{Facts: facts, ExitStatus: status, Counters: counters, LastScreen: wire.Sanitize(rec.Screen.Text, wire.MaxLastScreen, true)}
	exitPayload, err := wire.EncodeExit(exit)
	if err != nil {
		exit.LastScreen = ""
		exitPayload, _ = wire.EncodeExit(exit)
	}

	s.mu.Lock()
	s.finishing = true
	for c := range s.clients {
		c.wantSnap, c.streaming = false, false
		c.draining = true
		if c.reason == "" {
			c.reason = "session-over"
		}
		// A History costs the queue's byte count nothing (item.cost), so the
		// count stands. snapUnsent may stay set when the last frame of a still
		// picture goes: only output and snapshots read it, and none follow.
		c.q = slices.DeleteFunc(c.q, func(it item) bool { return it.typ == wire.TypeHistory })
		if statePayload != nil {
			c.q = append(c.q, item{typ: wire.TypeState, data: statePayload})
		}
		if exitPayload != nil {
			c.q = append(c.q, item{typ: wire.TypeExit, data: exitPayload})
		}
		c.poke()
		cc := c
		time.AfterFunc(s.cfg.FlushWait, func() { cc.conn.Close() })
	}
	s.mu.Unlock()
	wait := time.NewTimer(s.cfg.FlushWait + time.Second)
	defer wait.Stop()
	answers := time.NewTimer(s.cfg.answerWait)
	defer answers.Stop()
	for late := false; ; {
		s.mu.Lock()
		over := len(s.clients) == 0 && (s.answering == 0 || late)
		s.mu.Unlock()
		if over {
			return
		}
		select {
		case <-s.gone:
		case <-answers.C:
			late = true
		case <-wait.C:
			return
		case <-s.stop:
			return
		}
	}
}
