package egressproxy

import (
	"bufio"
	"errors"
	"io"
	"net"
	"sync/atomic"
	"time"
)

// tunnel is one CONNECT after its dial: the 200, the checked first record
// and the copy both ways.
type tunnel struct {
	s    *Server
	ss   *session
	br   *bufio.Reader // the client's reader, holding its early bytes
	up   net.Conn
	host string
	// hello is set once the first record was an accepted ClientHello.
	hello bool

	upBytes, downBytes atomic.Int64
	base               time.Time    // the monotonic origin of last
	last               atomic.Int64 // nanoseconds from base to the last byte moved
}

// run answers 200, checks the first record and copies until the tunnel
// ends, and answers how it ended.
func (t *tunnel) run() string {
	client := t.ss.client
	client.SetWriteDeadline(time.Now().Add(answerTime))
	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection established\r\nAtaniq-Egress: "+t.s.c.Signature+"\r\n\r\n"); err != nil {
		return "no-hello"
	}
	client.SetWriteDeadline(time.Time{})

	client.SetReadDeadline(time.Now().Add(t.s.c.HelloTime))
	record, end := t.readHello()
	if end != "" {
		return end
	}
	t.hello = true
	client.SetReadDeadline(time.Time{})

	t.base = time.Now()
	t.touch()
	done := make(chan struct{})
	defer close(done)
	go t.watch(done)

	if _, err := t.up.Write(record); err != nil {
		return "upstream-closed"
	}
	t.upBytes.Add(int64(len(record)))
	t.touch()

	// The end is the one the session recorded first, at the moment a pump
	// saw its source end or its write fail, not the pump that returns first.
	pumped := make(chan struct{}, 2)
	go func() { t.pump(t.up, t.br, &t.upBytes, "client-closed", "upstream-closed"); pumped <- struct{}{} }()
	go func() { t.pump(client, t.up, &t.downBytes, "upstream-closed", "client-closed"); pumped <- struct{}{} }()
	<-pumped
	<-pumped
	return t.ss.firstEnd()
}

// readHello reads the first TLS record and checks it. It answers the
// record, or how the tunnel ends: no-hello when no whole record arrived
// within HelloTime, not-tls for anything but a handshake record that holds
// one ClientHello, ech for a hello that offers encrypted_client_hello and
// sni-mismatch for one whose one server name is not the CONNECT host.
func (t *tunnel) readHello() ([]byte, string) {
	var hdr [5]byte
	if _, err := io.ReadFull(t.br, hdr[:1]); err != nil {
		return nil, "no-hello"
	}
	if hdr[0] != recordHandshake {
		return nil, "not-tls"
	}
	if _, err := io.ReadFull(t.br, hdr[1:]); err != nil {
		return nil, "no-hello"
	}
	n, ok := recordLength(hdr, t.s.c.MaxHello)
	if !ok {
		return nil, "not-tls"
	}
	record := make([]byte, 5+n)
	copy(record, hdr[:])
	if _, err := io.ReadFull(t.br, record[5:]); err != nil {
		return nil, "no-hello"
	}
	h, err := parseClientHello(record[5:])
	switch {
	case err != nil:
		return nil, "not-tls"
	case h.ech:
		return nil, "ech"
	case !h.oneName || h.serverName != t.host:
		return nil, "sni-mismatch"
	}
	return record, ""
}

func (t *tunnel) touch() { t.last.Store(int64(time.Since(t.base))) }

// watch ends the tunnel when no byte moved either way for Idle.
func (t *tunnel) watch(done <-chan struct{}) {
	idle := t.s.c.Idle
	timer := time.NewTimer(idle)
	defer timer.Stop()
	for {
		select {
		case <-done:
			return
		case <-timer.C:
			quiet := time.Since(t.base) - time.Duration(t.last.Load())
			if quiet >= idle {
				t.ss.force("idle")
				return
			}
			timer.Reset(idle - quiet)
		}
	}
}

// pump copies src to dst. At the end of src it half-closes dst and lets
// the other direction run on (until its own end or Idle); at any other
// failure it closes both sides. It records srcEnd when src ended and dstEnd
// when writing dst failed, under the session's lock and before it closes or
// half-closes anything, so the side that closed first names the tunnel's
// end when the tunnel ended without force, whichever pump returns first.
// An idle or shutdown force that ends it, also after a half-close, names
// the end itself (session.force).
func (t *tunnel) pump(dst net.Conn, src io.Reader, count *atomic.Int64, srcEnd, dstEnd string) {
	buf := make([]byte, 32<<10)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			t.touch()
			w, werr := dst.Write(buf[:n])
			count.Add(int64(w))
			t.touch()
			if werr != nil {
				t.ss.sourceEnded(dstEnd)
				t.ss.closeAll()
				return
			}
		}
		if err == nil {
			continue
		}
		t.ss.sourceEnded(srcEnd)
		if errors.Is(err, io.EOF) {
			if cw, ok := dst.(interface{ CloseWrite() error }); ok && cw.CloseWrite() == nil {
				t.ss.sideClosed()
				return
			}
		}
		t.ss.closeAll()
		return
	}
}
