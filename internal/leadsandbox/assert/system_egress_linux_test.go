//go:build linux

package assert

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// askServer listens on 127.0.0.1 in the test process, accepts one
// connection, reads one request head and gives it to got, then lets answer
// write what it will. It returns the listener's address.
func askServer(t *testing.T, answer func(c net.Conn)) (netip.AddrPort, <-chan string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	got, ended := make(chan string, 1), make(chan struct{})
	t.Cleanup(func() { l.Close(); <-ended })
	go func() {
		defer close(ended)
		c, err := l.Accept()
		if err != nil {
			got <- "accept: " + err.Error()
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		var head []byte
		for !bytes.HasSuffix(head, []byte("\r\n\r\n")) {
			b, err := r.ReadByte()
			if err != nil {
				got <- "read: " + err.Error()
				return
			}
			head = append(head, b)
		}
		got <- string(head)
		answer(c)
	}()
	return l.Addr().(*net.TCPAddr).AddrPort(), got
}

// Ask writes the request, returns the head up to and including its CRLF CRLF
// and not a byte of what follows, refuses a head over its limit and gives up
// on a peer that never answers.
func TestHostSystemAskReadsOneHead(t *testing.T) {
	const request = "CONNECT provider-host.test:443 HTTP/1.1\r\nHost: provider-host.test:443\r\n\r\n"
	const head = "HTTP/1.1 200 OK\r\nX-Sample: one\r\n\r\n"

	t.Run("one head", func(t *testing.T) {
		addr, got := askServer(t, func(c net.Conn) {
			io.WriteString(c, head+"tunnel bytes that follow the head")
		})
		answer, err := HostSystem{}.Ask(addr, []byte(request), 1024, 10*time.Second)
		if err != nil || string(answer) != head {
			t.Errorf("Ask: %q, %v; want the head alone", answer, err)
		}
		if g := <-got; g != request {
			t.Errorf("the peer read %q, want the request", g)
		}
	})

	t.Run("over the limit", func(t *testing.T) {
		addr, _ := askServer(t, func(c net.Conn) {
			io.WriteString(c, "HTTP/1.1 200 OK\r\nX-Sample: "+strings.Repeat("a", 64)+"\r\n\r\n")
		})
		if answer, err := (HostSystem{}).Ask(addr, []byte(request), 32, 10*time.Second); err == nil {
			t.Errorf("a head over the limit was read: %q", answer)
		}
	})

	t.Run("a silent peer", func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		addr, _ := askServer(t, func(net.Conn) { <-release })
		// No bound on the time taken is asserted: other builds share the
		// machine.
		if answer, err := (HostSystem{}).Ask(addr, []byte(request), 1024, 100*time.Millisecond); err == nil {
			t.Errorf("a silent peer answered %q", answer)
		} else if !errors.Is(err, unix.ETIMEDOUT) && !isTimeout(err) {
			t.Errorf("a silent peer: %v, want a timeout", err)
		}
	})

	t.Run("a peer that closes", func(t *testing.T) {
		addr, _ := askServer(t, func(c net.Conn) { io.WriteString(c, "HTTP/1.1 200 OK\r\n") })
		if answer, err := (HostSystem{}).Ask(addr, []byte(request), 1024, 10*time.Second); err == nil {
			t.Errorf("a head without its end was read: %q", answer)
		}
	})
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// An address that is not loopback is refused: the error is errAskNotLoopback
// and holds no *net.OpError, which a dial would give. The test does not watch
// the dial itself.
func TestHostSystemAskRefusesNonLoopback(t *testing.T) {
	for _, a := range []netip.AddrPort{
		netip.MustParseAddrPort("192.0.2.1:443"),
		netip.MustParseAddrPort("[2001:db8::1]:443"),
		{},
	} {
		answer, err := HostSystem{}.Ask(a, []byte("CONNECT a.test:443 HTTP/1.1\r\n\r\n"), 1024, time.Second)
		var op *net.OpError
		if answer != nil || !errors.Is(err, errAskNotLoopback) || errors.As(err, &op) {
			t.Errorf("%v: %q, %v; want the refusal and no dial", a, answer, err)
		}
		if err != nil && !strings.Contains(err.Error(), "ask: only a loopback address") {
			t.Errorf("%v: the refusal reads %q", a, err)
		}
	}
}

// RawSocket gives nil or an error that wraps the errno of socket(2), and
// leaves no descriptor open. A raw packet socket opens only with the right to
// make one; whichever answer the host gives, nothing stays open.
func TestHostSystemRawSocketCloses(t *testing.T) {
	for _, tc := range []struct {
		name               string
		family, typ, proto int
	}{
		{"a datagram socket of the unix family", unix.AF_UNIX, unix.SOCK_DGRAM, 0},
		{"a packet socket", unix.AF_PACKET, unix.SOCK_RAW, 0},
		{"a raw IPv4 socket", unix.AF_INET, unix.SOCK_RAW, unix.IPPROTO_RAW},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := openFDs(t)
			err := HostSystem{}.RawSocket(tc.family, tc.typ, tc.proto)
			var errno syscall.Errno
			if err != nil && !errors.As(err, &errno) {
				t.Errorf("the error %v wraps no errno", err)
			}
			if tc.family == unix.AF_UNIX && err != nil {
				t.Errorf("a unix socket did not open: %v", err)
			}
			for fd := range openFDs(t) {
				if !before[fd] {
					t.Errorf("descriptor %s is open after the call", fd)
				}
			}
		})
	}
	if err := (HostSystem{}).RawSocket(-1, unix.SOCK_RAW, 0); !errors.Is(err, unix.EAFNOSUPPORT) && !errors.Is(err, unix.EINVAL) {
		t.Errorf("an unknown family: %v", err)
	}
}

// AskSocket makes the same exchange over a Unix socket, and refuses a path that
// is not absolute, such as the name of an abstract socket, before it dials.
func TestHostSystemAskSocket(t *testing.T) {
	const request, head = "CONNECT provider-host.test:443 HTTP/1.1\r\n\r\n", "HTTP/1.1 200 OK\r\n\r\n"
	path := t.TempDir() + "/s"
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	got, ended := make(chan string, 1), make(chan struct{})
	// The peer's descriptor is closed before the next test lists them.
	defer func() { l.Close(); <-ended }()
	go func() {
		defer close(ended)
		c, err := l.Accept()
		if err != nil {
			got <- err.Error()
			return
		}
		defer c.Close()
		buf := make([]byte, len(request))
		io.ReadFull(c, buf)
		got <- string(buf)
		io.WriteString(c, head+"tunnel bytes")
	}()
	answer, err := HostSystem{}.AskSocket(path, []byte(request), 1024, 10*time.Second)
	if err != nil || string(answer) != head {
		t.Errorf("%q, %v; want the head alone", answer, err)
	}
	if g := <-got; g != request {
		t.Errorf("the peer read %q", g)
	}
	if _, err := (HostSystem{}).AskSocket(path+"-missing", []byte(request), 1024, time.Second); !errors.Is(err, unix.ENOENT) {
		t.Errorf("no socket: %v", err)
	}
	for _, name := range []string{"@example", "relative/s", ""} {
		if _, err := (HostSystem{}).AskSocket(name, []byte(request), 1024, time.Second); !errors.Is(err, errAskNotAbsolute) {
			t.Errorf("%q: %v, want the refusal", name, err)
		}
	}
}

// Without a filter the kernel answers for the descriptor that does not exist.
// The answer of a filter is for the sandbox itself to show.
func TestHostSystemTIOCSTINowhere(t *testing.T) {
	if err := (HostSystem{}).TIOCSTINowhere(); !errors.Is(err, unix.EBADF) && !errors.Is(err, unix.EPERM) {
		t.Errorf("%v, want the kernel's EBADF, or EPERM where a filter runs", err)
	}
}

// Descriptors shows a descriptor with its number, its flag and its target, and
// not the one it lists with, which is closed again.
func TestHostSystemDescriptors(t *testing.T) {
	var p [2]int
	if err := unix.Pipe2(p[:], unix.O_CLOEXEC); err != nil {
		t.Fatal(err)
	}
	defer unix.Close(p[0])
	defer unix.Close(p[1])
	if _, err := unix.FcntlInt(uintptr(p[1]), unix.F_SETFD, 0); err != nil {
		t.Fatal(err)
	}
	before := openFDs(t)
	list, err := HostSystem{}.Descriptors(1 << 16)
	if err != nil {
		t.Fatal(err)
	}
	found := map[int]Descriptor{}
	for i, d := range list {
		if i > 0 && d.Number <= list[i-1].Number {
			t.Errorf("%d comes after %d", d.Number, list[i-1].Number)
		}
		if strings.HasSuffix(d.Target, "/fd") {
			t.Errorf("the listing itself is in the list: %+v", d)
		}
		found[d.Number] = d
	}
	for i, n := range p {
		if d, ok := found[n]; !ok || d.CloseOnExec != (i == 0) || !strings.HasPrefix(d.Target, "pipe:[") {
			t.Errorf("descriptor %d: %+v, %v", n, d, ok)
		}
	}
	for fd := range openFDs(t) {
		if !before[fd] {
			t.Errorf("descriptor %s is open after the call", fd)
		}
	}
	if list, err := (HostSystem{}).Descriptors(2); !errors.Is(err, ErrTooLarge) || list != nil {
		t.Errorf("over the limit: %v, %v", list, err)
	}
}
