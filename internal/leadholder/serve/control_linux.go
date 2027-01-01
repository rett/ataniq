//go:build linux

package serve

import (
	"errors"
	"net"
	"sync"
	"time"

	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/leadholder/wire"
)

// handleControl admits one daemon connection for a legacy command or a
// pre-start exchange. Both consume the same bounded control slots.
func (s *Server) handleControl(conn *net.UnixConn) {
	if s.enrolled != nil {
		s.serveEnrolledControl(conn)
		return
	}
	cred, err := s.cfg.PeerCred(conn)
	if err != nil || cred.UID != s.uid {
		s.count(cntControlPeer)
		s.emit(eventlog.EventRefusal, eventlog.Fields{Reason: "control-peer-uid", ClientPID: cred.PID})
		return
	}
	// The peer must be the daemon (case A12).
	if code, ok := s.checkControlPeer(conn); !ok {
		s.count(cntControlPeer)
		s.emit(eventlog.EventRefusal, eventlog.Fields{Reason: "control-peer-" + code, ClientPID: cred.PID})
		return
	}
	s.controlSlot(conn)
}

// serveEnrolledControl is the control connection of a managed holder: the peer
// must be the enrolled daemon (admitEnrolled), decided before a byte is read
// and before a slot is taken. Every admitted connection then goes through the
// authenticated exchange, since a managed holder always has a LaunchAuth. The
// scratch seams (PeerCred, PidfdPID) and the lock file are not used.
func (s *Server) serveEnrolledControl(conn net.Conn) {
	pid, code, ok := s.admitEnrolled(conn)
	if !ok {
		s.count(cntControlPeer)
		s.emit(eventlog.EventRefusal, eventlog.Fields{Reason: "control-peer-" + code, ClientPID: pid})
		return
	}
	s.controlSlot(conn)
}

// controlSlot takes one of the bounded control slots for an admitted peer and
// runs the exchange in it.
func (s *Server) controlSlot(conn net.Conn) {
	s.mu.Lock()
	busy := s.controlBusy >= maxControlConns
	if !busy {
		s.controlBusy++
	}
	s.mu.Unlock()
	if busy {
		s.count(cntControlOther)
		s.emit(eventlog.EventRefusal, eventlog.Fields{Reason: "control-busy"})
		return
	}
	defer func() {
		s.mu.Lock()
		s.controlBusy--
		s.mu.Unlock()
	}()
	s.controlExchange(conn)
}

func (s *Server) controlExchange(conn net.Conn) {
	_ = conn.SetDeadline(time.Now().Add(s.cfg.HandshakeTimeout))
	reader := wire.NewReader(conn, wire.ControlRequests)
	f, err := reader.Next()
	if err != nil {
		s.count(cntControlOther)
		s.emit(eventlog.EventRefusal, eventlog.Fields{Reason: "control-bad-frame"})
		return
	}
	req, offer, auth, err := wire.DecodeControlOpeningAuth(f.Payload)
	if err != nil {
		s.controlRefusal(conn, err)
		return
	}
	// An authenticated offer is answered whatever the holder is configured
	// for, and a holder with a LaunchAuth serves no other first frame
	// (prestart_linux.go).
	if auth != nil || s.cfg.LaunchAuth != nil {
		s.launchAuth(conn, reader, auth)
		return
	}
	if offer != nil {
		s.preStart(conn, reader, *offer)
		return
	}
	_, _ = s.answer(conn, req)
}

// answer carries out one decoded request and writes its answer, for both forms
// of the control exchange. It returns the answer and what respond returned.
//
// From before the request is carried out until its answer is written, the
// answer is owed, and the end of the session waits for it (finishSession): a
// stop can end the session before its own answer is written. A refusal carried
// nothing out, so the end does not wait for one.
func (s *Server) answer(conn net.Conn, req wire.Request) (wire.Response, error) {
	settled := s.oweAnswer()
	defer settled()
	resp := s.dispatch(req)
	if !resp.OK {
		settled()
	}
	if s.cfg.beforeAnswer != nil {
		s.cfg.beforeAnswer()
	}
	return resp, s.respond(conn, resp)
}

// oweAnswer counts an answer as owed and returns the function that takes it
// off the count again, which may be called more than once. Once the holder is
// closing nothing joins the count, so what finishSession waits for only
// shrinks. The holder never stops closing, so a request that did not join also
// finds it closing when it is carried out: a stop and a release-writer are then
// refused, and a status and a drain are answered without being waited for.
func (s *Server) oweAnswer() (settled func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.finishing {
		return func() {}
	}
	s.answering++
	return sync.OnceFunc(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.answering--
		if s.finishing && s.answering == 0 {
			select {
			case s.gone <- struct{}{}:
			default:
			}
		}
	})
}

func (s *Server) controlRefusal(conn net.Conn, err error) {
	resp := refusal(wire.CodeBadRequest, "the request is not valid")
	reason := "control-bad-request"
	var r wire.NegotiationRefusal
	if errors.As(err, &r) {
		resp = wire.Response{Code: string(r)}
		reason = string(r)
	}
	s.count(cntControlOther)
	s.emit(eventlog.EventRefusal, eventlog.Fields{Reason: reason})
	s.respond(conn, resp)
}

func refusal(code, text string) wire.Response { return wire.Response{Code: code, Text: text} }

// respond writes r as the answer. It returns nil only when r was encoded and
// written in full. When r did not encode, the bad-request answer is written in
// its place and the encode's error is returned: no signal may follow an answer
// that was not the one meant. Otherwise it returns the error of the write.
func (s *Server) respond(conn net.Conn, r wire.Response) error {
	p, encErr := wire.EncodeResponse(r)
	if encErr != nil {
		var err error
		if p, err = wire.EncodeResponse(refusal(wire.CodeBadRequest, "the answer could not be made")); err != nil {
			return encErr
		}
	}
	// A request may have waited (release-writer waits for a write in
	// flight): the answer has a time of its own.
	_ = conn.SetWriteDeadline(time.Now().Add(s.cfg.HandshakeTimeout))
	werr := wire.Write(conn, wire.ControlResponses, wire.TypeResponse, p)
	if encErr != nil {
		return encErr
	}
	return werr
}

// dispatch carries out one request. Every request carries the epoch it is meant
// for, and one for another epoch is refused and logged (case H8).
func (s *Server) dispatch(req wire.Request) wire.Response {
	if req.Epoch != s.cfg.Epoch {
		s.count(cntControlEpoch)
		s.emit(eventlog.EventRefusal, eventlog.Fields{Reason: "wrong-epoch", CommandID: req.CommandID})
		return refusal(wire.CodeWrongEpoch, "the request is for another epoch")
	}
	resp := s.execute(req)
	// Status only reads the session. A successful drain is reported by
	// the authenticated exchange once the whole receipt has been written.
	if resp.OK && (req.Op == wire.OpStatus || req.Op == wire.OpDrain) {
		return resp
	}
	outcome := "ok"
	if !resp.OK {
		outcome = resp.Code
		if resp.Code != wire.CodeDisabled {
			s.count(cntControlOther)
		}
	}
	s.commandEvent(req, outcome)
	return resp
}

func (s *Server) commandEvent(req wire.Request, outcome string) {
	s.emit(eventlog.EventState, eventlog.Fields{State: "command", Reason: string(req.Op), Outcome: outcome, CommandID: req.CommandID})
}

func (s *Server) execute(req wire.Request) wire.Response {
	switch req.Op {
	case wire.OpTicket:
		return s.issueTicket(req)
	case wire.OpStatus:
		st := s.status()
		return wire.Response{OK: true, Status: &st}
	case wire.OpStop:
		s.mu.Lock()
		closing := s.closed || s.finishing
		s.mu.Unlock()
		// Stop waits for the agent's tree: do it in the background.
		if closing || !s.spawn(s.sess.Stop) {
			return refusal(wire.CodeBusy, "the holder is closing")
		}
		return wire.Response{OK: true}
	case wire.OpReleaseWriter:
		// The command is the daemon's, not an owner decision, so it is a
		// holder event with the command id.
		// The input mutex first: a writer frame in flight is written before
		// the answer, and none follows it.
		s.inMu.Lock()
		defer s.inMu.Unlock()
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closed || s.finishing {
			return refusal(wire.CodeBusy, "the holder is closing")
		}
		s.releaseWriterLocked(req.CommandID)
		return wire.Response{OK: true}
	case wire.OpInject:
		// What a build does with it is in inject_off_linux.go (a release
		// build: the disabled answer) or inject_canary_linux.go (a build with
		// the ataniq_canary or the ataniq_devlaunch tag).
		return s.inject(req)
	case wire.OpDrain:
		return s.drain(req)
	case wire.OpInterrupt:
		// By build, in the files of the inject.
		return s.interrupt(req)
	}
	return refusal(wire.CodeBadRequest, "unknown operation")
}

// injectDisabled is the answer to an inject request when injection is not
// available: the session logs the refusal, the request's text is not looked at.
func (s *Server) injectDisabled() wire.Response {
	_ = s.sess.Inject(session.InjectRequest{})
	return refusal(wire.CodeDisabled, "injection is disabled")
}

// interruptDisabled is the answer to an interrupt request when the holder
// writes no interrupt key. The session is not told: its stub logs a refused
// message, and an interrupt is none.
func interruptDisabled() wire.Response {
	return refusal(wire.CodeDisabled, "interrupt is disabled")
}

// issueTicket registers a ticket for a role. A writer ticket is refused with
// busy while a writer is attached or another writer ticket waits, a viewer
// ticket in the same way, and at most MaxTickets tickets wait (case A3).
//
// A managed holder takes only bound viewer tickets: it answers a writer
// ticket writer-refused, a ticket without a binding bad-request and a binding
// for another launch than its own (the role epoch and intent of its
// LaunchAuth binding) wrong-launch. A scratch holder answers a binding
// bad-request. A ViewOnly holder answers a writer ticket writer-refused too.
// These checks come first and change nothing when they refuse.
// A binding whose desk connection a drain has fenced is answered fenced and
// registers nothing. The binding is stored with the ticket, for the Hello that presents it; it
// is never logged or answered with.
func (s *Server) issueTicket(req wire.Request) wire.Response {
	role, ticket := req.Role, req.Ticket
	if s.enrolled != nil {
		switch {
		case role != wire.RoleViewer:
			return refusal(wire.CodeWriterRefused, "a managed holder issues no writer ticket")
		case req.Bind == nil:
			return refusal(wire.CodeBadRequest, "a managed holder takes bound viewer tickets only")
		case req.Bind.Launch != s.cfg.LaunchAuth.Binding.Launch():
			return refusal(wire.CodeWrongLaunch, "the ticket is for another launch")
		}
	} else if req.Bind != nil {
		return refusal(wire.CodeBadRequest, "a bound ticket needs a managed holder")
	}
	if s.cfg.ViewOnly && role != wire.RoleViewer {
		return refusal(wire.CodeWriterRefused, "the agent does a job and can only be watched")
	}
	var bind *wire.AttachBinding
	if req.Bind != nil {
		b := *req.Bind
		bind = &b
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.finishing {
		return refusal(wire.CodeBusy, "the holder is closing")
	}
	if bind != nil && s.isFencedLocked(bind.DeskConn) {
		return refusal(wire.CodeFenced, "the desk connection was drained")
	}
	live := s.tickets[:0]
	for _, t := range s.tickets {
		if now.Before(t.expires) {
			live = append(live, t)
		}
	}
	for i := len(live); i < len(s.tickets); i++ {
		s.tickets[i] = ticketRec{}
	}
	s.tickets = live
	taken := s.writer
	if role == wire.RoleViewer {
		taken = s.viewer
	}
	if taken != nil {
		return refusal(wire.CodeBusy, "a "+string(role)+" is attached")
	}
	for _, t := range s.tickets {
		if t.role == role {
			return refusal(wire.CodeBusy, "a "+string(role)+" ticket is outstanding")
		}
		if sameTicket(t.ticket, ticket) {
			return refusal(wire.CodeBadRequest, "the ticket is registered already")
		}
	}
	if len(s.tickets) >= MaxTickets {
		return refusal(wire.CodeBusy, "too many tickets are outstanding")
	}
	s.tickets = append(s.tickets, ticketRec{ticket: ticket, role: role, bind: bind, expires: now.Add(s.cfg.TicketLifetime)})
	return wire.Response{OK: true}
}

// takeTicket consumes the ticket a Hello presents: the first use of a ticket
// uses it up, whether or not the attach completes. It returns the role the
// ticket is for, or a code for the log when there is none: the ticket is not
// registered (never, used or released) or has expired. Every ticket is compared in
// constant time.
func (s *Server) takeTicket(presented string) (wire.Role, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, code := s.takeTicketLocked(presented)
	return t.role, code
}

// takeTicketLocked is takeTicket that returns the whole record taken (its
// role and its binding), for the handshake to check against the Hello. The
// ticket is used up at this first presentation, whatever follows.
func (s *Server) takeTicketLocked(presented string) (ticketRec, string) {
	now := s.now()
	hit := -1
	for i, t := range s.tickets {
		if sameTicket(t.ticket, presented) && hit < 0 {
			hit = i
		}
	}
	if hit < 0 {
		return ticketRec{}, "attach-ticket-unknown"
	}
	t := s.tickets[hit]
	s.tickets = append(s.tickets[:hit], s.tickets[hit+1:]...)
	if !now.Before(t.expires) {
		return ticketRec{}, "attach-ticket-expired"
	}
	return t, ""
}

// status is the holder's answer to a status request.
func (s *Server) status() wire.Status {
	cols, rows := s.sess.Size()
	facts, _ := wireFacts(s.sess.Facts())
	counters := s.allCounters()
	title := ""
	if s.pane != nil {
		title = wire.Sanitize(s.pane.Title(), wire.MaxTitle, false)
	}
	// Outside the lock: the injection's and the interrupt's own answers
	// (inject_canary_linux.go).
	takes, takesInterrupt := s.takesMessages(), s.takesInterrupt()
	s.mu.Lock()
	defer s.mu.Unlock()
	st := wire.Status{
		Lead: s.cfg.Lead, Epoch: s.cfg.Epoch, Runtime: s.cfg.Runtime, Idle: wire.IdleUnknown, Title: title,
		Size: wire.Size{Columns: cols, Rows: rows}, Caps: wire.DefaultCaps(),
		WriterPresent: s.writer != nil, ViewerPresent: s.viewer != nil,
		Counters: counters, Facts: facts, TakesMessages: takes, TakesInterrupt: takesInterrupt,
	}
	// The phase of the answer is the one read here, under the lock.
	if s.cfg.LaunchAuth != nil {
		start := s.start
		st.Start = &start
	}
	return st
}
