//go:build linux

package serve

import (
	"slices"
	"time"

	"ataniq/internal/leadholder/wire"
)

// drain is the fence of a revoked viewer: the answer to an OpDrain request of
// the enrolled daemon, which names a revocation, this holder's launch and up
// to wire.MaxDrainConns desk connections.
//
// A scratch holder answers bad-request and changes nothing, and so does a
// request for another launch (wrong-launch). Otherwise, under the hub lock,
// each desk connection is added to the fence (a bounded FIFO, see MaxFenced),
// every registered ticket bound to one of them is voided, and every viewer
// bound to one of them is taken out: an attached one through removeLocked,
// and one that has claimed the slot but is not yet registered by marking it
// removed, so that registerLocked refuses it and its handshake gives the slot
// back (it has no sender and took no snapshot). Their connections are then
// closed at once, with no final notice: a revoked viewer gets no more bytes,
// and the close frees a sender caught in a write. The answer is a receipt
// only after the sender of every attached viewer bound to one of them has
// returned, within HandshakeTimeout, whatever took it out (this request, an
// earlier one that timed out, an overflow, a stall): removeLocked keeps each
// bound viewer it takes out until its sender returns, and the drain closes
// their connections too. Else it is busy and the fence stays, and the daemon
// asks again.
//
// A drain changes nothing else: a managed holder has no writer, a message in
// flight on another control connection is neither waited for nor cancelled,
// and the session runs on. Nothing here logs, counts by name or answers with a
// desk connection hash or a ticket.
func (s *Server) drain(req wire.Request) wire.Response {
	if s.enrolled == nil {
		return refusal(wire.CodeBadRequest, "drain needs a managed holder")
	}
	order := req.Drain
	own := s.cfg.LaunchAuth.Binding.Launch()
	if order == nil || order.Launch != own {
		return refusal(wire.CodeWrongLaunch, "the order is for another launch")
	}

	var gone []*client // taken out now: attached, or half open
	tickets := 0
	s.mu.Lock()
	for _, h := range order.DeskConns {
		s.fenceLocked(h)
	}
	named := func(h string) bool { return h != "" && containsHash(order.DeskConns, h) }
	before := len(s.tickets)
	s.tickets = slices.DeleteFunc(s.tickets, func(t ticketRec) bool { return t.bind != nil && named(t.bind.DeskConn) })
	tickets = before - len(s.tickets)
	for c := range s.clients {
		if named(c.deskConn) {
			s.removeLocked(c, "drained", "", "", req.CommandID)
			gone = append(gone, c)
		}
	}
	if c := s.viewer; c != nil && !c.removed && named(c.deskConn) {
		if _, attached := s.clients[c]; !attached {
			c.removed, c.dead = true, true
			c.reason = "drained"
			s.viewer = nil
			gone = append(gone, c)
		}
	}
	// removeLocked keeps every bound viewer it takes out, by this drain or
	// anything else (an overflow, a stall, a failed snapshot), until its
	// sender returns: each one named is closed now and waited for, so that a
	// sender caught writing a frame taken before its removal cannot write
	// after the receipt.
	s.unjoined = slices.DeleteFunc(s.unjoined, func(c *client) bool { return closed(c.done) })
	join := slices.DeleteFunc(slices.Clone(s.unjoined), func(c *client) bool { return !named(c.deskConn) })
	s.mu.Unlock()

	for _, c := range gone {
		_ = c.conn.Close()
	}
	for _, c := range join {
		_ = c.conn.Close()
	}
	timer := time.NewTimer(s.cfg.HandshakeTimeout)
	defer timer.Stop()
	for _, c := range join {
		select {
		case <-c.done:
		case <-timer.C:
			return refusal(wire.CodeBusy, "a viewer did not stop in time")
		}
	}
	s.mu.Lock()
	s.unjoined = slices.DeleteFunc(s.unjoined, func(c *client) bool { return closed(c.done) })
	s.mu.Unlock()

	viewers := len(gone)
	_ = s.sess.AddCount(cntViewersDrained, uint64(viewers))
	_ = s.sess.AddCount(cntTicketsDrained, uint64(tickets))
	return wire.Response{OK: true, Drain: &wire.DrainReceipt{
		RevokeID: order.RevokeID, Revision: order.Revision, Launch: own,
		Viewers: min(viewers, wire.MaxDrainCount), Tickets: min(tickets, wire.MaxDrainCount),
	}}
}

// fenceLocked adds a desk connection hash to the fence unless it is there; a
// full fence drops its oldest hash. The issuer's own epoch is the primary
// barrier against a late registration, so the fence only has to cover the
// race inside this holder.
func (s *Server) fenceLocked(h string) {
	if containsHash(s.fenced, h) {
		return
	}
	if len(s.fenced) >= MaxFenced {
		s.fenced = append(s.fenced[:0], s.fenced[1:]...)
	}
	s.fenced = append(s.fenced, h)
}

// isFencedLocked reports whether a desk connection hash is in the fence.
func (s *Server) isFencedLocked(h string) bool { return containsHash(s.fenced, h) }

// containsHash compares every entry in constant time, so that neither the
// position nor the place of a difference shows.
func containsHash(list []string, h string) bool {
	found := false
	for _, e := range list {
		if sameTicket(e, h) {
			found = true
		}
	}
	return found
}

func closed(ch chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}
