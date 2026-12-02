package leadattach

import (
	"errors"
	"io"
	"net"
	"os"
	"time"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/viewwire"
)

// NewViewStreamViewer returns a read-only client that shows a lead through a
// view stream of the daemon's desk socket, which relays the holder's frames
// (the N4 control note, 2.1 rule 4), in place of the holder's attach socket.
// It is [NewViewer] with view tokens: source gives a fresh view token before
// each dial (viewwire.CheckToken is its form, and a malformed one is never
// sent), and cfg.Dial(ctx, cfg.Socket) connects to the daemon's desk socket;
// this package knows no path. The client pins the lead and epoch for its
// lifetime, as NewViewer does.
//
// Each connection writes exactly one line, the view stream's open frame with
// the token, and then nothing: no Hello, no input, no resize and no Detach,
// whatever the sink is given. The daemon's answer must come within the
// handshake timeout; a refusal is a lost connection ("the daemon refused the
// view") and the client asks a new token after [TicketPoll]. The lines that
// follow are read with viewwire's reader; a malformed one is a protocol
// error, with the usual backoff, and an end line ends the connection with its
// code as the reason, after which a new token is asked. Everything from the
// Welcome on is the attach client's: the role must be the viewer, the pin
// holds, the first snapshot comes before the state is attached. A resync of
// the client closes the stream and opens a new one with a new token, which
// takes a fresh snapshot from a new attach of the daemon to the holder.
func NewViewStreamViewer(cfg Config, source TicketSource) *Client {
	c := NewViewer(cfg, source)
	c.viewStream = true
	return c
}

// frameSource is where a session reads the holder's frames: the attach
// socket's wire reader, or a view stream's viewwire reader.
type frameSource interface {
	Next() (wire.Frame, error)
}

// viewOpenRequestID is the request ID of the open frame.
const viewOpenRequestID = "view"

// errNoWrite is what a view stream's connection answers every write with.
var errNoWrite = errors.New("leadattach: a view stream carries nothing from the client")

// viewConn is the connection of a view stream: after the open line, which is
// written to the connection beneath, it refuses every write, so that nothing
// of the client reaches the daemon.
type viewConn struct {
	net.Conn
}

func (viewConn) Write([]byte) (int, error) { return 0, errNoWrite }

// openView writes the open line with the token and reads the daemon's
// answer. It returns the reader of the stream's lines, or how the
// connection ended.
func (s *session) openView(vc viewConn, token string) (frameSource, *outcome) {
	c := s.c
	line, err := viewwire.EncodeOpen(viewOpenRequestID, token)
	if err != nil {
		return nil, protocolError("cannot build the view's open frame")
	}
	_ = vc.SetWriteDeadline(time.Now().Add(c.cfg.HandshakeTimeout))
	if _, err := vc.Conn.Write(append(line, '\n')); err != nil {
		if c.ctx.Err() != nil {
			return nil, &outcome{kind: outClosed}
		}
		return nil, &outcome{kind: outLost, reason: "could not open the view: " + netReason(err)}
	}
	_ = vc.SetReadDeadline(time.Now().Add(c.cfg.HandshakeTimeout))
	rd := viewwire.NewReader(vc.Conn)
	err = rd.OpenAnswer(viewOpenRequestID)
	var refused *viewwire.RefusedError
	switch {
	case err == nil:
		return rd, nil
	case c.ctx.Err() != nil:
		return nil, &outcome{kind: outClosed}
	case errors.As(err, &refused):
		return nil, &outcome{kind: outLost, reason: "the daemon refused the view"}
	case errors.Is(err, os.ErrDeadlineExceeded):
		return nil, &outcome{kind: outLost, reason: "the daemon did not answer the view in time"}
	case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		return nil, &outcome{kind: outLost, reason: "the daemon closed the view"}
	case errors.Is(err, viewwire.ErrLine), errors.Is(err, viewwire.ErrTooLarge):
		return nil, protocolError("the daemon sent a bad answer to the view")
	}
	return nil, &outcome{kind: outLost, reason: "read error: " + netReason(err)}
}

// viewReadError says what ended a view stream, for the errors of its reader
// that the attach socket does not have.
func viewReadError(err error) (outcome, bool) {
	var end *viewwire.EndError
	switch {
	case errors.As(err, &end):
		return outcome{kind: outLost, reason: "the view ended: " + end.Reason}, true
	case errors.Is(err, viewwire.ErrTooLarge):
		return outcome{kind: outProtocol, reason: "the daemon sent a view frame over its cap"}, true
	case errors.Is(err, viewwire.ErrLine):
		return outcome{kind: outProtocol, reason: "the daemon sent a bad view line"}, true
	case errors.Is(err, io.EOF):
		return outcome{kind: outLost, reason: "the daemon closed the view"}, true
	}
	return outcome{}, false
}
