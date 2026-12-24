package egressproxy

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// otherUID is a second account, above testUID.
const otherUID = testUID + 1

// byOther is the uid member of otherUID's journal lines.
var byOther = fmt.Sprintf(" uid=%d", otherUID)

// patient lets no waiting connection end by itself during a test.
func patient(c *Config) { c.HeaderTime, c.HelloTime = time.Minute, time.Minute }

// hold opens n connections that send nothing and waits until the server
// counts all of them, with the open ones before.
func (h *harness) hold(n, before int) []*net.TCPConn {
	h.t.Helper()
	var held []*net.TCPConn
	for range n {
		held = append(held, h.dial())
	}
	waitOpen(h.t, h.s, before+n)
	return held
}

// refused503 checks that the next connection gets the signed 503 and that the
// journal then holds line. The client sends nothing first: this answer comes
// without a drain, so a client that already sent bytes can see a reset.
func (h *harness) refused503(line string) {
	h.t.Helper()
	r := bufio.NewReader(h.dial())
	if got := readAnswer(h.t, r); got != refusal(503, "Service Unavailable") {
		h.t.Fatalf("answer %q, want the signed 503", got)
	}
	expectClosed(h.t, r)
	if all := h.log.all(); len(all) == 0 || all[len(all)-1] != line {
		h.t.Fatalf("journal %q, want the last line %q", all, line)
	}
}

// refused405 makes n refusals, each answered before the next.
func (h *harness) refused405(n int) {
	h.t.Helper()
	for range n {
		c := h.dial()
		io.WriteString(c, "GET / HTTP/1.1\r\n\r\n")
		if got := readAnswer(h.t, bufio.NewReader(c)); got != refusal(405, "Method Not Allowed") {
			h.t.Fatalf("answer %q", got)
		}
		c.Close()
	}
}

// tunnelMoves opens a tunnel and moves its hello and bytes both ways.
func (h *harness) tunnelMoves() (*net.TCPConn, net.Conn) {
	h.t.Helper()
	hello := helloFor(listed)
	c, r, answer := h.connect(listed, hello)
	if answer != ok200() {
		h.t.Fatalf("answer %q", answer)
	}
	up := h.takeUpstream()
	if got := readN(h.t, up, len(hello)); got != string(hello) {
		h.t.Fatalf("the upstream read %q", got)
	}
	io.WriteString(up, "down")
	if got := readN(h.t, r, 4); got != "down" {
		h.t.Fatalf("the client read %q", got)
	}
	io.WriteString(c, "up")
	if got := readN(h.t, up, 2); got != "up" {
		h.t.Fatalf("the upstream read %q", got)
	}
	return c, up
}

// waitRecords waits until the server holds n records.
func waitRecords(t *testing.T, s *Server, n int) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		s.mu.Lock()
		got := len(s.usage)
		s.mu.Unlock()
		if got == n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the server holds %d records, want %d", got, n)
		}
	}
}

func TestOneAccountCannotTakeAnothersPlaces(t *testing.T) {
	h := start(t, patient)
	busy := "refused reason=busy" + byTest
	for i := range 4 {
		if _, _, answer := h.connect(listed, nil); answer != ok200() {
			t.Fatalf("tunnel %d: %q", i, answer)
		}
		h.takeUpstream()
	}
	first := h.hold(60, 4)
	h.refused503(busy)

	// The second account is served beside the full first one, up to a limit
	// of its own.
	h.uid.Store(otherUID)
	h.tunnelMoves()
	second := h.hold(63, 65)
	h.refused503("refused reason=busy" + byOther)

	// A place that the second account gives back is not the first's.
	second[0].Close()
	waitOpen(t, h.s, 127)
	h.uid.Store(testUID)
	h.refused503(busy)
	first[0].Close()
	waitOpen(t, h.s, 126)
	h.tunnelMoves()
	h.refused503(busy)
}

func TestAllAccountsTogetherAreBounded(t *testing.T) {
	h := start(t, func(c *Config) {
		patient(c)
		c.MaxConns, c.MaxAllConns = 2, 3
	})
	first := h.hold(2, 0)
	h.uid.Store(otherUID)
	h.hold(1, 2)
	h.refused503("refused reason=full" + byOther)
	h.uid.Store(testUID)
	h.refused503("refused reason=busy" + byTest)

	first[0].Close()
	waitOpen(t, h.s, 2)
	h.uid.Store(otherUID)
	h.tunnelMoves()
	if a, b := counted(h.s, testUID).open, counted(h.s, otherUID).open; a != 1 || b != 2 {
		t.Fatalf("the accounts hold %d and %d connections, want 1 and 2", a, b)
	}
}

func TestUnknownCallerIsRefused(t *testing.T) {
	h := start(t, nil)
	h.unknown.Store(true)
	h.refused503("refused reason=caller")
	if n := h.dialer.calls.Load(); n != 0 {
		t.Fatalf("the dialer was called %d times", n)
	}
	waitOpen(t, h.s, 0)
	if u := counted(h.s, 0); u != (usage{}) {
		t.Fatalf("account 0 counts %+v for a connection without an account", u)
	}
	h.unknown.Store(false)
	h.tunnelMoves()
}

func TestRefusalLinesArePerAccount(t *testing.T) {
	h := start(t, func(c *Config) { c.RefusalLinesPerMinute = 3 })
	lines := func(prefix string) []string {
		var got []string
		for _, l := range h.log.all() {
			if strings.HasPrefix(l, prefix) {
				got = append(got, l)
			}
		}
		return got
	}
	h.refused405(5)
	h.uid.Store(otherUID)
	h.refused405(1)
	a, b := "refused reason=method"+byTest, "refused reason=method"+byOther
	if got, want := h.log.all(), []string{a, a, a, b}; !slices.Equal(got, want) {
		t.Fatalf("journal %q, want %q", got, want)
	}
	h.minute <- time.Now()
	want := []string{"refused-held count=2" + byTest}
	h.log.wait(t, want[0])

	// The next minute holds lines of both accounts, the higher one first, and
	// of connections without an account.
	h.unknown.Store(true)
	for range 3 {
		h.refused503("refused reason=caller")
	}
	if got := readAnswer(t, bufio.NewReader(h.dial())); got != refusal(503, "Service Unavailable") {
		t.Fatalf("answer %q", got)
	}
	h.unknown.Store(false)
	h.refused405(6)
	h.uid.Store(testUID)
	h.refused405(4)
	h.minute <- time.Now()
	want = append(want, "refused-held count=1"+byTest, "refused-held count=3"+byOther, "refused-held count=1")
	for deadline := time.Now().Add(5 * time.Second); len(lines("refused-held ")) < len(want) && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	h.stop()
	if got := lines("refused-held "); !slices.Equal(got, want) {
		t.Fatalf("held lines %q, want %q", got, want)
	}
	if n := len(lines("refused reason=caller")); n != 3 {
		t.Fatalf("%d lines without an account, want the budget of 3", n)
	}
}

func TestJournalNamesTheAccount(t *testing.T) {
	t0 := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	h := startClock(t, nil, func() time.Time { return t0 })
	c, up := h.tunnelMoves()
	c.Close()
	expectClosed(t, up)
	up.Close()
	want := fmt.Sprintf("tunnel host=%s port=443 up=%d down=4 seconds=0%s end=client-closed", listed, len(helloFor(listed))+2, byTest)
	if line := h.log.wait(t, "tunnel "); line != want {
		t.Fatalf("journal %q, want %q", line, want)
	}
	for _, tc := range []struct {
		uid        uint32
		host, want string
	}{
		{testUID, "unlisted.example.test", "refused reason=not-listed uid=61001 host=unlisted.example.test"},
		// A host cannot add a member of its own.
		{testUID, "a\tuid=0", `refused reason=not-listed uid=61001 host=a\x09uid\x3d0`},
		// Account 0 is an account, and a number is never negative.
		{0, "unlisted.example.test", "refused reason=not-listed uid=0 host=unlisted.example.test"},
		{4294967294, "unlisted.example.test", "refused reason=not-listed uid=4294967294 host=unlisted.example.test"},
	} {
		h.uid.Store(tc.uid)
		if _, _, answer := h.connect(tc.host, nil); answer != refusal(403, "Forbidden") {
			t.Fatalf("%q: answer %q", tc.host, answer)
		}
		if all := h.log.all(); all[len(all)-1] != tc.want {
			t.Fatalf("journal %q, want the last line %q", all, tc.want)
		}
	}
}

func TestIdleAccountsAreForgotten(t *testing.T) {
	h := start(t, func(c *Config) {
		patient(c)
		c.MaxConns = 1
	})
	// An account with nothing counted this minute goes with its last
	// connection.
	c, up := h.tunnelMoves()
	waitRecords(t, h.s, 1)
	c.Close()
	expectClosed(t, up)
	up.Close()
	waitRecords(t, h.s, 0)

	// A refusal without an account, one of an account that closed and one of
	// an account that holds a connection: only the last outlives the minute,
	// and it still holds its place.
	h.unknown.Store(true)
	h.refused503("refused reason=caller")
	h.unknown.Store(false)
	h.uid.Store(otherUID)
	h.refused405(1)
	waitOpen(t, h.s, 0)
	h.uid.Store(testUID)
	open := h.hold(1, 0)
	h.refused503("refused reason=busy" + byTest)
	waitRecords(t, h.s, 3)
	h.minute <- time.Now()
	waitRecords(t, h.s, 1)
	h.refused503("refused reason=busy" + byTest)

	open[0].Close()
	waitOpen(t, h.s, 0)
	h.minute <- time.Now()
	waitRecords(t, h.s, 0)
}

func TestServerAsksTheKernelByDefault(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only Linux names the caller")
	}
	h := start(t, func(c *Config) { c.Caller = nil })
	h.refused405(1)
	want := fmt.Sprintf("refused reason=method uid=%d", os.Geteuid())
	if got := h.log.all(); !slices.Equal(got, []string{want}) {
		t.Fatalf("journal %q, want %q", got, want)
	}
}
