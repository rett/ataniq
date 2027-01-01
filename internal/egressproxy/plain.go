package egressproxy

import (
	"bufio"
	"bytes"
	"errors"
	"net"
	"strings"
)

// PlainConn is a connection whose first request is not a CONNECT, as
// Config.Plain gets it. Reading it starts at the first byte of that request.
type PlainConn struct {
	net.Conn
	r   *bufio.Reader
	s   *Server
	who account
}

// Read reads what the client sent, the bytes that the server read included.
func (c *PlainConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// CloseWrite ends the answer and leaves the client's side open.
func (c *PlainConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return errors.ErrUnsupported
}

// Log writes line to the server's journal, with the client's account at its end.
func (c *PlainConn) Log(line string) { c.s.log(line + c.who.member()) }

// LogRefusal is Log for a line that is as cheap to cause as a refusal. It
// shares the account's budget of RefusalLinesPerMinute.
func (c *PlainConn) LogRefusal(line string) { c.s.refusal(c.who, line+c.who.member()) }

// plainRequest waits for the first request line and tells whether it is well
// formed and not a CONNECT. It takes nothing out of br, so that readRequest can
// judge all the rest: a CONNECT, and a line that is malformed, too long, late
// or not complete.
func plainRequest(br *bufio.Reader) bool {
	for {
		if _, err := br.Peek(br.Buffered() + 1); err != nil {
			return false
		}
		read, _ := br.Peek(br.Buffered())
		line, _, whole := bytes.Cut(read, []byte("\n"))
		if !whole {
			continue
		}
		text, ok := strings.CutSuffix(string(line), "\r")
		if !ok || strings.Contains(text, "\r") {
			return false
		}
		req, ok := parseRequestLine(text)
		return ok && req.method != "CONNECT"
	}
}
