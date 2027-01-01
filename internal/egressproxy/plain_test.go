package egressproxy

import (
	"bufio"
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// withPlain serves with the handler f and answers a channel with one value for
// each connection that f got and has left again.
func withPlain(t *testing.T, change func(*Config), f func(ctx context.Context, c *PlainConn)) (*harness, chan struct{}) {
	t.Helper()
	left := make(chan struct{}, 128)
	return start(t, func(c *Config) {
		if change != nil {
			change(c)
		}
		c.Plain = func(ctx context.Context, c *PlainConn) {
			f(ctx, c)
			left <- struct{}{}
		}
	}), left
}

func TestPlainGetsEveryByte(t *testing.T) {
	h, _ := withPlain(t, nil, func(_ context.Context, c *PlainConn) {
		b, _ := io.ReadAll(c)
		c.Write(b)
		c.CloseWrite()
	})
	sent := "POST /a?b=c HTTP/1.1\r\nHost: x\r\n\r\n" + strings.Repeat("body ", 20000)
	for name, cut := range map[string]int{"at once": 0, "in the method": 2, "in the line": 15, "before its end": 21, "after the line": 22} {
		c := h.dial()
		go func() {
			if cut > 0 {
				io.WriteString(c, sent[:cut])
				time.Sleep(20 * time.Millisecond)
			}
			io.WriteString(c, sent[cut:])
			c.CloseWrite()
		}()
		if got, err := io.ReadAll(c); err != nil || string(got) != sent {
			t.Errorf("%s: the handler got %d bytes of %d, %v", name, len(got), len(sent), err)
		}
	}
	if n := h.dialer.calls.Load(); n != 0 {
		t.Errorf("the dialer was called %d times", n)
	}
}

// TestPlainLeavesTheRestAsItIs: with a handler, a CONNECT and whatever is no
// whole request line get the answers and lines that they get without one.
func TestPlainLeavesTheRestAsItIs(t *testing.T) {
	short := func(c *Config) { c.HeaderTime = 500 * time.Millisecond }
	with, left := withPlain(t, short, func(context.Context, *PlainConn) {})
	without := start(t, short)
	for name, sent := range map[string]string{
		"unlisted":          "CONNECT no.example.test:443 HTTP/1.1\r\n\r\n",
		"malformed connect": "CONNECT /x HTTP/1.1\r\n\r\n",
		"no version":        "GET /x\r\n\r\n",
		"another version":   "PRI * HTTP/2.0\r\n\r\n",
		"bare newline":      "GET /x HTTP/1.1\n\n",
		"return inside":     "GET /x\ry HTTP/1.1\r\n\r\n",
		"TLS":               string(helloFor(listed)) + "\n",
		"empty line":        "\r\nGET /x HTTP/1.1\r\n\r\n",
		"too long":          "GET /" + strings.Repeat("x", 5000) + " HTTP/1.1\r\n\r\n",
		"not complete":      "GET /x HT",
		"nothing":           "",
	} {
		ask := func(h *harness) string {
			c := h.dial()
			io.WriteString(c, sent)
			b, _ := io.ReadAll(c)
			return string(b)
		}
		if got, want := ask(with), ask(without); got != want || !strings.HasPrefix(got, "HTTP/1.1 4") {
			t.Errorf("%s: %q, without a handler %q", name, got, want)
		}
	}
	if len(left) != 0 {
		t.Errorf("the handler got %d connections", len(left))
	}
	with.tunnelMoves()
	if _, _, answer := without.connect("no.example.test", nil); answer != refusal(403, "Forbidden") {
		t.Errorf("%q", answer)
	}
}

func TestPlainCountsAgainstTheLimits(t *testing.T) {
	h, left := withPlain(t, func(c *Config) { c.MaxConns, c.MaxAllConns = 2, 2 }, func(_ context.Context, c *PlainConn) {
		c.SetReadDeadline(time.Time{})
		io.Copy(io.Discard, c)
	})
	var held []net.Conn
	for range 2 {
		c := h.dial()
		io.WriteString(c, "GET / HTTP/1.1\r\n\r\n")
		held = append(held, c)
	}
	waitOpen(t, h.s, 2)
	h.refused503("refused reason=busy" + byTest)
	held[0].Close()
	<-left
	waitOpen(t, h.s, 1)

	h.unknown.Store(true)
	h.refused503("refused reason=caller")
	if len(left) != 0 {
		t.Error("the handler got a connection without a known account")
	}
}

func TestPlainEndsWithTheServer(t *testing.T) {
	got, ended := make(chan struct{}), make(chan error, 1)
	h, left := withPlain(t, nil, func(ctx context.Context, c *PlainConn) {
		close(got)
		<-ctx.Done()
		c.SetReadDeadline(time.Time{})
		_, err := io.Copy(io.Discard, c)
		ended <- err
	})
	c := h.dial()
	io.WriteString(c, "GET / HTTP/1.1\r\n\r\n")
	<-got
	h.stop()
	if len(left) != 1 {
		t.Error("Serve ended before the handler")
	}
	if err := <-ended; err == nil {
		t.Error("the handler's connection was not closed")
	}
	expectClosed(t, c)
}

// TestPlainKeepsHeaderTime: a handler that sets no deadline is not held by a
// client that sends its request line alone.
func TestPlainKeepsHeaderTime(t *testing.T) {
	h, left := withPlain(t, func(c *Config) { c.HeaderTime = 500 * time.Millisecond }, func(_ context.Context, c *PlainConn) {
		io.Copy(io.Discard, c)
	})
	io.WriteString(h.dial(), "GET / HTTP/1.1\r\n")
	select {
	case <-left:
	case <-time.After(5 * time.Second):
		t.Fatal("the header time does not hold")
	}
}

func TestPlainLinesShareTheBudget(t *testing.T) {
	h, _ := withPlain(t, func(c *Config) { c.RefusalLinesPerMinute = 3 }, func(_ context.Context, c *PlainConn) {
		c.LogRefusal("plain no")
		c.Log("plain yes")
		io.WriteString(c, "done\r\n\r\n")
	})
	for range 5 {
		c := h.dial()
		io.WriteString(c, "GET / HTTP/1.1\r\n\r\n")
		readAnswer(t, bufio.NewReader(c))
	}
	if _, _, answer := h.connect("no.example.test", nil); answer != refusal(403, "Forbidden") {
		t.Errorf("%q", answer)
	}
	h.stop()
	count := map[string]int{}
	for _, l := range h.log.all() {
		count[l]++
	}
	if len(count) != 3 || count["plain no"+byTest] != 3 || count["plain yes"+byTest] != 5 || count["refused-held count=3"+byTest] != 1 {
		t.Errorf("the journal: %q", h.log.all())
	}
}
