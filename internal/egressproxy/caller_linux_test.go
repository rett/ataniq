package egressproxy

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

var (
	testClient = netip.MustParseAddrPort("127.0.0.2:40001")
	testProxy  = netip.MustParseAddrPort("127.0.0.1:4430")
)

func TestCallerRequestNamesTheClientsSocket(t *testing.T) {
	b := callerRequest(testClient, testProxy)
	if len(b) != 72 {
		t.Fatalf("the request has %d bytes, want 72", len(b))
	}
	native, network := binary.NativeEndian, binary.BigEndian
	for _, f := range []struct {
		name      string
		got, want uint64
	}{
		{"length", uint64(native.Uint32(b[0:])), 72},
		{"type", uint64(native.Uint16(b[4:])), 20},
		{"flags", uint64(native.Uint16(b[6:])), syscall.NLM_F_REQUEST},
		{"sequence", uint64(native.Uint32(b[8:])), 1},
		{"port", uint64(native.Uint32(b[12:])), 0},
		{"family", uint64(b[16]), syscall.AF_INET},
		{"protocol", uint64(b[17]), syscall.IPPROTO_TCP},
		{"ext", uint64(b[18]), 0},
		{"pad", uint64(b[19]), 0},
		{"states", uint64(native.Uint32(b[20:])), 0xffffffff},
		{"source port", uint64(network.Uint16(b[24:])), 40001},
		{"destination port", uint64(network.Uint16(b[26:])), 4430},
		{"source address", uint64(network.Uint32(b[28:])), 0x7f000002},
		{"source address, rest", network.Uint64(b[32:]) | uint64(network.Uint32(b[40:])), 0},
		{"destination address", uint64(network.Uint32(b[44:])), 0x7f000001},
		{"destination address, rest", network.Uint64(b[48:]) | uint64(network.Uint32(b[56:])), 0},
		{"interface", uint64(native.Uint32(b[60:])), 0},
		{"cookies", network.Uint64(b[64:]), 0xffffffffffffffff},
	} {
		if f.got != f.want {
			t.Errorf("%s is %#x, want %#x", f.name, f.got, f.want)
		}
	}
}

// diagSocket is what a test's inet_diag_msg says of a socket.
type diagSocket struct {
	family, state   byte
	source, dest    string
	sport, dport    uint16
	account         uint32
	attributes, cut int // bytes added to and taken from the 72
}

func (s diagSocket) body() []byte {
	b := make([]byte, 72+s.attributes)
	b[0], b[1] = s.family, s.state
	binary.BigEndian.PutUint16(b[4:], s.sport)
	binary.BigEndian.PutUint16(b[6:], s.dport)
	copy(b[8:24], net.ParseIP(s.source).To4())
	copy(b[24:40], net.ParseIP(s.dest).To4())
	binary.NativeEndian.PutUint32(b[64:], s.account)
	for i := 72; i < len(b); i++ {
		b[i] = 0xee
	}
	return b[:len(b)-s.cut]
}

// message is a netlink message, padded to 4 bytes.
func message(typ uint16, seq uint32, body []byte) []byte {
	b := binary.NativeEndian.AppendUint32(nil, uint32(16+len(body)))
	b = binary.NativeEndian.AppendUint16(b, typ)
	b = binary.NativeEndian.AppendUint16(b, 0)
	b = binary.NativeEndian.AppendUint32(b, seq)
	b = binary.NativeEndian.AppendUint32(b, 4242) // the asking socket
	b = append(b, body...)
	return append(b, make([]byte, -len(b)&3)...)
}

func TestParseCallerTakesOnlyTheAskedSocket(t *testing.T) {
	// socket answers the asked socket after change.
	socket := func(change func(*diagSocket)) []byte {
		s := diagSocket{family: syscall.AF_INET, state: 1, source: "127.0.0.2", dest: "127.0.0.1", sport: 40001, dport: 4430, account: 61234}
		if change != nil {
			change(&s)
		}
		return s.body()
	}
	asked := message(20, 1, socket(nil))
	failure := func(errno int32) []byte {
		b := binary.NativeEndian.AppendUint32(nil, uint32(-errno))
		return message(syscall.NLMSG_ERROR, 1, append(b, callerRequest(testClient, testProxy)[:16]...))
	}

	for _, c := range []struct {
		name   string
		answer []byte
		want   uint32
	}{
		{"an established socket", asked, 61234},
		{"account 0", message(20, 1, socket(func(s *diagSocket) { s.account = 0 })), 0},
		{"the highest number", message(20, 1, socket(func(s *diagSocket) { s.account = 0xfffffffe })), 0xfffffffe},
		{"attributes", message(20, 1, socket(func(s *diagSocket) { s.attributes = 24 })), 61234},
	} {
		if got, err := parseCaller(c.answer, testClient, testProxy); err != nil || got != c.want {
			t.Errorf("%s: %d, %v, want %d", c.name, got, err, c.want)
		}
	}

	type refusal struct {
		name   string
		answer []byte
		errno  error  // the errno the error holds, nil for none
		text   string // a part of the error's text
	}
	refusals := []refusal{
		{"ENOENT", failure(int32(syscall.ENOENT)), syscall.ENOENT, "no such socket, or it has no tcp_diag"},
		{"EPERM", failure(int32(syscall.EPERM)), syscall.EPERM, "an error"},
		{"errno 0", failure(0), syscall.Errno(0), "an error: errno 0"},
		{"an error of 3 bytes", message(syscall.NLMSG_ERROR, 1, []byte{1, 2, 3}), nil, "a cut error"},
		{"an error without a body", message(syscall.NLMSG_ERROR, 1, nil), nil, "a cut error"},
		{"time-wait with number 0", message(20, 1, socket(func(s *diagSocket) { s.state, s.account = 6, 0 })), nil, "not established"},
		{"another source port", message(20, 1, socket(func(s *diagSocket) { s.sport++ })), nil, "another socket"},
		{"another destination port", message(20, 1, socket(func(s *diagSocket) { s.dport++ })), nil, "another socket"},
		{"another source address", message(20, 1, socket(func(s *diagSocket) { s.source = "127.0.0.3" })), nil, "another socket"},
		{"another destination address", message(20, 1, socket(func(s *diagSocket) { s.dest = "127.0.0.3" })), nil, "another socket"},
		{"the proxy's own socket", message(20, 1, socket(func(s *diagSocket) {
			s.source, s.dest, s.sport, s.dport = s.dest, s.source, s.dport, s.sport
		})), nil, "another socket"},
		{"another family", message(20, 1, socket(func(s *diagSocket) { s.family = syscall.AF_INET6 })), nil, "another socket"},
		{"another message type", message(21, 1, socket(nil)), nil, "another type"},
		{"the end of a dump", message(syscall.NLMSG_DONE, 1, make([]byte, 4)), nil, "another type"},
		{"another sequence", message(20, 2, socket(nil)), nil, "no single answer"},
		{"an error of another sequence", message(syscall.NLMSG_ERROR, 2, make([]byte, 4)), nil, "no single answer"},
		{"a body of 71 bytes", message(20, 1, socket(func(s *diagSocket) { s.cut = 1 })), nil, "a cut answer"},
		{"a cut body", asked[:len(asked)-4], nil, "no single answer"},
		{"a cut header", asked[:15], nil, "no single answer"},
		{"no message", nil, nil, "no single answer"},
		{"two messages", append(append([]byte(nil), asked...), asked...), nil, "no single answer"},
	}
	// 2 to 13 are every other state, listening (10), both waits (4, 5) and
	// close-wait (8) among them; 0 is no state.
	for state := byte(0); state <= 13; state++ {
		if state != 1 {
			refusals = append(refusals, refusal{fmt.Sprintf("state %d", state), message(20, 1, socket(func(s *diagSocket) { s.state = state })), nil, "not established"})
		}
	}
	for _, c := range refusals {
		got, err := parseCaller(c.answer, testClient, testProxy)
		if err == nil || got != 0 {
			t.Errorf("%s: %d, %v, want an error", c.name, got, err)
			continue
		}
		var errno syscall.Errno
		if held := errors.As(err, &errno); held != (c.errno != nil) || held && errno != c.errno {
			t.Errorf("%s: %v, want the errno %v", c.name, err, c.errno)
		}
		if !strings.HasPrefix(err.Error(), "egressproxy: the caller") || !strings.Contains(err.Error(), c.text) {
			t.Errorf("%s: %q does not say %q", c.name, err, c.text)
		}
		for _, private := range []string{"127.", "40001", "40002", "4430", "4431", "61234"} {
			if strings.Contains(err.Error(), private) {
				t.Errorf("%s: %q holds %s", c.name, err, private)
			}
		}
	}
}

// accepted is one connection over a listener on address: the client's end
// and the accepted end.
func accepted(t *testing.T, l net.Listener) (client, server net.Conn) {
	t.Helper()
	client, err := net.Dial(l.Addr().Network(), l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	if server, err = l.Accept(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Close() })
	server.SetDeadline(time.Now().Add(20 * time.Second))
	return client, server
}

func listen(t *testing.T, network, address string) net.Listener {
	t.Helper()
	l, err := net.Listen(network, address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l
}

// closeClient closes the client's end and waits until server read the end.
func closeClient(t *testing.T, client, server net.Conn) {
	t.Helper()
	client.Close()
	if n, err := server.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Fatalf("read %d bytes, %v after the client closed, want the end", n, err)
	}
}

func TestKernelCallerNamesTheClientsAccount(t *testing.T) {
	l := listen(t, "tcp", "127.0.0.1:0")
	for i := range 3 {
		_, server := accepted(t, l)
		got, err := kernelCaller(server)
		if err != nil || got != uint32(os.Geteuid()) {
			t.Errorf("client %d: account %d, %v, want %d", i, got, err, os.Geteuid())
		}
	}
}

// A closed client has no account. This proves something only where
// TestKernelCallerNamesTheClientsAccount passes: a kernel without tcp_diag
// refuses every lookup.
func TestKernelCallerAfterTheClientClosed(t *testing.T) {
	client, server := accepted(t, listen(t, "tcp", "127.0.0.1:0"))
	closeClient(t, client, server)
	got, err := kernelCaller(server)
	if err == nil || got != 0 {
		t.Fatalf("account %d, %v for a closed client, want an error", got, err)
	}
	t.Logf("the closed client: %v", err)
}

func TestKernelCallerRefusesOtherConnections(t *testing.T) {
	refuse := func(name string, c net.Conn) {
		t.Helper()
		got, err := kernelCaller(c)
		if err == nil || got != 0 || !strings.Contains(err.Error(), "not on an IPv4 loopback connection") {
			t.Errorf("%s: account %d, %v, want a refusal before the lookup", name, got, err)
		}
	}
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	refuse("a pipe", a)

	_, server := accepted(t, listen(t, "unix", filepath.Join(t.TempDir(), "s")))
	refuse("a Unix socket", server)

	l, err := net.Listen("tcp", "[::1]:0")
	if err != nil {
		t.Logf("this host has no ::1, so no connection over it was tried: %v", err)
		return
	}
	defer l.Close()
	_, server = accepted(t, l)
	refuse("a connection over ::1", server)
}

func TestKernelCallerLeavesNoDescriptor(t *testing.T) {
	l := listen(t, "tcp", "127.0.0.1:0")
	_, open := accepted(t, l)
	client, closed := accepted(t, l)
	closeClient(t, client, closed)
	// Only netlink sockets are counted. The lookup opens that one kind of
	// socket and no other test of the package holds one, so nothing else can
	// move the count. All descriptors cannot be counted: the connections and
	// listeners that other tests leave close a little later, in goroutines,
	// and one that closes between the two counts is no fault of the lookup.
	count := func() int {
		t.Helper()
		entries, err := os.ReadDir("/proc/self/fd")
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, e := range entries {
			fd, err := strconv.Atoi(e.Name())
			if err != nil {
				t.Fatalf("the descriptor entry %q is no number: %v", e.Name(), err)
			}
			// An error means no socket, or one that closed since the listing.
			if domain, err := syscall.GetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_DOMAIN); err == nil && domain == syscall.AF_NETLINK {
				n++
			}
		}
		return n
	}
	// The count is normally 0 before and 0 after, so a count that found
	// nothing would pass without a word. It must see one socket opened here.
	before := count()
	probe, err := syscall.Socket(syscall.AF_NETLINK, syscall.SOCK_RAW|syscall.SOCK_CLOEXEC, syscall.NETLINK_INET_DIAG)
	if err != nil {
		t.Fatal(err)
	}
	if got := count(); got != before+1 {
		syscall.Close(probe)
		t.Fatalf("%d netlink sockets before one was opened and %d after: the count does not see it", before, got)
	}
	if err := syscall.Close(probe); err != nil {
		t.Fatal(err)
	}
	if got := count(); got != before {
		t.Fatalf("%d netlink sockets before one was opened and %d after it was closed", before, got)
	}
	for i := range 50 {
		if _, err := kernelCaller(open); err != nil {
			t.Fatalf("call %d: %v", 2*i, err)
		}
		if _, err := kernelCaller(closed); err == nil {
			t.Fatalf("call %d named a caller for a closed client", 2*i+1)
		}
	}
	if after := count(); after != before {
		t.Fatalf("%d netlink sockets before the calls and %d after", before, after)
	}
}
