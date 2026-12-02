package leaddaemon

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/seatgate"
)

// The tests of the seat gate's generic part: the address and origin rules, the
// pin readers and the listener that serves any seatgate.Handler. They carry no
// build tag, so they run in every build, and they open only a unix socket in a
// short temporary folder. Every helper here has a listen prefix, because the
// owner-tagged test files of this package declare helpers of their own.

func TestSeatGateListener(t *testing.T) {
	t.Run("AddrRules", listenAddrRules)
	t.Run("PinsRules", listenPinsRules)
	t.Run("RootPinsRules", listenRootPinsRules)
	t.Run("RootPinsDaemonOwnedRefused", listenRootPinsDaemonOwnedRefused)
	t.Run("OriginRules", listenOriginRules)
	t.Run("ServesAnyHandler", listenServesAnyHandler)
	t.Run("PassesPresence", listenPassesPresence)
	t.Run("StopWaits", listenStopWaits)
	t.Run("RefusesBeforeListening", listenRefusesBeforeListening)
	t.Run("ListenerFileUntagged", listenFileUntagged)
	t.Run("ListenerImportsLeaf", listenImportsLeaf)
}

// listenLog collects the listener's lines.
type listenLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *listenLog) logf(format string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, a...))
}

func (l *listenLog) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.lines...)
}

// has reports whether a line contains s.
func (l *listenLog) has(s string) bool {
	for _, line := range l.all() {
		if strings.Contains(line, s) {
			return true
		}
	}
	return false
}

// waitFor waits up to five seconds for a line that contains s.
func (l *listenLog) waitFor(t *testing.T, s string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !l.has(s) {
		if time.Now().After(deadline) {
			t.Fatalf("no line with %q in %q", s, l.all())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func listenIdentity(t *testing.T, name string) seatgate.Identity {
	t.Helper()
	certPEM, keyPEM, err := seatgate.GenerateIdentity(rand.Reader, time.Now(), name)
	if err != nil {
		t.Fatal(err)
	}
	id, err := seatgate.ParseIdentity(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// listenFingerprints makes n distinct valid fingerprints.
func listenFingerprints(t *testing.T, n int) []string {
	t.Helper()
	out := make([]string, n)
	for i := range out {
		out[i] = listenIdentity(t, "seat").Fingerprint()
	}
	return out
}

// listenSocketPath makes a short folder (a unix socket's path is short) and
// returns the path of a socket in it.
func listenSocketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "sgl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "g.sock")
}

// listenRig is one listener over a unix socket, with a gate and a pinned seat.
type listenRig struct {
	l     *SeatGateListener
	lg    *listenLog
	gate  seatgate.Identity
	seat  seatgate.Identity
	sock  string
	calls atomic.Int32 // Listen calls
	mu    sync.Mutex
	ln    net.Listener
}

const listenAddr = "192.0.2.10:7443"

func newListenRig(t *testing.T) *listenRig {
	t.Helper()
	r := &listenRig{lg: &listenLog{}, gate: listenIdentity(t, "gate"), seat: listenIdentity(t, "seat"), sock: listenSocketPath(t)}
	r.l = &SeatGateListener{
		Addr:     netip.MustParseAddrPort(listenAddr),
		Identity: r.gate,
		Pins:     []string{r.seat.Fingerprint()},
		Log:      r.lg.logf,
	}
	r.l.Listen = func(network, address string) (net.Listener, error) {
		r.calls.Add(1)
		if network != "tcp" || address != listenAddr {
			return nil, fmt.Errorf("the listener asked for %s %s", network, address)
		}
		ln, err := net.Listen("unix", r.sock)
		r.mu.Lock()
		r.ln = ln
		r.mu.Unlock()
		return ln, err
	}
	// A listener that a test left open is closed with it.
	t.Cleanup(func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.ln != nil {
			r.ln.Close()
		}
	})
	return r
}

// dial connects a client with the given key, which pins pinned as the gate's.
func (r *listenRig) dial(id seatgate.Identity, pinned string, caps []string) (*seatgate.Client, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return seatgate.Dial(ctx, "gate.example:7443", seatgate.ClientConfig{
		TLS:          seatgate.ClientTLS(id, pinned, "gate.example"),
		Caps:         caps,
		DialTimeout:  5 * time.Second,
		HelloTimeout: 5 * time.Second,
		Dial: func(ctx context.Context, addr string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", r.sock)
		},
	})
}

var listenCaps = []string{"pair", "probe", "read"}

// listenEcho is a handler that answers probe.echo with its params and the
// fingerprint of the peer, and counts its calls. It is a function of this test
// file: no production code of the package has a handler of its own.
func listenEcho(count *atomic.Int32) seatgate.Handler {
	return seatgate.HandlerFunc(func(ctx context.Context, peer seatgate.Peer, op string, params json.RawMessage) (json.RawMessage, error) {
		count.Add(1)
		if op != "probe.echo" {
			return nil, seatgate.NewCodedError("unknown-op")
		}
		return json.Marshal(map[string]any{"peer": peer.Fingerprint, "params": params})
	})
}

// --- AddrRules ---

func listenAddrRules(t *testing.T) {
	for _, addr := range []string{
		"", "0.0.0.0:7443", "[::]:7443", "[::ffff:0.0.0.0]:7443", ":7443",
		"localhost:7443", "gate.example.invalid:7443", "127.0.0.1", "127.0.0.1:0",
		"224.0.0.1:7443", "[ff02::1]:7443", "255.255.255.255:7443", "[fe80::1%lo]:7443",
		"127.0.0.1:7443 ", "127.0.0.1:65536",
	} {
		ap, err := ParseSeatGateAddr(addr)
		if err == nil || ap.IsValid() || !strings.HasPrefix(err.Error(), "the seat gate's address must") {
			t.Errorf("%q: %v %v", addr, ap, err)
		}
	}
	for _, addr := range []string{"127.0.0.1:7443", "[::1]:7443", "192.0.2.10:7443", "[2001:db8::10]:7443"} {
		if _, err := ParseSeatGateAddr(addr); err != nil {
			t.Errorf("%q is refused: %v", addr, err)
		}
	}
	if ap, err := ParseSeatGateAddr("[::ffff:192.0.2.10]:7443"); err != nil || ap.String() != "192.0.2.10:7443" {
		t.Errorf("a mapped address: %v %v", ap, err)
	}
}

// --- OriginRules ---

func listenOriginRules(t *testing.T) {
	good := map[string]string{
		"https://seat.example":          "seat.example",
		"https://seat.example:443":      "seat.example",
		"https://a-b.c0.example":        "a-b.c0.example",
		"https://localhost":             "localhost",
		"https://xn--bcher-kva.example": "xn--bcher-kva.example",
	}
	for in, rp := range good {
		o, r, err := CanonicalSeatOrigin(in)
		if err != nil || o != "https://"+rp || r != rp {
			t.Errorf("%q: %q %q %v", in, o, r, err)
		}
	}
	for _, in := range []string{
		"", "https://", "http://seat.example", "HTTPS://seat.example", "https://Seat.example", "https://seat.example:8443",
		"https://seat.example:", "https://seat.example/", "https://seat.example/x", "https://seat.example?x", "https://seat.example#x",
		"https://user@seat.example", "https://192.0.2.10", "https://[2001:db8::1]", "https://seat..example", "https://-seat.example",
		"https://seat-.example", "https://seat_x.example", "https://seat.example.", "https://.seat.example", " https://seat.example",
		"https://seat.example\n", "https://" + strings.Repeat("a", 64) + ".example", "https://" + strings.Repeat("abc.", 64) + "x",
		"https://seat.example:443:443", "https://0x7f.1",
	} {
		if o, r, err := CanonicalSeatOrigin(in); err == nil || o != "" || r != "" {
			t.Errorf("%q was taken: %q %q", in, o, r)
		} else if strings.Contains(err.Error(), "example") || strings.Contains(err.Error(), "192.0") {
			t.Errorf("the error holds the input: %v", err)
		}
	}
}

// --- PinsRules ---

// listenPinCase is one pin file: build makes it in dir and returns its path;
// want is the fragment of the error the reader gives, or "" when it reads the
// file and gives wantPins.
type listenPinCase struct {
	name     string
	build    func(t *testing.T, dir string) string
	want     string
	wantPins []string
}

// listenWriteFile writes the pin file at dir/seat-pins with the given mode.
func listenWriteFile(t *testing.T, dir, content string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(dir, SeatPinsFileName)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

// listenPinCases is the table both readers answer alike: every case is made
// with the mode 0600 that both rules take, and what each case holds is a thing
// about the file and not about who owns it.
func listenPinCases(t *testing.T) []listenPinCase {
	pins := listenFingerprints(t, MaxSeatPins+1)
	one := func(content string) func(*testing.T, string) string {
		return func(t *testing.T, dir string) string { return listenWriteFile(t, dir, content, 0o600) }
	}
	return []listenPinCase{
		{"no file", func(t *testing.T, dir string) string { return filepath.Join(dir, SeatPinsFileName) }, "there is no seat pin file", nil},
		{"a link", func(t *testing.T, dir string) string {
			real := listenWriteFile(t, dir, pins[0]+"\n", 0o600)
			if err := os.Rename(real, real+".real"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(real+".real", real); err != nil {
				t.Fatal(err)
			}
			return real
		}, "is a symbolic link", nil},
		{"a link to nothing", func(t *testing.T, dir string) string {
			path := filepath.Join(dir, SeatPinsFileName)
			if err := os.Symlink(filepath.Join(dir, "nothing"), path); err != nil {
				t.Fatal(err)
			}
			return path
		}, "is a symbolic link", nil},
		{"a second hard link", func(t *testing.T, dir string) string {
			real := listenWriteFile(t, dir, pins[0]+"\n", 0o600)
			if err := os.Link(real, real+".other"); err != nil {
				t.Fatal(err)
			}
			return real
		}, "has another link", nil},
		{"a folder", func(t *testing.T, dir string) string {
			path := filepath.Join(dir, SeatPinsFileName)
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
			return path
		}, "is not a regular file", nil},
		{"a FIFO", func(t *testing.T, dir string) string {
			path := filepath.Join(dir, SeatPinsFileName)
			if err := syscall.Mkfifo(path, 0o600); err != nil {
				t.Fatal(err)
			}
			return path
		}, "is not a regular file", nil},
		{"five pins", one(strings.Join(pins, "\n") + "\n"), "holds more than 4 pins", nil},
		{"an upper-case line", one(pins[0] + "\n" + strings.ToUpper(pins[1]) + "\n"), "line 2 of the seat pin file is not a key fingerprint", nil},
		{"a short line", one(pins[0][:63] + "\n"), "line 1 of the seat pin file is not a key fingerprint", nil},
		{"a line with a word after the pin", one(pins[0] + " seat\n"), "line 1 of the seat pin file is not a key fingerprint", nil},
		{"a pin twice", one(pins[0] + "\n" + pins[0] + "\n"), "line 2 of the seat pin file repeats a pin", nil},
		{"a pin twice after a comment", one("# a\n" + pins[0] + "\n\n" + pins[0] + "\n"), "line 4 of the seat pin file repeats a pin", nil},
		{"too large", one(pins[0] + "\n" + strings.Repeat("#", 5000) + "\n"), "holds more than 4096 bytes", nil},
		{"exactly the largest size", one(pins[0] + "\n" + strings.Repeat("#", maxSeatPinsBytes-65)), "", pins[:1]},
		{"four pins", one(strings.Join(pins[:4], "\n") + "\n"), "", pins[:4]},
		{"comments, blank lines and spaces", one("# the seat\n\n  " + pins[0] + "  \n\t" + pins[1] + "\n# end\n"), "", pins[:2]},
		{"no final newline", one(pins[2]), "", pins[2:3]},
		{"carriage returns", one(pins[0] + "\r\n" + pins[1] + "\r\n"), "", pins[:2]},
		{"an empty file", one(""), "", []string{}},
		{"only comments", one("# none yet\n\n"), "", []string{}},
	}
}

// listenCheckPins runs the table through read and compares each result with
// the case.
func listenCheckPins(t *testing.T, read func(path string) ([]string, error)) {
	t.Helper()
	for _, c := range listenPinCases(t) {
		path := c.build(t, t.TempDir())
		pins, err := read(path)
		switch {
		case c.want == "":
			if err != nil || pins == nil || len(pins) != len(c.wantPins) {
				t.Errorf("%s: %v %v", c.name, pins, err)
				continue
			}
			for i := range pins {
				if pins[i] != c.wantPins[i] {
					t.Errorf("%s: pin %d differs", c.name, i)
				}
			}
		default:
			if err == nil || !strings.Contains(err.Error(), c.want) || pins != nil {
				t.Errorf("%s: %v %v, want %q", c.name, pins, err, c.want)
			}
		}
		if err != nil {
			listenNoPinIn(t, c.name, err)
		}
	}
}

// listenNoPinIn fails when an error holds a 64-digit fingerprint or part of the
// pin file's own folder.
func listenNoPinIn(t *testing.T, name string, err error) {
	t.Helper()
	msg := err.Error()
	run := 0
	for _, r := range msg {
		if strings.ContainsRune("0123456789abcdef", r) {
			run++
			if run >= 16 {
				t.Errorf("%s: the error holds a pin: %q", name, msg)
				return
			}
		} else {
			run = 0
		}
	}
	if strings.Contains(msg, os.TempDir()) {
		t.Errorf("%s: the error holds a path: %q", name, msg)
	}
}

func listenPinsRules(t *testing.T) {
	listenCheckPins(t, ReadSeatPins)

	// What only the daemon user's rule refuses: a file that group or other can
	// reach.
	pin := listenFingerprints(t, 1)[0]
	for _, mode := range []os.FileMode{0o640, 0o604, 0o644, 0o660, 0o666, 0o710} {
		path := listenWriteFile(t, t.TempDir(), pin+"\n", mode)
		if pins, err := ReadSeatPins(path); err == nil || !strings.Contains(err.Error(), "is open to group or other; it must be mode 0600") || pins != nil {
			t.Errorf("mode %04o: %v %v", mode, pins, err)
		}
	}
	for _, mode := range []os.FileMode{0o600, 0o400} {
		path := listenWriteFile(t, t.TempDir(), pin+"\n", mode)
		if pins, err := ReadSeatPins(path); err != nil || len(pins) != 1 || pins[0] != pin {
			t.Errorf("mode %04o: %v %v", mode, pins, err)
		}
	}

	// pinnedIn: the handler's check holds for an exact pin and nothing else.
	pinned := [][]byte{[]byte(pin), []byte(listenFingerprints(t, 1)[0])}
	check := pinnedIn(pinned)
	for fp, want := range map[string]bool{
		pin:                         true,
		string(pinned[1]):           true,
		listenFingerprints(t, 1)[0]: false,
		pin[:63]:                    false,
		pin + "0":                   false,
		"":                          false,
	} {
		if got := check(fp); got != want {
			t.Errorf("pinnedIn(%q) = %v", fp, got)
		}
	}
	if upper := strings.ToUpper(pin); upper != pin && check(upper) {
		t.Error("pinnedIn takes the upper-case form")
	}
	if pinnedIn(nil)(pin) {
		t.Error("pinnedIn of no pins takes a key")
	}
}

// --- RootPinsRules ---

// listenOwnerOf returns the user and group ids of a path, or of its folder
// when there is no such path: the ids that stand for root in a test, so that
// every case runs unprivileged.
func listenOwnerOf(t *testing.T, path string) (uid, gid uint32) {
	t.Helper()
	fi, err := os.Lstat(path)
	if err != nil {
		if fi, err = os.Lstat(filepath.Dir(path)); err != nil {
			t.Fatal(err)
		}
	}
	sys, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatal("no owner")
	}
	return sys.Uid, sys.Gid
}

func listenRootPinsRules(t *testing.T) {
	// The line and file rules are the daemon user's rules, with the same texts.
	listenCheckPins(t, func(path string) ([]string, error) {
		uid, gid := listenOwnerOf(t, path)
		return readRootSeatPins(path, uid, gid)
	})

	pins := listenFingerprints(t, 2)
	content := "# the seat\n" + pins[0] + "\n" + pins[1] + "\n"
	root := func(path string) ([]string, error) {
		uid, gid := listenOwnerOf(t, path)
		return readRootSeatPins(path, uid, gid)
	}
	want, err := ReadSeatPins(listenWriteFile(t, t.TempDir(), content, 0o600))
	if err != nil || len(want) != 2 {
		t.Fatalf("the daemon's rule: %v %v", want, err)
	}

	// Others may read the file, which root owns: the daemon user reads it as
	// group or other. The daemon user's own rule refuses what the root rule
	// takes.
	for _, mode := range []os.FileMode{0o644, 0o640, 0o600, 0o444, 0o400} {
		path := listenWriteFile(t, t.TempDir(), content, mode)
		got, err := root(path)
		if err != nil || strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("mode %04o: %v %v", mode, got, err)
		}
		if mode&0o077 != 0 {
			if got, err := ReadSeatPins(path); err == nil || got != nil {
				t.Errorf("mode %04o: the daemon's rule took it: %v %v", mode, got, err)
			}
		}
	}

	// A file that group or other can write is refused.
	for _, mode := range []os.FileMode{0o664, 0o646, 0o666, 0o620, 0o602, 0o662, 0o757} {
		path := listenWriteFile(t, t.TempDir(), content, mode)
		got, err := root(path)
		if err == nil || got != nil || !strings.Contains(err.Error(), "the seat pin file is writable by group or other; it must not be") {
			t.Errorf("mode %04o: %v %v", mode, got, err)
		} else {
			listenNoPinIn(t, "mode", err)
		}
	}

	// Another owner or another group is not root.
	path := listenWriteFile(t, t.TempDir(), content, 0o644)
	uid, gid := listenOwnerOf(t, path)
	if got, err := readRootSeatPins(path, uid+1, gid); err == nil || got != nil || err.Error() != "the seat pin file is not root's" {
		t.Errorf("another owner: %v %v", got, err)
	}
	if got, err := readRootSeatPins(path, uid, gid+1); err == nil || got != nil || err.Error() != "the seat pin file's group is not root's" {
		t.Errorf("another group: %v %v", got, err)
	}
	if got, err := readRootSeatPins(path, uid+1, gid+1); err == nil || got != nil || err.Error() != "the seat pin file is not root's" {
		t.Errorf("another owner and group: %v %v", got, err)
	}

	// A path that is not absolute and clean is refused before anything is
	// opened, and the file it would name is not read.
	dir := t.TempDir()
	real := listenWriteFile(t, dir, content, 0o644)
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	uid, gid = listenOwnerOf(t, real)
	for name, p := range map[string]string{
		"relative":          "seat-pins",
		"relative with dot": "./" + SeatPinsFileName,
		"empty":             "",
		"a dot-dot":         filepath.Join(dir, "sub") + "/../" + SeatPinsFileName,
		"a double slash":    dir + "//" + SeatPinsFileName,
		"a dot":             dir + "/./" + SeatPinsFileName,
		"a trailing slash":  real + "/",
	} {
		got, err := readRootSeatPins(p, uid, gid)
		if err == nil || got != nil || err.Error() != "the seat pin file's path is not a clean absolute path" {
			t.Errorf("%s: %q: %v %v", name, p, got, err)
		}
	}
	if got, err := readRootSeatPins(real, uid, gid); err != nil || len(got) != 2 {
		t.Errorf("the clean path: %v %v", got, err)
	}

	// A FIFO is refused at once, with no one to write to it.
	fifo := filepath.Join(t.TempDir(), SeatPinsFileName)
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Fatal(err)
	}
	uid, gid = listenOwnerOf(t, fifo)
	done := make(chan error, 1)
	go func() {
		_, err := readRootSeatPins(fifo, uid, gid)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "is not a regular file") {
			t.Errorf("a FIFO: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("reading a FIFO hung")
	}

	// A link of either kind is refused, a link to a good file as well.
	good := listenWriteFile(t, t.TempDir(), content, 0o644)
	lnDir := t.TempDir()
	sym := filepath.Join(lnDir, SeatPinsFileName)
	if err := os.Symlink(good, sym); err != nil {
		t.Fatal(err)
	}
	uid, gid = listenOwnerOf(t, good)
	if got, err := readRootSeatPins(sym, uid, gid); err == nil || got != nil || !strings.Contains(err.Error(), "is a symbolic link") {
		t.Errorf("a symbolic link: %v %v", got, err)
	}
	hard := filepath.Join(lnDir, "other")
	if err := os.Link(good, hard); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{good, hard} {
		if got, err := readRootSeatPins(p, uid, gid); err == nil || got != nil || !strings.Contains(err.Error(), "has another link") {
			t.Errorf("a hard link %s: %v %v", filepath.Base(p), got, err)
		}
	}
}

// --- RootPinsDaemonOwnedRefused ---

func listenRootPinsDaemonOwnedRefused(t *testing.T) {
	pin := listenFingerprints(t, 1)[0]
	// Run as root, the files are made over to another user first: a file owned
	// by the daemon user, whoever that is, is not root's.
	own := func(path string) {
		t.Helper()
		if os.Geteuid() == 0 {
			if err := os.Chown(path, 65534, 65534); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, mode := range []os.FileMode{0o644, 0o600} {
		path := listenWriteFile(t, t.TempDir(), pin+"\n", mode)
		own(path)
		got, err := ReadRootSeatPins(path)
		if err == nil || got != nil || err.Error() != "the seat pin file is not root's" {
			t.Errorf("mode %04o: %v %v", mode, got, err)
		}
		if err != nil && strings.Contains(err.Error(), pin) {
			t.Errorf("mode %04o: the error holds the pin", mode)
		}
	}
	// The daemon user's own rule reads the 0600 file of its user.
	path := listenWriteFile(t, t.TempDir(), pin+"\n", 0o600)
	if got, err := ReadSeatPins(path); err != nil || len(got) != 1 || got[0] != pin {
		t.Errorf("the daemon's rule: %v %v", got, err)
	}
}

// --- ServesAnyHandler ---

func listenServesAnyHandler(t *testing.T) {
	r := newListenRig(t)
	var count atomic.Int32
	stop, err := r.l.Serve(listenEcho(&count), listenCaps, "; it serves probe only: a test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	if got := r.calls.Load(); got != 1 {
		t.Fatalf("Listen was called %d times", got)
	}

	// A pinned client gets its answer, with its own fingerprint as the peer.
	c, err := r.dial(r.seat, r.gate.Fingerprint(), listenCaps)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if got := c.Caps(); strings.Join(got, " ") != strings.Join(listenCaps, " ") {
		t.Fatalf("capabilities %q", got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var res struct {
		Peer   string          `json:"peer"`
		Params json.RawMessage `json:"params"`
	}
	if err := c.Call(ctx, "probe.echo", json.RawMessage(`{"n":7}`), &res); err != nil {
		t.Fatal(err)
	}
	if res.Peer != r.seat.Fingerprint() || string(res.Params) != `{"n":7}` {
		t.Fatalf("the answer %+v", res)
	}
	if count.Load() != 1 {
		t.Fatalf("the handler was called %d times", count.Load())
	}

	// A key that is not pinned does not get through the handshake, and neither
	// does a client that pins another gate.
	if c2, err := r.dial(listenIdentity(t, "seat"), r.gate.Fingerprint(), listenCaps); err == nil {
		c2.Close()
		t.Fatal("an unpinned key connected")
	}
	if c3, err := r.dial(r.seat, listenIdentity(t, "gate").Fingerprint(), listenCaps); err == nil {
		c3.Close()
		t.Fatal("a client that pins another gate connected")
	}
	if count.Load() != 1 {
		t.Fatalf("the handler was called %d times after the refused clients", count.Load())
	}

	// The start line names the address, the key and what is served, and no line
	// holds a pin.
	want := "seat gate: listening on " + r.sock + ", key fingerprint " + r.gate.Fingerprint() + "; it serves probe only: a test"
	if !r.lg.has(want) {
		t.Fatalf("no start line %q in %q", want, r.lg.all())
	}
	stop()
	for _, line := range r.lg.all() {
		if strings.Contains(line, r.seat.Fingerprint()) {
			t.Errorf("a line holds a pin: %q", line)
		}
	}

	// A list of capabilities that the server refuses ends it at once: the
	// listener is closed, nothing is served and the refusal is logged.
	r2 := newListenRig(t)
	var count2 atomic.Int32
	stop2, err := r2.l.Serve(listenEcho(&count2), []string{"Bad Cap"}, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop2)
	r2.lg.waitFor(t, "seat gate: stopped:")
	if c4, err := r2.dial(r2.seat, r2.gate.Fingerprint(), listenCaps); err == nil {
		c4.Close()
		t.Fatal("a client connected to a server that refused its configuration")
	}
	if count2.Load() != 0 {
		t.Fatal("the handler was called")
	}
	stop2()
}

// --- PassesPresence ---

// listenPassesPresence: the listener's Presence reaches the server's
// configuration, so a seat that connects is told up and one that leaves
// down. The listener is an in-memory one: no socket.
func listenPassesPresence(t *testing.T) {
	r := newListenRig(t)
	ln := newCGListener()
	r.l.Listen = func(network, address string) (net.Listener, error) { return ln, nil }
	type event struct {
		fp string
		up bool
	}
	events := make(chan event, 4)
	r.l.Presence = func(p seatgate.Peer, up bool) { events <- event{p.Fingerprint, up} }
	var count atomic.Int32
	stop, err := r.l.Serve(listenEcho(&count), listenCaps, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := seatgate.Dial(ctx, "gate.example:7443", seatgate.ClientConfig{
		TLS: seatgate.ClientTLS(r.seat, r.gate.Fingerprint(), "gate.example"), Caps: listenCaps, Dial: ln.dial})
	if err != nil {
		t.Fatal(err)
	}
	next := func() event {
		select {
		case e := <-events:
			return e
		case <-time.After(5 * time.Second):
			t.Fatal("no Presence call")
			return event{}
		}
	}
	if e := next(); !e.up || e.fp != r.seat.Fingerprint() {
		t.Fatalf("the up call %+v", e)
	}
	c.Close()
	if e := next(); e.up || e.fp != r.seat.Fingerprint() {
		t.Fatalf("the down call %+v", e)
	}
}

// --- StopWaits ---

func listenStopWaits(t *testing.T) {
	r := newListenRig(t)
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var once sync.Once
	releaseOnce := func() { once.Do(func() { close(release) }) }
	t.Cleanup(releaseOnce)
	h := seatgate.HandlerFunc(func(ctx context.Context, peer seatgate.Peer, op string, params json.RawMessage) (json.RawMessage, error) {
		entered <- struct{}{}
		<-release
		return json.RawMessage(`{"done":true}`), nil
	})
	stop, err := r.l.Serve(h, listenCaps, "")
	if err != nil {
		t.Fatal(err)
	}
	c, err := r.dial(r.seat, r.gate.Fingerprint(), listenCaps)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	callDone := make(chan error, 1)
	var res struct {
		Done bool `json:"done"`
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		callDone <- c.Call(ctx, "probe.slow", nil, &res)
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the handler was not called")
	}

	// Stop waits for the request in flight.
	stopped := make(chan struct{})
	go func() {
		stop()
		close(stopped)
	}()
	select {
	case <-stopped:
		t.Fatal("stop returned with a request in flight")
	case <-time.After(200 * time.Millisecond):
	}
	releaseOnce()
	select {
	case err := <-callDone:
		if err != nil || !res.Done {
			t.Fatalf("the call: %+v %v", res, err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the call did not return")
	}
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("stop did not return")
	}

	// A second stop, and several at once, return at once; a new connection
	// fails.
	var wg sync.WaitGroup
	again := make(chan struct{})
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			stop()
		}()
	}
	go func() {
		stop()
		wg.Wait()
		close(again)
	}()
	select {
	case <-again:
	case <-time.After(2 * time.Second):
		t.Fatal("a second stop waited")
	}
	if c2, err := r.dial(r.seat, r.gate.Fingerprint(), listenCaps); err == nil {
		c2.Close()
		t.Fatal("a client connected after the stop")
	}
	if r.lg.has("did not stop within") {
		t.Errorf("the bound was logged: %q", r.lg.all())
	}

	// A server that does not end: stop returns after the bound and says so.
	r2 := newListenRig(t)
	block := make(chan struct{})
	r2.l.serve = func(ctx context.Context, ln net.Listener, cfg seatgate.ServerConfig, h seatgate.Handler) error {
		<-block
		return nil
	}
	r2.l.stopWait = 50 * time.Millisecond
	var closeBlock sync.Once
	t.Cleanup(func() { closeBlock.Do(func() { close(block) }) })
	stop2, err := r2.l.Serve(h, listenCaps, "")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	stopped2 := make(chan struct{})
	go func() {
		stop2()
		close(stopped2)
	}()
	select {
	case <-stopped2:
	case <-time.After(10 * time.Second):
		t.Fatal("stop did not return at its bound")
	}
	if d := time.Since(start); d < 40*time.Millisecond {
		t.Errorf("stop returned after %v, before its bound", d)
	}
	if !r2.lg.has("did not stop within 50ms") {
		t.Errorf("the bound was not logged: %q", r2.lg.all())
	}
	stop2()
}

// --- RefusesBeforeListening ---

func listenRefusesBeforeListening(t *testing.T) {
	var count atomic.Int32
	h := listenEcho(&count)
	pins := listenFingerprints(t, MaxSeatPins+1)
	gate := listenIdentity(t, "gate")
	cases := []struct {
		name  string
		set   func(l *SeatGateListener)
		h     seatgate.Handler
		caps  []string
		want  string
		check bool // Check itself gives the error
	}{
		{"no address", func(l *SeatGateListener) { l.Addr = netip.AddrPort{} }, h, listenCaps, "seat gate: no address", true},
		{"no key", func(l *SeatGateListener) { l.Identity = seatgate.Identity{} }, h, listenCaps, "seat gate: no key", true},
		{"no pin", func(l *SeatGateListener) { l.Pins = nil }, h, listenCaps, "seat gate: no seat key is pinned", true},
		{"an empty pin list", func(l *SeatGateListener) { l.Pins = []string{} }, h, listenCaps, "seat gate: no seat key is pinned", true},
		{"too many pins", func(l *SeatGateListener) { l.Pins = pins }, h, listenCaps, "seat gate: more than 4 seat keys are pinned", true},
		{"a pin that is not a fingerprint", func(l *SeatGateListener) { l.Pins = []string{pins[0], "xyz"} }, h, listenCaps, "seat gate: a pin is not a key fingerprint", true},
		{"an upper-case pin", func(l *SeatGateListener) { l.Pins = []string{strings.ToUpper(pins[0])} }, h, listenCaps, "seat gate: a pin is not a key fingerprint", true},
		{"no handler", func(l *SeatGateListener) {}, nil, listenCaps, "seat gate: no handler", false},
		{"no capability", func(l *SeatGateListener) {}, h, nil, "seat gate: no capability to serve", false},
		{"an empty capability list", func(l *SeatGateListener) {}, h, []string{}, "seat gate: no capability to serve", false},
	}
	for _, c := range cases {
		var calls atomic.Int32
		l := &SeatGateListener{
			Addr: netip.MustParseAddrPort(listenAddr), Identity: gate, Pins: pins[:1],
			Listen: func(network, address string) (net.Listener, error) {
				calls.Add(1)
				return nil, errors.New("must not be called")
			},
		}
		c.set(l)
		err := l.Check()
		if c.check && (err == nil || err.Error() != c.want) {
			t.Errorf("%s: Check: %v, want %q", c.name, err, c.want)
		}
		if !c.check && err != nil {
			t.Errorf("%s: Check: %v", c.name, err)
		}
		stop, err := l.Serve(c.h, c.caps, "")
		if err == nil || err.Error() != c.want || stop != nil {
			t.Errorf("%s: Serve: %v, want %q", c.name, err, c.want)
		}
		if calls.Load() != 0 {
			t.Errorf("%s: Listen was called", c.name)
		}
		if strings.Contains(fmt.Sprint(err), pins[0]) {
			t.Errorf("%s: the error holds a pin", c.name)
		}
	}

	// A listener that cannot be opened serves nothing, with the text of the
	// gate's own.
	var calls atomic.Int32
	lg := &listenLog{}
	l := &SeatGateListener{
		Addr: netip.MustParseAddrPort(listenAddr), Identity: gate, Pins: pins[:1], Log: lg.logf,
		Listen: func(network, address string) (net.Listener, error) {
			calls.Add(1)
			return nil, errors.New("address in use\n")
		},
	}
	stop, err := l.Serve(h, listenCaps, "")
	if want := `seat gate: cannot listen on 192.0.2.10:7443: address in use\n`; err == nil || err.Error() != want || stop != nil {
		t.Fatalf("a listen failure: %v, want %q", err, want)
	}
	if calls.Load() != 1 || len(lg.all()) != 0 || count.Load() != 0 {
		t.Fatalf("a listen failure: %d calls, %q, %d handler calls", calls.Load(), lg.all(), count.Load())
	}
}

// --- ListenerFileUntagged ---

// listenHeader returns the lines of a file before its package clause.
func listenHeader(t *testing.T, name string) []string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	var head []string
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "package ") {
			return head
		}
		head = append(head, line)
	}
	t.Fatalf("%s has no package clause", name)
	return nil
}

func listenFileUntagged(t *testing.T) {
	for _, name := range []string{"seatgate_listen_linux.go", "seatgate_listen_linux_test.go"} {
		for _, line := range listenHeader(t, name) {
			if strings.HasPrefix(line, "//go:build") || strings.HasPrefix(line, "// +build") {
				t.Errorf("%s has a build constraint: %q", name, line)
			}
		}
	}
	data, err := os.ReadFile("seatgate_linux.go")
	if err != nil {
		t.Fatal(err)
	}
	if first, _, _ := strings.Cut(string(data), "\n"); first != "//go:build linux && ataniq_ownerchannel" {
		t.Errorf("seatgate_linux.go starts with %q", first)
	}
}

// --- ListenerImportsLeaf ---

func listenImportsLeaf(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "seatgate_listen_linux.go", nil, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Imports) == 0 {
		t.Fatal("no imports")
	}
	for _, imp := range f.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			t.Fatal(err)
		}
		first, _, _ := strings.Cut(path, "/")
		if path != "ataniq/internal/seatgate" && (strings.Contains(first, ".") || first == "ataniq") {
			t.Errorf("the listener imports %q", path)
		}
	}
}
