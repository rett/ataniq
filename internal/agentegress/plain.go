package agentegress

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"ataniq/internal/egressproxy"
)

const (
	// maxTunnels is the default of egressproxy.Config.MaxConns. With Config.Ask
	// the tunnels and the provider's requests share these places.
	maxTunnels = 64
	// spareConns is for connections that are neither: their first request is
	// still to come, or it was refused.
	spareConns = 16
)

// routes hands each plain request to its route. It is used only with Config.Ask.
type routes struct {
	ask       *asker
	provider  *provider // nil without an API key
	tunnels   places
	signature string
}

// serve is the egressproxy.Config.Plain of an agent with Config.Ask.
func (s *routes) serve(ctx context.Context, c *egressproxy.PlainConn) {
	h := readHead(c)
	switch {
	case h.no == nil && h.r.RequestURI == AskPath:
		s.ask.serve(ctx, c, h)
	case s.provider != nil:
		if s.tunnels.take() {
			defer s.tunnels.free()
		} else {
			h.no = &refuseBusy
		}
		s.provider.serveHead(ctx, c, h)
	case h.no != nil:
		refusePlain(ctx, c, s.signature, h, *h.no)
	default:
		refusePlain(ctx, c, s.signature, h, refuseRoute)
	}
}

// head is a plain request up to its body.
type head struct {
	r     *http.Request
	br    *bufio.Reader // what follows the header
	no    *refusal      // why r is not served
	start time.Time
}

// readHead reads a request's header. The proxy's header time still bounds the
// read, and no time limit stands afterwards.
func readHead(c *egressproxy.PlainConn) head {
	h := head{start: time.Now()}
	limited := &io.LimitedReader{R: c, N: providerMaxHeader}
	h.br = bufio.NewReader(limited)
	r, err := http.ReadRequest(h.br)
	if err != nil {
		var late net.Error
		switch {
		case limited.N <= 0:
			h.no = &refuseOversized
		case errors.As(err, &late) && late.Timeout():
			h.no = &refuseHeaderTime
		default:
			h.no = &refuseMalformed
		}
		return h
	}
	limited.N = math.MaxInt64
	c.SetReadDeadline(time.Time{})
	h.r = r
	return h
}

// validHeader tells whether every name is an HTTP token, which the parser does
// not ask, and no value has a control character.
func validHeader(h http.Header) bool {
	for name, values := range h {
		for _, c := range []byte(name) {
			if c <= ' ' || c > '~' || strings.IndexByte(`"(),/:;<=>?@[\]{}`, c) >= 0 {
				return false
			}
		}
		for _, v := range values {
			for _, c := range []byte(v) {
				if c < ' ' && c != '\t' || c == 0x7f {
					return false
				}
			}
		}
	}
	return true
}

// expects tells whether the client waits for a 100 before it sends the body. ok
// is false for any other expectation.
func expects(h http.Header) (wait, ok bool) {
	v := h.Values("Expect")
	return len(v) == 1, len(v) == 0 || len(v) == 1 && strings.EqualFold(v[0], "100-continue")
}

func sendContinue(c *egressproxy.PlainConn, signature string) error {
	c.SetWriteDeadline(time.Now().Add(providerAnswerTime))
	_, err := fmt.Fprintf(c, "HTTP/1.1 100 Continue\r\nAtaniq-Egress: %s\r\n\r\n", signature)
	c.SetWriteDeadline(time.Time{})
	return err
}

// refusal is an answer of the helper itself. The texts are fixed, so nothing of
// a request, an error or the key gets into one.
type refusal struct {
	status     int
	word, text string
}

var (
	refuseMalformed  = refusal{400, "malformed", "the request is malformed"}
	refuseBody       = refusal{400, "body", "the request body is malformed or not allowed here"}
	refuseRoute      = refusal{404, "path", "only /ask is served"}
	refuseHeaderTime = refusal{408, "header-time", "the request header did not arrive in time"}
	refuseTooLarge   = refusal{413, "too-large", "the request body is too large"}
	refuseExpect     = refusal{417, "expect", "the expectation is not supported"}
	refuseOversized  = refusal{431, "oversized", "the request header is too large"}
	refuseBusy       = refusal{503, "busy", "too many connections are open"}
	refuseVersion    = refusal{505, "version", "only HTTP/1.1 is served"}
)

// answerJSON is a whole answer of the helper itself, with the signature. extra
// is empty or header lines with their ends. A HEAD gets no body.
func answerJSON(signature string, status int, extra, body string, head bool) string {
	text := fmt.Sprintf("HTTP/1.1 %d %s\r\nAtaniq-Egress: %s\r\n%sContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n",
		status, http.StatusText(status), signature, extra, len(body))
	if head {
		return text
	}
	return text + body
}

// answer is the text of a refusal. allow names the methods for a 405.
func (no refusal) answer(signature, allow string, head bool) string {
	if allow = "Allow: " + allow + "\r\n"; no.status != http.StatusMethodNotAllowed {
		allow = ""
	}
	body := fmt.Sprintf(`{"type":"error","error":{"type":"ataniq_egress","message":"%s"}}`+"\n", no.text)
	return answerJSON(signature, no.status, allow, body, head)
}

// refusePlain refuses a request that belongs to no route, or that is no question.
func refusePlain(ctx context.Context, c *egressproxy.PlainConn, signature string, h head, no refusal) {
	if ctx.Err() != nil {
		return
	}
	c.LogRefusal("refused reason=" + no.word)
	sendAndClose(c, no.answer(signature, "POST", h.r != nil && h.r.Method == http.MethodHead))
}

// sendAndClose answers a client that may still be sending. It takes in what
// comes within providerLinger, so that the close does not take the answer away.
func sendAndClose(c *egressproxy.PlainConn, answer string) {
	defer c.Close()
	c.SetWriteDeadline(time.Now().Add(providerAnswerTime))
	if _, err := io.WriteString(c, answer); err != nil || c.CloseWrite() != nil {
		return
	}
	c.SetReadDeadline(time.Now().Add(providerLinger))
	io.Copy(io.Discard, c)
}

// places bounds what is open at once by its capacity.
type places chan struct{}

func (p places) take() bool {
	select {
	case p <- struct{}{}:
		return true
	default:
		return false
	}
}

func (p places) free() { <-p }

// placedDialer gives each tunnel a place until its end. The proxy counts all
// connections together, and only a dial tells it that one is a tunnel.
type placedDialer struct {
	egressproxy.Dialer
	places places
}

func (d placedDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if !d.places.take() {
		return nil, errors.New("agentegress: too many tunnels are open")
	}
	c, err := d.Dialer.DialContext(ctx, network, address)
	if err != nil || c == nil {
		d.places.free()
		return c, err
	}
	return &placedConn{Conn: c, free: sync.OnceFunc(d.places.free)}, nil
}

type placedConn struct {
	net.Conn
	free func()
}

func (c *placedConn) Close() error {
	defer c.free()
	return c.Conn.Close()
}

// CloseWrite passes on a half-close of the client.
func (c *placedConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return errors.ErrUnsupported
}
