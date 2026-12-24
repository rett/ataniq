//go:build linux

package serve

import (
	"errors"
	"net"
	"time"

	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/wire"
)

// The holder's own recorder is one more client of the hub, attached in the
// process over a connection the holder gives it (net.Pipe), never over a
// socket. It gets the stream a console gets: a Welcome, a snapshot at a point,
// then position-checked Output, Modes, Size, State, Role, Notice and Check
// frames through the same bounded queue and sender, and the State and Exit at
// the end of the session. A Notice that the snapshot is waiting, or the State
// and the Exit when the session ends first, can come before the first
// snapshot; a recorder drops everything before it. It differs from an attach
// client in these ways only:
//
//   - It takes no ticket, no viewer slot and no writer slot, and is not a
//     present viewer in status: a console can view the lead at the same time.
//   - Nothing outside the process reaches it: no request of either socket
//     names it, and a drain, which names desk connections, leaves it alone.
//     Anything it sends is read as from a viewer, so no byte of it reaches the
//     PTY.
//   - Its checks come every RecordCheckInterval, not every CheckInterval, and
//     while it is the only client the timekeeper looks at the facts only at
//     its slow poll, not every PollInterval. So with only the recorder
//     attached the lifetime facts are read at the recorder's wakes, and a
//     State frame in a recording may show a change of a fact up to
//     RecordCheckInterval late; the end of the session and a status answer
//     read the facts themselves and are not affected. While a check that is
//     due waits for a quiet point, the timekeeper wakes once a second.
//   - It gets no still picture (see SnapshotStill), because a recording holds
//     only screens that output can follow.
//   - It never gets a History: the recent rows stay in memory and go to no
//     file.
//
// A recorder that reads too slowly, or not at all, is treated as any slow
// client: an overflow resyncs it once and then drops it as too slow, a socket
// that takes no bytes for the stall time drops it as stalled, and at the end
// of the session its connection is closed after FlushWait like every other.
// The PTY loop, a console and the end of the service never wait for it.

// RecordCheckInterval is the time between two Check frames to the recorder:
// the recording's sign of life when the lead is quiet.
const RecordCheckInterval = 60 * time.Second

const (
	// recorderName is the client name of the recorder in the event log.
	recorderName = "recorder"
	// recordPoll is how often the timekeeper looks at the facts while the
	// recorder is the only client.
	recordPoll = RecordCheckInterval
	// recordWaitPoll is the most often the recorder alone wakes the
	// timekeeper once its snapshot wait was noticed, or while a check that is
	// due waits for a quiet point.
	recordWaitPoll = time.Second
)

// ErrRecordClosed is Record's answer when the service is closing or the
// session is over: nothing is recorded.
var ErrRecordClosed = errors.New("serve: the service is closing; nothing to record")

// Record attaches the holder's recorder to conn, the holder's end of an
// in-process connection, and returns at once: the stream is written to conn
// by the recorder's sender, and what conn sends is read as from a viewer. It
// starts with a Welcome for the viewer role and a snapshot at the next point;
// a Notice that the snapshot is waiting, or the State and the Exit when the
// session ends first, can come before that snapshot, and a recorder drops
// everything before it.
// A recorder that is attached already is taken out first (reason "replaced"),
// so there is at most one, and ending a segment is closing conn and calling
// Record again. The service closes conn when the recorder leaves, and on
// Close. It returns ErrRecordClosed when the service is closing or the
// session is over; the caller then closes conn.
func (s *Server) Record(conn net.Conn) error {
	if conn == nil {
		return errors.New("serve: Record needs a connection")
	}
	welcome, err := wire.EncodeWelcome(wire.Welcome{
		Version: wire.ProtocolVersion, Role: wire.RoleViewer, Lead: s.cfg.Lead, Epoch: s.cfg.Epoch,
		Runtime: s.cfg.Runtime, RuntimeVersion: s.cfg.RuntimeVersion, Caps: wire.DefaultCaps(),
	})
	if err != nil {
		return err
	}
	c := &client{
		s: s, conn: conn, name: recorderName, recorder: true, role: wire.RoleViewer,
		wake: make(chan struct{}, 1), done: make(chan struct{}),
	}
	if !s.track(conn) {
		return ErrRecordClosed
	}
	var replaced []net.Conn
	s.mu.Lock()
	ok := !s.closed && !s.finishing
	if ok {
		for old := range s.clients {
			if old.recorder {
				s.removeLocked(old, "replaced", "", "", "")
				replaced = append(replaced, old.conn)
			}
		}
		if ok = s.registerLocked(c); ok {
			s.pushLocked(c, item{typ: wire.TypeWelcome, data: welcome}, true)
		}
	}
	s.mu.Unlock()
	// The old recorder gets no more bytes: the close also frees its sender
	// when it is caught in a write.
	for _, old := range replaced {
		_ = old.Close()
	}
	if !ok {
		s.untrack(conn)
		return ErrRecordClosed
	}
	cols, rows := s.sess.Size()
	s.emit(eventlog.EventAttach, eventlog.Fields{ClientName: recorderName, Reason: recorderName, Cols: cols, Rows: rows})
	if !s.spawn(func() {
		defer s.untrack(conn)
		defer conn.Close()
		s.serveClient(c, wire.NewReader(conn, wire.ToHolder))
	}) {
		s.mu.Lock()
		s.removeLocked(c, "closing", "", "", "")
		s.mu.Unlock()
		s.senderReturned(c)
		s.untrack(conn)
		return ErrRecordClosed
	}
	return nil
}

// recordWake is the time to the next look the recorder asks of the
// timekeeper: the short snapshot poll until its wait was noticed, then at most
// once every recordWaitPoll, and its next check while it streams.
func recordWake(c *client, now time.Time) time.Duration {
	switch {
	case c.wantSnap && !c.noticed:
		return snapshotPoll
	case c.wantSnap:
		return recordWaitPoll
	case c.streaming:
		return max(c.nextCheck.Sub(now), recordWaitPoll)
	}
	return recordPoll
}
