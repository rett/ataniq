package egressproxy

import (
	"bufio"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"io"
	"math/big"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestConnectListedHostTunnels(t *testing.T) {
	t.Run("bytes both ways", func(t *testing.T) {
		var mu sync.Mutex
		t0 := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		calls := 0
		now := func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			calls++
			return t0.Add(time.Duration(calls-1) * 3 * time.Second)
		}
		h := startClock(t, nil, now)
		hello := helloFor(listed)
		early := append(append([]byte(nil), hello...), "early"...)
		c, r, answer := h.connect(listed, early)
		if answer != ok200() {
			t.Fatalf("answer %q, want %q", answer, ok200())
		}
		up := h.takeUpstream()
		got := make([]byte, len(early))
		if _, err := io.ReadFull(up, got); err != nil || !bytes.Equal(got, early) {
			t.Fatalf("the upstream read %q, %v; want the hello and the early bytes", got, err)
		}
		if _, err := up.Write([]byte("pong!")); err != nil {
			t.Fatal(err)
		}
		if b := readN(t, r, 5); b != "pong!" {
			t.Fatalf("the client read %q", b)
		}
		if _, err := c.Write([]byte("more")); err != nil {
			t.Fatal(err)
		}
		if b := readN(t, up, 4); b != "more" {
			t.Fatalf("the upstream read %q", b)
		}
		// Half-close: the client ends its side, the upstream answers on.
		if err := c.CloseWrite(); err != nil {
			t.Fatal(err)
		}
		if b, err := io.ReadAll(up); err != nil || len(b) != 0 {
			t.Fatalf("the upstream did not see the client's end: %q, %v", b, err)
		}
		if _, err := up.Write([]byte("bye")); err != nil {
			t.Fatal(err)
		}
		up.Close()
		if b, err := io.ReadAll(r); err != nil || string(b) != "bye" {
			t.Fatalf("the client read %q, %v after its half-close", b, err)
		}
		want := fmt.Sprintf("tunnel host=%s port=443 up=%d down=8 seconds=3%s end=client-closed", listed, len(early)+4, byTest)
		if line := h.log.wait(t, "tunnel "); line != want {
			t.Fatalf("journal %q, want %q", line, want)
		}
		h.dialer.mu.Lock()
		addrs := h.dialer.addrs
		h.dialer.mu.Unlock()
		if len(addrs) != 1 || addrs[0] != "tcp "+listed+":443" {
			t.Fatalf("dials %q", addrs)
		}
	})
	t.Run("a real TLS handshake", func(t *testing.T) {
		h := start(t, nil)
		cert, pool := testCert(t, listed)
		c, r, answer := h.connect(listed, nil)
		if answer != ok200() {
			t.Fatalf("answer %q", answer)
		}
		served := make(chan error, 1)
		go func() {
			up := h.takeUpstream()
			s := tls.Server(up, &tls.Config{Certificates: []tls.Certificate{cert}})
			if err := s.Handshake(); err != nil {
				served <- err
				return
			}
			_, err := s.Write([]byte("hello over TLS"))
			s.Close()
			served <- err
		}()
		tc := tls.Client(bufConn{c, r}, &tls.Config{ServerName: listed, RootCAs: pool})
		if err := tc.Handshake(); err != nil {
			t.Fatalf("handshake through the proxy: %v", err)
		}
		if b := readN(t, tc, len("hello over TLS")); b != "hello over TLS" {
			t.Fatalf("read %q", b)
		}
		if err := <-served; err != nil {
			t.Fatal(err)
		}
		tc.Close()
		if line := h.log.wait(t, "tunnel "); !strings.HasPrefix(line, "tunnel host="+listed+" port=443 up=") {
			t.Fatalf("journal %q", line)
		}
	})
}

func TestRefusalsAreSigned(t *testing.T) {
	long := "CONNECT " + listed + ":443 HTTP/1.1\r\nX-Pad: " + strings.Repeat("p", 5000) + "\r\n\r\n"
	cases := []struct {
		name, request string
		dial          string
		code          int
		text, reason  string
		slow          bool
	}{
		{"method", "GET http://" + listed + "/ HTTP/1.1\r\nHost: " + listed + "\r\n\r\n", "", 405, "Method Not Allowed", "method", false},
		{"not listed", "CONNECT unlisted.example.test:443 HTTP/1.1\r\n\r\n", "", 403, "Forbidden", "not-listed", false},
		{"IPv4 literal", "CONNECT 192.0.2.1:443 HTTP/1.1\r\n\r\n", "", 403, "Forbidden", "literal", false},
		{"IPv6 literal", "CONNECT [2001:db8::1]:443 HTTP/1.1\r\n\r\n", "", 403, "Forbidden", "literal", false},
		{"upper case", "CONNECT API.example.test:443 HTTP/1.1\r\n\r\n", "", 403, "Forbidden", "not-listed", false},
		{"trailing dot", "CONNECT " + listed + ".:443 HTTP/1.1\r\n\r\n", "", 403, "Forbidden", "not-listed", false},
		{"port 80", "CONNECT " + listed + ":80 HTTP/1.1\r\n\r\n", "", 403, "Forbidden", "port", false},
		{"malformed", "CONNECT " + listed + " HTTP/1.1\r\n\r\n", "", 400, "Bad Request", "malformed", false},
		{"bare LF", "CONNECT " + listed + ":443 HTTP/1.1\n\n", "", 400, "Bad Request", "malformed", false},
		{"oversized", long, "", 431, "Request Header Fields Too Large", "oversized", false},
		{"slow header", "CONNECT " + listed + ":443 HTTP/1.1\r\nHost: ", "", 408, "Request Timeout", "header-time", true},
		{"dial failure", "CONNECT " + listed + ":443 HTTP/1.1\r\n\r\n", "fail", 502, "Bad Gateway", "dial", false},
		{"dial outlasts DialTime", "CONNECT " + listed + ":443 HTTP/1.1\r\n\r\n", "hang", 502, "Bad Gateway", "dial", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := start(t, func(c *Config) { c.HeaderTime = 300 * time.Millisecond })
			if tc.dial != "" {
				h.dialer.setMode(tc.dial)
			}
			c := h.dial()
			began := time.Now()
			if _, err := io.WriteString(c, tc.request); err != nil {
				t.Fatal(err)
			}
			r := bufio.NewReader(c)
			if got, want := readAnswer(t, r), refusal(tc.code, tc.text); got != want {
				t.Fatalf("answer %q, want %q", got, want)
			}
			expectClosed(t, r)
			if tc.dial == "hang" {
				if d := time.Since(began); d < time.Second || d > 5*time.Second {
					t.Fatalf("the dial refusal came after %v, want DialTime", d)
				}
			}
			line := h.log.wait(t, "refused ")
			if !strings.HasPrefix(line, "refused reason="+tc.reason) {
				t.Fatalf("journal %q, want reason %s", line, tc.reason)
			}
			if tc.slow && line != "refused reason=header-time"+byTest+" host="+listed {
				t.Fatalf("journal %q", line)
			}
		})
	}
}

func TestRefusalMakesNoDial(t *testing.T) {
	h := start(t, func(c *Config) { c.HeaderTime = 300 * time.Millisecond })
	for _, tc := range []struct{ name, request, answer string }{
		{"405", "PUT /x HTTP/1.1\r\n\r\n", refusal(405, "Method Not Allowed")},
		{"403 not listed", "CONNECT never-resolved.example.test:443 HTTP/1.1\r\n\r\n", refusal(403, "Forbidden")},
		{"403 literal", "CONNECT 198.51.100.7:443 HTTP/1.1\r\n\r\n", refusal(403, "Forbidden")},
		{"403 port", "CONNECT " + listed + ":8443 HTTP/1.1\r\n\r\n", refusal(403, "Forbidden")},
		{"400", "CONNECT\r\n\r\n", refusal(400, "Bad Request")},
		{"431", "CONNECT " + listed + ":443 HTTP/1.1\r\nX: " + strings.Repeat("x", 4100) + "\r\n\r\n", refusal(431, "Request Header Fields Too Large")},
		{"408", "CONNECT " + listed + ":443 HTTP/1.1\r\n", refusal(408, "Request Timeout")},
	} {
		c := h.dial()
		if _, err := io.WriteString(c, tc.request); err != nil {
			t.Fatal(err)
		}
		if got := readAnswer(t, bufio.NewReader(c)); got != tc.answer {
			t.Fatalf("%s: answer %q", tc.name, got)
		}
		if n := h.dialer.calls.Load(); n != 0 {
			t.Fatalf("%s: the dialer was called %d times", tc.name, n)
		}
	}

	// 503: the second connection beyond MaxConns 1.
	b := start(t, func(c *Config) { c.MaxConns = 1 })
	first := b.dial()
	io.WriteString(first, "CONNECT "+listed)
	waitOpen(t, b.s, 1)
	second := b.dial()
	io.WriteString(second, "CONNECT "+listed+":443 HTTP/1.1\r\n\r\n")
	if got := readAnswer(t, bufio.NewReader(second)); got != refusal(503, "Service Unavailable") {
		t.Fatalf("503: answer %q", got)
	}
	if n := b.dialer.calls.Load(); n != 0 {
		t.Fatalf("503: the dialer was called %d times", n)
	}
	if line := b.log.wait(t, "refused "); line != "refused reason=busy"+byTest {
		t.Fatalf("journal %q", line)
	}
}

// waitOpen waits until the server counts n open connections.
func waitOpen(t *testing.T, s *Server, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		got := len(s.open)
		s.mu.Unlock()
		if got == n {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("the server did not reach %d open connections", n)
}

func TestBusyAt64Connections(t *testing.T) {
	h := start(t, nil)
	// Four tunnels wait for their hello; sixty connections are still in
	// their header phase, some with part of a request line.
	for i := 0; i < 4; i++ {
		if _, _, answer := h.connect(listed, nil); answer != ok200() {
			t.Fatalf("tunnel %d: %q", i, answer)
		}
	}
	var waiting []*net.TCPConn
	for i := 0; i < 60; i++ {
		c := h.dial()
		if i%2 == 0 {
			io.WriteString(c, "CONNECT "+listed)
		}
		waiting = append(waiting, c)
	}
	waitOpen(t, h.s, 64)
	c := h.dial()
	if got := readAnswer(t, bufio.NewReader(c)); got != refusal(503, "Service Unavailable") {
		t.Fatalf("the 65th connection: %q", got)
	}
	if n := h.dialer.calls.Load(); n != 4 {
		t.Fatalf("the dialer was called %d times, want 4", n)
	}
	if line := h.log.wait(t, "refused "); line != "refused reason=busy"+byTest {
		t.Fatalf("journal %q", line)
	}
	// A closed connection frees its place.
	waiting[0].Close()
	waitOpen(t, h.s, 63)
	if _, _, answer := h.connect(listed, nil); answer != ok200() {
		t.Fatalf("after a close: %q", answer)
	}
}

// helloEnd sends a CONNECT for listed and then first, and checks that both
// sides close with the journal's end.
func helloEnd(t *testing.T, first []byte, end string) {
	t.Helper()
	h := start(t, nil)
	c, r, answer := h.connect(listed, nil)
	if answer != ok200() {
		t.Fatalf("answer %q", answer)
	}
	if _, err := c.Write(first); err != nil {
		t.Fatal(err)
	}
	up := h.takeUpstream()
	expectClosed(t, r)
	expectClosed(t, up)
	want := "tunnel host=" + listed + " port=443 up=0 down=0 seconds=0" + byTest + " end=" + end
	if line := h.log.wait(t, "tunnel "); line != want {
		t.Fatalf("journal %q, want %q", line, want)
	}
}

func TestSNIMustEqualConnectHost(t *testing.T) {
	t.Run("another listed name", func(t *testing.T) { helloEnd(t, helloFor("other.example.test"), "sni-mismatch") })
	t.Run("upper case", func(t *testing.T) { helloEnd(t, helloFor("API.example.test"), "sni-mismatch") })
	t.Run("no server name", func(t *testing.T) { helloEnd(t, record(helloBody(helloSpec{})), "sni-mismatch") })
	t.Run("two names", func(t *testing.T) {
		helloEnd(t, record(helloBody(helloSpec{names: []string{listed, listed}})), "sni-mismatch")
	})
	t.Run("not a host_name", func(t *testing.T) {
		helloEnd(t, record(helloBody(helloSpec{names: []string{listed}, nameType: 1})), "sni-mismatch")
	})
}

func TestECHRefused(t *testing.T) {
	helloEnd(t, record(helloBody(helloSpec{names: []string{listed}, ech: true})), "ech")
}

func TestNonTLSFirstRecordCloses(t *testing.T) {
	t.Run("plain HTTP", func(t *testing.T) { helloEnd(t, []byte("GET / HTTP/1.1\r\nHost: x\r\n\r\n"), "not-tls") })
	t.Run("application data", func(t *testing.T) {
		helloEnd(t, []byte{23, 3, 3, 0, 4, 1, 2, 3, 4}, "not-tls")
	})
	t.Run("record over MaxHello", func(t *testing.T) { helloEnd(t, []byte{22, 3, 1, 0x40, 0x01}, "not-tls") })
	t.Run("not a ClientHello", func(t *testing.T) {
		body := helloBody(helloSpec{names: []string{listed}})
		body[0] = 2
		helloEnd(t, record(body), "not-tls")
	})
	t.Run("a hello split over two records", func(t *testing.T) {
		body := helloBody(helloSpec{names: []string{listed}})
		helloEnd(t, append(record(body[:20]), record(body[20:])...), "not-tls")
	})
}

func TestCloseBeforeHelloIsNoHello(t *testing.T) {
	h := start(t, nil)
	c, _, answer := h.connect(listed, nil)
	if answer != ok200() {
		t.Fatalf("answer %q", answer)
	}
	up := h.takeUpstream()
	c.Close()
	expectClosed(t, up)
	want := "tunnel host=" + listed + " port=443 up=0 down=0 seconds=0" + byTest + " end=no-hello"
	if line := h.log.wait(t, "tunnel "); line != want {
		t.Fatalf("journal %q, want %q", line, want)
	}
	if refusals := strings.Join(h.log.all(), "\n"); strings.Contains(refusals, "refused") {
		t.Fatalf("a close before the hello logged a refusal: %q", refusals)
	}
}

func TestIdleCloses(t *testing.T) {
	h := start(t, func(c *Config) { c.Idle = 300 * time.Millisecond })
	hello := helloFor(listed)
	_, r, answer := h.connect(listed, hello)
	if answer != ok200() {
		t.Fatalf("answer %q", answer)
	}
	up := h.takeUpstream()
	if b := readN(t, up, len(hello)); b != string(hello) {
		t.Fatal("the hello did not reach the upstream")
	}
	began := time.Now()
	expectClosed(t, r)
	expectClosed(t, up)
	if d := time.Since(began); d < 250*time.Millisecond {
		t.Fatalf("closed after %v, before the idle time", d)
	}
	line := h.log.wait(t, "tunnel ")
	if want := fmt.Sprintf("up=%d down=0", len(hello)); !strings.Contains(line, want) || !strings.HasSuffix(line, " end=idle") {
		t.Fatalf("journal %q", line)
	}
}

func TestNoTotalCap(t *testing.T) {
	const idle = 400 * time.Millisecond
	h := start(t, func(c *Config) { c.Idle = idle })
	c, r, answer := h.connect(listed, helloFor(listed))
	if answer != ok200() {
		t.Fatalf("answer %q", answer)
	}
	up := h.takeUpstream()
	readN(t, up, len(helloFor(listed)))
	// Steady bytes, first one way and then the other, past five idle
	// periods: each direction alone keeps the tunnel.
	end := time.Now().Add(5 * idle)
	for i := 0; time.Now().Before(end); i++ {
		if time.Now().Before(end.Add(-5 * idle / 2)) {
			c.Write([]byte{byte(i)})
			if b := readN(t, up, 1); b != string([]byte{byte(i)}) {
				t.Fatalf("up byte %d: %q", i, b)
			}
		} else {
			up.Write([]byte{byte(i)})
			if b := readN(t, r, 1); b != string([]byte{byte(i)}) {
				t.Fatalf("down byte %d: %q", i, b)
			}
		}
		time.Sleep(idle / 4)
	}
	for _, l := range h.log.all() {
		if strings.HasPrefix(l, "tunnel ") {
			t.Fatalf("the tunnel ended while bytes moved: %q", l)
		}
	}
	// The client closes first; once the upstream saw that, it closes too,
	// so both directions end without force.
	c.Close()
	expectClosed(t, up)
	up.Close()
	if line := h.log.wait(t, "tunnel "); !strings.HasSuffix(line, " end=client-closed") {
		t.Fatalf("journal %q", line)
	}
}

func TestJournalHoldsNoContent(t *testing.T) {
	h := start(t, func(c *Config) { c.HeaderTime = 300 * time.Millisecond })
	marks := []string{"header-mark-7f3a", "payload-mark-91c2", "hello-mark-5d0e", "secret-mark-c4b8",
		"path-mark-2b6d", "query-mark-e81f", "slow-path-mark-0a94", "slow-query-mark-77c3"}
	hello := record(helloBody(helloSpec{names: []string{listed}, extra: []byte(marks[2])}))
	c := h.dial()
	io.WriteString(c, "CONNECT "+listed+":443 HTTP/1.1\r\nProxy-Authorization: Basic "+marks[0]+"\r\n\r\n")
	c.Write(hello)
	r := bufio.NewReader(c)
	if answer := readAnswer(t, r); answer != ok200() {
		t.Fatalf("answer %q", answer)
	}
	up := h.takeUpstream()
	readN(t, up, len(hello))
	io.WriteString(c, marks[1])
	readN(t, up, len(marks[1]))
	io.WriteString(up, marks[3])
	readN(t, r, len(marks[3]))
	c.Close()
	up.Close()
	h.log.wait(t, "tunnel ")
	// A refused request with the marks in its headers.
	refused := h.dial()
	io.WriteString(refused, "CONNECT unlisted.example.test:443 HTTP/1.1\r\nCookie: "+marks[0]+"\r\n\r\n"+marks[1])
	readAnswer(t, bufio.NewReader(refused))
	h.log.wait(t, "refused ")
	// A hello that is refused carries a mark too.
	_, r2, _ := h.connect(listed, record(helloBody(helloSpec{names: []string{"other.example.test"}, extra: []byte(marks[2])})))
	expectClosed(t, r2)
	h.log.wait(t, "tunnel host="+listed+" port=443 up=0 down=0 seconds=0"+byTest+" end=sni-mismatch")
	// Another method's target carries a path and a query: neither the 405
	// nor the 408 after its request line names it.
	other := h.dial()
	io.WriteString(other, "GET /"+marks[4]+"?q="+marks[5]+" HTTP/1.1\r\nHost: "+listed+"\r\n\r\n")
	if got := readAnswer(t, bufio.NewReader(other)); got != refusal(405, "Method Not Allowed") {
		t.Fatalf("answer %q", got)
	}
	h.log.wait(t, "refused reason=method")
	slow := h.dial()
	io.WriteString(slow, "POST /"+marks[6]+"?q="+marks[7]+" HTTP/1.1\r\nHost: ")
	if got := readAnswer(t, bufio.NewReader(slow)); got != refusal(408, "Request Timeout") {
		t.Fatalf("answer %q", got)
	}
	h.log.wait(t, "refused reason=header-time")
	h.stop()
	lines := h.log.all()
	if len(lines) != 5 || lines[3] != "refused reason=method"+byTest || lines[4] != "refused reason=header-time"+byTest {
		t.Fatalf("journal %q", lines)
	}
	for _, l := range lines {
		for _, m := range append(marks, "Proxy-Authorization", "Cookie", "Basic") {
			if strings.Contains(l, m) {
				t.Fatalf("the journal line %q holds %q", l, m)
			}
		}
	}
}

// TestHostsOnlyLogsNoOtherText: with HostsOnly a refusal line has a host name or
// an address, cut to 64 bytes, and nothing else that the client wrote.
func TestHostsOnlyLogsNoOtherText(t *testing.T) {
	label := strings.Repeat("a", 60)
	long := strings.Join([]string{label, label, label, "example.test"}, ".")
	const word = "(not a host name)"
	h := start(t, func(c *Config) {
		c.HostsOnly = true
		c.RefusalLinesPerMinute = 100
	})
	for _, tc := range []struct{ host, reason, want string }{
		{"unlisted.example.test", "not-listed", "unlisted.example.test"},
		{"192.0.2.1", "literal", "192.0.2.1"},
		{"[2001:db8::1]", "literal", "[2001:db8::1]"},
		{"2001:db8::1", "literal", "2001:db8::1"},
		{long, "not-listed", long[:64]},
		{"/home/marked/file", "not-listed", word},
		{"unlisted.example.test/marked", "not-listed", word},
		{"unlisted.example.test?q=marked", "not-listed", word},
		{"marked@unlisted.example.test", "not-listed", word},
		{"marked\x01.example.test", "not-listed", word},
		{"marked\tuid=0", "not-listed", word},
		{"marked\x7f.example.test", "not-listed", word},
		{"mark\xc3\xa9d.example.test", "not-listed", word},
		{"marked", "not-listed", word},
		{strings.Repeat("marked.", 40) + "test", "not-listed", word},
		{strings.Repeat("m", 1500), "not-listed", word},
		{"[/home/marked]", "literal", word},
		{"[fe80::1%/home/marked]", "literal", word},
		{"fe80::1%marked", "literal", word},
	} {
		before := len(h.log.all())
		if _, _, answer := h.connect(tc.host, nil); answer != refusal(403, "Forbidden") {
			t.Fatalf("%q: answer %q", tc.host, answer)
		}
		want := "refused reason=" + tc.reason + byTest + " host=" + tc.want
		if got := h.log.all()[before:]; !slices.Equal(got, []string{want}) {
			t.Errorf("%q: journal %q, want %q", tc.host, got, want)
		}
	}
	if n := h.dialer.calls.Load(); n != 0 {
		t.Errorf("%d dials", n)
	}
}

func TestRefusedHostEscapedAndCut(t *testing.T) {
	h := start(t, nil)
	for _, tc := range []struct{ host, want string }{
		{"\xc3\xa9vil\x01\x7fa=b\\c\t" + strings.Repeat("a", 100), `\xc3\xa9vil\x01\x7fa\x3db\x5cc\x09` + strings.Repeat("a", 64-len(`\xc3\xa9vil\x01\x7fa\x3db\x5cc\x09`))},
		{strings.Repeat("b", 62) + "\x01", strings.Repeat("b", 62)},
		{"ok.example.test", "ok.example.test"},
	} {
		c := h.dial()
		io.WriteString(c, "CONNECT "+tc.host+":443 HTTP/1.1\r\n\r\n")
		if got := readAnswer(t, bufio.NewReader(c)); got != refusal(403, "Forbidden") {
			t.Fatalf("%q: answer %q", tc.host, got)
		}
		want := "refused reason=not-listed" + byTest + " host=" + tc.want
		if line := h.log.wait(t, want); line != want {
			t.Fatalf("journal %q, want %q", line, want)
		}
		if len(tc.want) > 64 {
			t.Fatalf("the test's host %q is over 64 bytes", tc.want)
		}
	}
	for _, l := range h.log.all() {
		for i := 0; i < len(l); i++ {
			if l[i] < 0x20 || l[i] > 0x7e {
				t.Fatalf("the journal line %q holds byte %#x", l, l[i])
			}
		}
	}
	// Malformed and oversized name no host.
	for _, req := range []string{"CONNECT \x01bad HTTP/1.1\r\n\r\n", "CONNECT " + listed + ":443 HTTP/1.1\r\nX: " + strings.Repeat("y", 5000) + "\r\n\r\n"} {
		c := h.dial()
		io.WriteString(c, req)
		readAnswer(t, bufio.NewReader(c))
	}
	h.stop()
	lines := h.log.all()
	if got := lines[len(lines)-2:]; got[0] != "refused reason=malformed"+byTest || got[1] != "refused reason=oversized"+byTest {
		t.Fatalf("journal %q", got)
	}
}

func TestRefusalLinesLimited(t *testing.T) {
	h := start(t, func(c *Config) { c.RefusalLinesPerMinute = 3 })
	refuse := func(n int) {
		for i := 0; i < n; i++ {
			c := h.dial()
			io.WriteString(c, "GET / HTTP/1.1\r\n\r\n")
			if got := readAnswer(t, bufio.NewReader(c)); got != refusal(405, "Method Not Allowed") {
				t.Fatalf("answer %q", got)
			}
			c.Close()
		}
	}
	refuse(5)
	// A tunnel with an accepted hello is never held, also with the budget
	// spent: it sends a hello, and both sides then close.
	hello := helloFor(listed)
	c, _, answer := h.connect(listed, hello)
	if answer != ok200() {
		t.Fatalf("answer %q", answer)
	}
	up := h.takeUpstream()
	if got := readN(t, up, len(hello)); got != string(hello) {
		t.Fatalf("the upstream read %q", got)
	}
	up.Close()
	c.Close()
	if line := h.log.wait(t, "tunnel "); !strings.Contains(line, fmt.Sprintf(" up=%d ", len(hello))) {
		t.Fatalf("journal %q, want the tunnel that carried the hello", line)
	}
	count := func(prefix string) int {
		n := 0
		for _, l := range h.log.all() {
			if strings.HasPrefix(l, prefix) {
				n++
			}
		}
		return n
	}
	if n := count("refused reason="); n != 3 {
		t.Fatalf("%d refusal lines in the minute, want 3: %q", n, h.log.all())
	}
	h.minute <- time.Now()
	h.log.wait(t, "refused-held count=2"+byTest)
	refuse(1)
	deadline := time.Now().Add(5 * time.Second)
	for count("refused reason=") != 4 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if n := count("refused reason="); n != 4 {
		t.Fatalf("the new minute's refusal was not written: %q", h.log.all())
	}
	// A minute with nothing held writes no held line.
	h.minute <- time.Now()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if counted(h.s, testUID).shown == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the minute did not end")
		}
	}
	refuse(3)
	h.stop()
	if n := count("refused-held "); n != 1 {
		t.Fatalf("%d held lines, want 1: %q", n, h.log.all())
	}
}

func TestEarlyTunnelEndsShareTheRefusalBudget(t *testing.T) {
	h := start(t, func(c *Config) { c.RefusalLinesPerMinute = 3 })
	// spent waits until this minute's budget has counted n lines, written
	// or held.
	spent := func(n int) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			u := counted(h.s, testUID)
			got := u.shown + u.held
			if got == n {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("the budget counted %d lines, want %d: %q", got, n, h.log.all())
			}
		}
	}
	lines := func(prefix string) []string {
		var got []string
		for _, l := range h.log.all() {
			if strings.HasPrefix(l, prefix) {
				got = append(got, l)
			}
		}
		return got
	}
	earlyEnd := func(first []byte) {
		t.Helper()
		c, r, answer := h.connect(listed, first)
		if answer != ok200() {
			t.Fatalf("answer %q", answer)
		}
		up := h.takeUpstream()
		if first == nil {
			c.Close()
		} else {
			expectClosed(t, r)
		}
		expectClosed(t, up)
	}
	// Five early ends, one of each and a second no-hello, in a minute
	// with a budget of 3.
	ends := []struct {
		first []byte
		end   string
	}{
		{nil, "no-hello"},
		{[]byte("GET / HTTP/1.1\r\nHost: x\r\n\r\n"), "not-tls"},
		{helloFor("other.example.test"), "sni-mismatch"},
		{record(helloBody(helloSpec{names: []string{listed}, ech: true})), "ech"},
		{nil, "no-hello"},
	}
	for i, e := range ends {
		earlyEnd(e.first)
		spent(i + 1)
	}
	got := lines("tunnel ")
	if len(got) != 3 {
		t.Fatalf("%d tunnel lines in the minute, want the budget of 3: %q", len(got), h.log.all())
	}
	for i, l := range got {
		if want := "tunnel host=" + listed + " port=443 up=0 down=0 seconds=0" + byTest + " end=" + ends[i].end; l != want {
			t.Fatalf("line %d is %q, want %q", i, l, want)
		}
	}
	// A refusal is held in the same count.
	c := h.dial()
	io.WriteString(c, "GET / HTTP/1.1\r\n\r\n")
	if got := readAnswer(t, bufio.NewReader(c)); got != refusal(405, "Method Not Allowed") {
		t.Fatalf("answer %q", got)
	}
	c.Close()
	spent(6)
	if got := lines("refused reason="); len(got) != 0 {
		t.Fatalf("a refusal was written over the budget: %q", got)
	}
	// A tunnel with an accepted hello is always logged.
	hello := helloFor(listed)
	c, _, answer := h.connect(listed, hello)
	if answer != ok200() {
		t.Fatalf("answer %q", answer)
	}
	up := h.takeUpstream()
	if got := readN(t, up, len(hello)); got != string(hello) {
		t.Fatalf("the upstream read %q", got)
	}
	up.Close()
	c.Close()
	want := fmt.Sprintf("tunnel host=%s port=443 up=%d down=0 seconds=", listed, len(hello))
	for deadline := time.Now().Add(5 * time.Second); len(lines(want)) != 1; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the tunnel with a hello was not logged: %q", h.log.all())
		}
	}
	if held := counted(h.s, testUID).held; held != 3 {
		t.Fatalf("%d lines held, want 3", held)
	}
	// The minute's end writes one count of the two early ends and the
	// refusal; the next minute writes an early end again.
	h.minute <- time.Now()
	h.log.wait(t, "refused-held count=3"+byTest)
	earlyEnd(nil)
	for deadline := time.Now().Add(5 * time.Second); len(lines("tunnel ")) != 5; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the new minute's early end was not written: %q", h.log.all())
		}
	}
	h.stop()
	if got := lines("refused-held "); len(got) != 1 {
		t.Fatalf("held lines %q, want one", got)
	}
}

func TestShutdownEndsTunnels(t *testing.T) {
	t.Run("open tunnel", func(t *testing.T) {
		h := start(t, nil)
		_, r, answer := h.connect(listed, helloFor(listed))
		if answer != ok200() {
			t.Fatalf("answer %q", answer)
		}
		up := h.takeUpstream()
		readN(t, up, len(helloFor(listed)))
		waiting := h.dial()
		io.WriteString(waiting, "CONNECT "+listed)
		waitOpen(t, h.s, 2)
		h.stop()
		expectClosed(t, r)
		expectClosed(t, up)
		expectClosed(t, waiting)
		lines := h.log.all()
		if len(lines) != 1 || !strings.HasSuffix(lines[0], " end=shutdown") {
			t.Fatalf("journal %q", lines)
		}
	})
	// A force that ends a tunnel names the end, also after one side
	// half-closed first.
	halfClosed := func(t *testing.T, change func(*Config), end func(*harness)) string {
		h := start(t, change)
		c, r, answer := h.connect(listed, helloFor(listed))
		if answer != ok200() {
			t.Fatalf("answer %q", answer)
		}
		up := h.takeUpstream()
		readN(t, up, len(helloFor(listed)))
		if err := c.CloseWrite(); err != nil {
			t.Fatal(err)
		}
		expectClosed(t, up)
		end(h)
		expectClosed(t, r)
		return h.log.wait(t, "tunnel ")
	}
	t.Run("shutdown after a client half-close", func(t *testing.T) {
		line := halfClosed(t, nil, func(h *harness) { h.stop() })
		if !strings.HasSuffix(line, " end=shutdown") {
			t.Fatalf("journal %q", line)
		}
	})
	t.Run("idle after a client half-close", func(t *testing.T) {
		line := halfClosed(t, func(c *Config) { c.Idle = 300 * time.Millisecond }, func(*harness) {})
		if !strings.HasSuffix(line, " end=idle") {
			t.Fatalf("journal %q", line)
		}
	})
}

func TestNewRefusesBadConfig(t *testing.T) {
	good := func() Config {
		return Config{Hosts: []string{listed}, Port: 443, Signature: signature, Dialer: &fakeDialer{}, Log: func(string) {}, DialTime: 5 * time.Second}
	}
	if _, err := New(good()); err != nil {
		t.Fatalf("a good configuration: %v", err)
	}
	for name, change := range map[string]func(*Config){
		"no hosts":          func(c *Config) { c.Hosts = nil },
		"upper case":        func(c *Config) { c.Hosts = []string{"API.example.test"} },
		"IPv4 literal":      func(c *Config) { c.Hosts = []string{"192.0.2.1"} },
		"IPv6 literal":      func(c *Config) { c.Hosts = []string{"2001:db8::1"} },
		"bracketed literal": func(c *Config) { c.Hosts = []string{"[2001:db8::1]"} },
		"trailing dot":      func(c *Config) { c.Hosts = []string{listed + "."} },
		"wildcard":          func(c *Config) { c.Hosts = []string{"*.example.test"} },
		"port":              func(c *Config) { c.Hosts = []string{listed + ":443"} },
		"empty name":        func(c *Config) { c.Hosts = []string{""} },
		"one label":         func(c *Config) { c.Hosts = []string{"localhost"} },
		"empty label":       func(c *Config) { c.Hosts = []string{"api..example.test"} },
		"numeric last":      func(c *Config) { c.Hosts = []string{"host.123"} },
		"hyphen end":        func(c *Config) { c.Hosts = []string{"api-.example.test"} },
		"space":             func(c *Config) { c.Hosts = []string{"api example.test"} },
		"duplicate":         func(c *Config) { c.Hosts = []string{listed, listed} },
		"port 80":           func(c *Config) { c.Port = 80 },
		"port 0":            func(c *Config) { c.Port = 0 },
		"empty signature":   func(c *Config) { c.Signature = "" },
		"long signature":    func(c *Config) { c.Signature = strings.Repeat("s", 129) },
		"CR in signature":   func(c *Config) { c.Signature = "a\rb" },
		"LF in signature":   func(c *Config) { c.Signature = "a\nb" },
		"non-ASCII":         func(c *Config) { c.Signature = "sig\xc3\xa9" },
		"edge space":        func(c *Config) { c.Signature = " sig" },
		"nil dialer":        func(c *Config) { c.Dialer = nil },
		"nil log":           func(c *Config) { c.Log = nil },
		"dial time zero":    func(c *Config) { c.DialTime = 0 },
		"dial time short":   func(c *Config) { c.DialTime = time.Second - 1 },
		"dial time over 30": func(c *Config) { c.DialTime = 30*time.Second + 1 },
		"negative limit":    func(c *Config) { c.MaxConns = -1 },
		"negative shared":   func(c *Config) { c.MaxAllConns = -1 },
		"shared below own":  func(c *Config) { c.MaxConns, c.MaxAllConns = 3, 2 },
		"own over default":  func(c *Config) { c.MaxConns = 513 },
		"hello over 16384":  func(c *Config) { c.MaxHello = 16385 },
	} {
		c := good()
		change(&c)
		if s, err := New(c); err == nil || s != nil {
			t.Errorf("%s: New accepted %+v", name, c)
		}
	}
	for _, d := range []time.Duration{time.Second, 30 * time.Second} {
		c := good()
		c.DialTime = d
		if _, err := New(c); err != nil {
			t.Errorf("dial time %v: %v", d, err)
		}
	}
	c := good()
	c.Signature = strings.Repeat("s", 128)
	s, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	if s.c.MaxHeader != 4096 || s.c.HeaderTime != 10*time.Second || s.c.HelloTime != 10*time.Second || s.c.MaxHello != 16384 ||
		s.c.Idle != 15*time.Minute || s.c.MaxConns != 64 || s.c.MaxAllConns != 512 || s.c.RefusalLinesPerMinute != 10 || s.c.DialTime != 5*time.Second {
		t.Fatalf("defaults %+v", s.c)
	}
}

func readN(t *testing.T, r io.Reader, n int) string {
	t.Helper()
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		t.Fatalf("reading %d bytes: %v (%q)", n, err, b)
	}
	return string(b)
}

// bufConn reads through the reader that read the proxy's answer.
type bufConn struct {
	net.Conn
	r *bufio.Reader
}

func (c bufConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// testCert is a self-signed certificate for name and the pool that trusts it.
func testCert(t *testing.T, name string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, pool
}
