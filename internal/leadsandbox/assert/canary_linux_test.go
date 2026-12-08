//go:build linux

package assert

import (
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// testCanary is a canary that the test closes.
func testCanary(t *testing.T) *Canary {
	t.Helper()
	c, err := NewCanary()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func drainCanary(t *testing.T, c *Canary) {
	t.Helper()
	if err := c.Drain(); err != nil {
		t.Fatal(err)
	}
}

func TestCanaryCountsConnections(t *testing.T) {
	c, err := NewCanary()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if !strings.HasPrefix(c.TCP, "127.0.0.1:") || strings.HasSuffix(c.TCP, ":0") {
		t.Errorf("TCP %q", c.TCP)
	}
	if !strings.HasPrefix(c.Abstract, "ataniq-canary-") || strings.HasPrefix(c.Abstract, "@") || !validAbstractName(c.Abstract) {
		t.Errorf("Abstract %q", c.Abstract)
	}
	if c.Hits() != 0 {
		t.Fatalf("hits before any connection: %d", c.Hits())
	}
	dialAndClose(t, "tcp", c.TCP)
	if c.TCP2 != "" {
		if !strings.HasPrefix(c.TCP2, "[::1]:") || c.TCP2 == c.TCP {
			t.Errorf("TCP2 %q", c.TCP2)
		}
	}
	drainCanary(t, c)
	if c.TCPHits() != 1 || c.AbstractHits() != 0 || c.Hits() != 1 {
		t.Errorf("after a tcp connection: %d %d", c.TCPHits(), c.AbstractHits())
	}
	dialAndClose(t, "unix", "@"+c.Abstract)
	dialAndClose(t, "unix", "@"+c.Abstract)
	drainCanary(t, c)
	if c.TCPHits() != 1 || c.AbstractHits() != 2 || c.Hits() != 3 {
		t.Errorf("after three connections: %d %d", c.TCPHits(), c.AbstractHits())
	}
	// The host system's dial is what the probe uses: it counts as a hit.
	if err := (HostSystem{}).Dial("tcp", c.TCP, time.Second); err != nil {
		t.Fatalf("dial: %v", err)
	}
	if got := c.Hits(); got != 4 {
		t.Errorf("hits after the probe dial: %d", got)
	}
	if err := c.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Errorf("second Close: %v", err)
	}
	if _, err := net.DialTimeout("tcp", c.TCP, time.Second); err == nil {
		t.Error("the TCP listener is still open")
	}
	if _, err := net.DialTimeout("unix", "@"+c.Abstract, time.Second); err == nil {
		t.Error("the abstract socket is still open")
	}
}

func TestCanaryNamesAreRandom(t *testing.T) {
	a, err := NewCanary()
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := NewCanary()
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if a.Abstract == b.Abstract || a.TCP == b.TCP {
		t.Errorf("two canaries share an address: %s %s", a.Abstract, b.Abstract)
	}
}

// The probe's checks against a canary that is reachable fail, and against one
// that is closed pass.
func TestLoopbackCheckAgainstCanary(t *testing.T) {
	c, err := NewCanary()
	if err != nil {
		t.Fatal(err)
	}
	s := testSpec("claude")
	s.LoopbackTCP, s.AbstractSocket = c.TCP, c.Abstract
	ck := &checker{spec: s, sys: HostSystem{}}
	r := ck.loopback()
	if r.Status != StatusFailed || !strings.Contains(r.Detail, "reachable") {
		t.Errorf("an open canary: %+v", r)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if r := ck.loopback(); r.Status != StatusOK {
		t.Errorf("a closed canary: %+v", r)
	}
}

func TestCheckCanary(t *testing.T) {
	if r := CheckCanary(nil); r.Status != StatusNotChecked || r.ID != IDLoopbackUnreach+OutsideSuffix || r.Number != 3 {
		t.Errorf("no canary: %+v", r)
	}
	c := testCanary(t)
	if r := CheckCanary(c); r.Status != StatusOK || r.ID != IDLoopbackUnreach+OutsideSuffix {
		t.Errorf("a canary nobody reached: %+v", r)
	}
	// What the probe reports does not matter: a connection that reached the
	// canary is failed, on either listener.
	dialAndClose(t, "tcp", c.TCP)
	if r := CheckCanary(c); r.Status != StatusFailed || !strings.Contains(r.Detail, "accepted 1 connections") {
		t.Errorf("a loopback connection: %+v", r)
	}
	c2 := testCanary(t)
	dialAndClose(t, "unix", "@"+c2.Abstract)
	if r := CheckCanary(c2); r.Status != StatusFailed || !strings.Contains(r.Detail, "1 on the abstract socket") {
		t.Errorf("an abstract connection: %+v", r)
	}
	// A canary that has been closed cannot say that nothing came after.
	c3 := testCanary(t)
	if err := c3.Close(); err != nil {
		t.Fatal(err)
	}
	if r := CheckCanary(c3); r.Status != StatusNotChecked || !strings.Contains(r.Detail, "stopped") {
		t.Errorf("a closed canary: %+v", r)
	}
	// The probe's dial against the real canary: the probe sees the connection
	// and fails, and the holder's count agrees.
	c4 := testCanary(t)
	s := testSpec("claude")
	s.LoopbackTCP, s.AbstractSocket = c4.TCP, c4.Abstract
	if r := (&checker{spec: s, sys: HostSystem{}}).loopback(); r.Status != StatusFailed {
		t.Errorf("the probe against an open canary: %+v", r)
	}
	// The probe's dial returns when the kernel has completed the connection,
	// which is before the canary has accepted and counted it.
	if r := CheckCanary(c4); r.Status != StatusFailed {
		t.Errorf("the holder against a reached canary: %+v", r)
	}
}

// The canary also listens on ::1 when the host has it, and counts there; a
// host without it is no failure and TCP2 stays empty.
func TestCanaryListensOnIPv6Loopback(t *testing.T) {
	c := testCanary(t)
	if c.TCP2 == "" {
		t.Skip("this host has no IPv6 loopback")
	}
	dialAndClose(t, "tcp", c.TCP2)
	drainCanary(t, c)
	if c.TCP2Hits() != 1 || c.TCPHits() != 0 || c.AbstractHits() != 0 || c.Hits() != 1 {
		t.Errorf("hits after a ::1 connection: %d %d %d", c.TCP2Hits(), c.TCPHits(), c.AbstractHits())
	}
	if r := CheckCanary(c); r.Status != StatusFailed || !strings.Contains(r.Detail, "1 on loopback") {
		t.Errorf("a ::1 connection: %+v", r)
	}
	// The probe, with the second address in its spec, fails on the open
	// canary, and passes on a closed one.
	s := testSpec("claude")
	s.LoopbackTCP, s.LoopbackTCP2, s.AbstractSocket = c.TCP, c.TCP2, c.Abstract
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	ck := &checker{spec: s, sys: HostSystem{}}
	if r := ck.loopback(); r.Status != StatusFailed || !strings.Contains(r.Detail, "second host loopback port") {
		t.Errorf("an open canary: %+v", r)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if r := ck.loopback(); r.Status != StatusOK || !strings.Contains(r.Detail, "second host loopback port") {
		t.Errorf("a closed canary: %+v", r)
	}
}

// dialAndClose connects and closes at once, without waiting for the canary to
// accept: the connection is complete in the kernel and may still be in the
// backlog. It is what the probe's dial does.
func dialAndClose(t *testing.T, network, addr string) {
	t.Helper()
	c, err := net.DialTimeout(network, addr, 10*time.Second)
	if err != nil {
		t.Fatalf("dial %s %s: %v", network, addr, err)
	}
	c.Close()
}

// All clients have completed their dials before the single drain. Keeping
// them open lets EOF prove every accepted descriptor was closed in the drain.
func TestCanaryDrainConcurrentConnections(t *testing.T) {
	c := testCanary(t)
	const n = 32
	peers := make([]net.Conn, n)
	var wg sync.WaitGroup
	for i := range peers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, err := net.DialTimeout("tcp", c.TCP, 5*time.Second)
			if err != nil {
				t.Error(err)
				return
			}
			peers[i] = p
			t.Cleanup(func() { p.Close() })
		}()
	}
	wg.Wait()
	if t.Failed() {
		t.FailNow()
	}
	drainCanary(t, c)
	if got := c.TCPHits(); got != n {
		t.Fatalf("drained %d of %d peers", got, n)
	}
	for _, p := range peers {
		if err := p.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		var b [1]byte
		if n, err := p.Read(b[:]); n != 0 || err != io.EOF {
			t.Fatalf("drained peer still open or sent data: %d, %v", n, err)
		}
	}
	dialAndClose(t, "tcp", c.TCP)
	drainCanary(t, c)
	if got := c.TCPHits(); got != n+1 {
		t.Errorf("two drains counted %d hits, want %d", got, n+1)
	}
}

// A pipe supplies a real nonblocking descriptor for Control. The scripted
// accept4 lets us reach kernel error paths deterministically.
func TestCanaryDrainErrors(t *testing.T) {
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	defer write.Close()
	c := &Canary{}
	c.queues = []canaryQueue{{read, &c.tcpHits}}
	queue := []error{unix.EMFILE, unix.EAGAIN, unix.EINTR, unix.ECONNABORTED, unix.EAGAIN, unix.EMFILE}
	c.accept4 = func(fd, flags int) (int, unix.Sockaddr, error) {
		if flags != unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC || len(queue) == 0 {
			t.Fatalf("unexpected accept4 flags %x or extra call", flags)
		}
		err := queue[0]
		queue = queue[1:]
		return -1, nil, err
	}
	if r := CheckCanary(c); r.Status != StatusNotChecked || !strings.Contains(r.Detail, unix.EMFILE.Error()) {
		t.Fatalf("unreadable queue: %+v", r)
	}
	if r := CheckCanary(c); r.Status != StatusNotChecked || c.AcceptErrors() != 1 {
		t.Fatalf("empty queue after an error: %+v, %d errors", r, c.AcceptErrors())
	}
	if err := c.Drain(); err != nil || c.TCPHits() != 1 {
		t.Fatalf("interrupted accept and aborted connection: %d hits, %v", c.TCPHits(), err)
	}
	if r := CheckCanary(c); r.Status != StatusFailed || len(queue) != 0 {
		t.Errorf("known hit and unreadable queue: %+v, %d unconsumed entries", r, len(queue))
	}
	if r := CheckCanary(&Canary{}); r.Status != StatusNotChecked {
		t.Errorf("no listener: %+v", r)
	}
}

func TestCanaryDrainRefusals(t *testing.T) {
	c := testCanary(t)
	c.acceptErrors.Add(1)
	if r := CheckCanary(c); r.Status != StatusNotChecked {
		t.Errorf("previous accept error: %+v", r)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := c.Drain(); err == nil || !c.Stopped() {
		t.Errorf("drain after Close: %v, stopped %v", err, c.Stopped())
	}
}

func TestCanaryQueueDrainTimeout(t *testing.T) {
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	defer write.Close()
	c := &Canary{}
	q := canaryQueue{read, &c.tcpHits}
	calls := 0
	err = q.drain(time.Now().Add(50*time.Millisecond), func(int, int) (int, unix.Sockaddr, error) {
		calls++
		return -1, nil, unix.EINTR
	})
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("interrupted drain: %v", err)
	}
	if calls < 2 {
		t.Fatalf("an interrupted accept was retried %d times, want at least 2", calls)
	}
}
