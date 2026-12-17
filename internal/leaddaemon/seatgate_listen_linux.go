package leaddaemon

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"ataniq/internal/seatgate"
)

// This file is the generic part of the seat gate: the address, the seat origin
// and the pin readers, and the listener that serves any [seatgate.Handler] on
// them with pinned-key TLS (package seatgate). It has no build tag but its
// _linux suffix and imports nothing but the standard library and package
// seatgate: nothing under internal/approval, no genesis, no chat. The
// owner-tagged composition over the handler of package gatehost and the owner
// channel's service is in seatgate_linux.go, which uses the listener; in a
// build without the owner tag nothing opens it yet.

const (
	// SeatGateDirName is the name of the gate's folder: owner/gate in a state
	// folder of the owner-channel build, where the command puts it, and the
	// same name under a managed state folder. It holds the gate's identity
	// (seatgate.CertFile and seatgate.KeyFile, made by
	// seatgate.WriteIdentityFiles) and the pin file.
	SeatGateDirName = "gate"
	// SeatPinsFileName is the name of the pin file in the gate's folder:
	// the fingerprints of the seat keys the gate lets in, one per line.
	SeatPinsFileName = "seat-pins"
	// MaxSeatPins is the most pins the file may hold: room for the seat's
	// key and its next one during a rotation, and two more.
	MaxSeatPins = 4
	// SeatGateIdentityName is the name in the gate's certificate.
	SeatGateIdentityName = "ataniq-gate"

	// maxSeatPinsBytes is the most the pin file may hold.
	maxSeatPinsBytes = 4 << 10
	// seatGateStopWait bounds how long stopping the gate waits for its
	// server, which lets the requests in flight finish for its own shutdown
	// grace (5 s) first.
	seatGateStopWait = 10 * time.Second
)

// ParseSeatGateAddr reads the address the gate listens on: one IP address
// and a port, such as 192.0.2.10:7443 or [2001:db8::10]:7443. A host name, a
// missing or zero port, an address with a zone, and an address that is not
// one host's (the wildcard of either family, a multicast address, the
// broadcast address) are refused. An IPv4 address written in IPv6 form is
// taken as the IPv4 address.
func ParseSeatGateAddr(s string) (netip.AddrPort, error) {
	ap, err := netip.ParseAddrPort(s)
	if err != nil {
		return netip.AddrPort{}, errors.New("the seat gate's address must be one IP address and a port, such as 192.0.2.10:7443 or [2001:db8::10]:7443; a host name is not taken")
	}
	a := ap.Addr()
	if a.Zone() != "" {
		return netip.AddrPort{}, errors.New("the seat gate's address must have no zone")
	}
	a = a.Unmap()
	if a.IsUnspecified() || a.IsMulticast() || a == netip.AddrFrom4([4]byte{255, 255, 255, 255}) {
		return netip.AddrPort{}, errors.New("the seat gate's address must be one address of this host, not a wildcard, multicast or broadcast address")
	}
	if ap.Port() == 0 {
		return netip.AddrPort{}, errors.New("the seat gate's address must name its port")
	}
	return netip.AddrPortFrom(a, ap.Port()), nil
}

// ReadSeatPins reads the pin file at path: a regular file, not a link (of
// either kind), owned by the daemon's user and not accessible to group or
// other (mode 0600 or narrower), of at most 4 KiB. Each line holds one
// fingerprint of a seat key, 64 lower-case hexadecimal digits; a blank line
// and a line that starts with # are skipped, and spaces around a line are
// not read. A line that is not a fingerprint, a fingerprint given twice and
// more than [MaxSeatPins] fingerprints are refused, and the error names the
// line by its number, never by what it holds. An empty list is not an error
// here; the gate refuses to start with one.
func ReadSeatPins(path string) ([]string, error) {
	return readPinFile(path, pinRule{
		uid:       uint32(os.Geteuid()),
		ownerText: "the seat pin file is not the daemon user's",
		denyMode:  0o077,
		modeText:  "the seat pin file is open to group or other; it must be mode 0600",
	})
}

// ReadRootSeatPins reads the pin file at path as [ReadSeatPins] does, but for
// a file that root owns: path must be absolute and clean, and the file a
// regular file, not a link (of either kind), owned by root (user and group
// 0), of at most 4 KiB, and not writable by group or other (mode 0644 and 0640
// do; the daemon user reads the file as other or as the group, so a file
// readable by others is the usual one). Its lines are read as
// [ReadSeatPins] reads them, and its errors name a line by its number, never
// by what it holds.
//
// It is the interim, pre-roster source of the managed gate's pins (N6 answer
// Q7 (a)): the gate reads it only while the host has no roster anchor, and
// the roster replica (row R2) replaces this path with a live pin set. It
// reads no configuration and decides nothing about the anchor, and nothing
// that calls it may assume the pins are read once.
func ReadRootSeatPins(path string) ([]string, error) {
	return readRootSeatPins(path, 0, 0)
}

// readRootSeatPins is [ReadRootSeatPins] with the user and group ids that
// stand for root, so that a test can read a file its own user made.
func readRootSeatPins(path string, uid, gid uint32) ([]string, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errors.New("the seat pin file's path is not a clean absolute path")
	}
	return readPinFile(path, pinRule{
		uid:       uid,
		ownerText: "the seat pin file is not root's",
		group:     true,
		gid:       gid,
		groupText: "the seat pin file's group is not root's",
		denyMode:  0o022,
		modeText:  "the seat pin file is writable by group or other; it must not be",
	})
}

// pinRule says who must own a pin file and what its mode must not hold; the
// rest of the rules (a regular file, one link, the size and the lines) are
// the same for every reader, so that they cannot drift.
type pinRule struct {
	uid       uint32      // the owner
	ownerText string      // the refusal of another owner
	group     bool        // whether the group is checked too
	gid       uint32      // the group, when it is
	groupText string      // the refusal of another group
	denyMode  os.FileMode // the permission bits the file must not have
	modeText  string      // the refusal of a mode that has one
}

// readPinFile opens path without following a link and reads its pins under
// rule.
func readPinFile(path string, rule pinRule) ([]string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		switch {
		case errors.Is(err, syscall.ELOOP):
			return nil, errors.New("the seat pin file is a symbolic link")
		case errors.Is(err, os.ErrNotExist):
			return nil, errors.New("there is no seat pin file")
		}
		return nil, errors.New("the seat pin file cannot be opened")
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, errors.New("the seat pin file cannot be read")
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	switch {
	case !st.Mode().IsRegular():
		return nil, errors.New("the seat pin file is not a regular file")
	case !ok || sys.Nlink != 1:
		return nil, errors.New("the seat pin file has another link")
	case sys.Uid != rule.uid:
		return nil, errors.New(rule.ownerText)
	case rule.group && sys.Gid != rule.gid:
		return nil, errors.New(rule.groupText)
	case st.Mode().Perm()&rule.denyMode != 0:
		return nil, errors.New(rule.modeText)
	case st.Size() > maxSeatPinsBytes:
		return nil, fmt.Errorf("the seat pin file holds more than %d bytes", maxSeatPinsBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSeatPinsBytes+1))
	if err != nil {
		return nil, errors.New("the seat pin file cannot be read")
	}
	if len(data) > maxSeatPinsBytes {
		return nil, fmt.Errorf("the seat pin file holds more than %d bytes", maxSeatPinsBytes)
	}
	pins := []string{}
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		switch {
		case !seatgate.ValidFingerprint(line):
			return nil, fmt.Errorf("line %d of the seat pin file is not a key fingerprint (64 lower-case hexadecimal digits)", i+1)
		case len(pins) == MaxSeatPins:
			return nil, fmt.Errorf("the seat pin file holds more than %d pins", MaxSeatPins)
		}
		for _, p := range pins {
			if p == line {
				return nil, fmt.Errorf("line %d of the seat pin file repeats a pin", i+1)
			}
		}
		pins = append(pins, line)
	}
	return pins, nil
}

// CanonicalSeatOrigin makes a seat origin canonical, by the daemon's rules: it
// takes https://HOST or https://HOST:443, HOST a lower-case domain name of
// letters, digits, dots and dashes (labels of 1 to 63 bytes that neither start
// nor end with a dash, at most 253 bytes, the last label not all digits), and
// no address literal, other port, path, query, fragment or user information.
// It returns https://HOST and the relying party id, HOST. The error is fixed
// and holds nothing of s.
//
// The seat app does not call it: seatapp.New checks its own origin with rules
// of its own (built on net/url), which take some hosts this function refuses
// (an underscore, a trailing dot, a last label of digits alone), and the
// desk's pairing view has a third check. They agree on the canonical form of
// an origin they all take, and a disagreement only makes the logins and
// decisions of such a seat fail, since the gate verifies against its own
// origin (docs/design/seat-gate.md, "The seat origin", lists the
// disagreements; the one function all three were to call is not built).
func CanonicalSeatOrigin(s string) (origin, rpID string, err error) {
	bad := errors.New("the seat origin is not https:// and a lower-case domain name, with no port but 443, path, query, fragment or user information")
	host, ok := strings.CutPrefix(s, "https://")
	if !ok {
		return "", "", bad
	}
	host = strings.TrimSuffix(host, ":443")
	if host == "" || len(host) > 253 {
		return "", "", bad
	}
	labels := strings.Split(host, ".")
	for _, l := range labels {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return "", "", bad
		}
		for i := 0; i < len(l); i++ {
			switch c := l[i]; {
			case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-':
			default:
				return "", "", bad
			}
		}
	}
	// A name whose last label is a number is read by a browser as an
	// address: a passkey is bound to a domain name.
	if strings.Trim(labels[len(labels)-1], "0123456789") == "" {
		return "", "", bad
	}
	return "https://" + host, host, nil
}

// pinnedIn is the pin check the handler asks on every call: whether fp is one
// of pins. It compares every pin, in constant time each.
func pinnedIn(pins [][]byte) func(fp string) bool {
	return func(fp string) bool {
		found := 0
		for _, p := range pins {
			found |= subtle.ConstantTimeCompare(p, []byte(fp))
		}
		return found == 1
	}
}

// SeatGateListener is the gate's TCP listener: pinned-key TLS and strict frames
// (package seatgate) in front of any [seatgate.Handler]. It knows nothing of
// what the handler serves. The owner-tagged [SeatGate] builds one over the
// handler of package gatehost; nothing else opens it yet.
//
// The pins are the ones the listener was given when it started: it reads no
// file, and a later change of the list takes effect at the next start.
type SeatGateListener struct {
	// Addr is where the gate listens; see [ParseSeatGateAddr]. Required.
	Addr netip.AddrPort
	// Identity is the gate's key. Required.
	Identity seatgate.Identity
	// Pins are the fingerprints of the seat keys the gate lets in, 1 to
	// [MaxSeatPins] of them, each valid. Required.
	Pins []string
	// Log receives the listener's lines: the one start line and a server that
	// stopped or did not stop as asked; nil discards them. No line holds a
	// pin.
	Log func(format string, a ...any)
	// Listen opens the listener; nil means net.Listen.
	Listen func(network, address string) (net.Listener, error)
	// Presence, when set, is told when a seat's connection is up (its hello
	// answered) and when it ends ([seatgate.ServerConfig].Presence): the
	// control cards' PeerUp, which knows from it whether a seat is reachable.
	// It runs in the connection's goroutine and must return quickly.
	Presence func(seatgate.Peer, bool)
	onStop   func() // managed listener returned, including an unexpected nil return

	serve    func(context.Context, net.Listener, seatgate.ServerConfig, seatgate.Handler) error // tests; nil means seatgate.Serve
	stopWait time.Duration                                                                      // tests; 0 means seatGateStopWait
}

func (l *SeatGateListener) logf(format string, a ...any) {
	if l.Log != nil {
		l.Log(format, a...)
	}
}

// Check refuses a listener without a valid address, key and pins: no
// address, no valid identity, no pin, more than [MaxSeatPins] or one that is
// not a fingerprint. It opens nothing.
func (l *SeatGateListener) Check() error {
	if !l.Addr.IsValid() {
		return errors.New("seat gate: no address")
	}
	if !seatgate.ValidFingerprint(l.Identity.Fingerprint()) {
		return errors.New("seat gate: no key")
	}
	if len(l.Pins) == 0 {
		return errors.New("seat gate: no seat key is pinned")
	}
	if len(l.Pins) > MaxSeatPins {
		return fmt.Errorf("seat gate: more than %d seat keys are pinned", MaxSeatPins)
	}
	for _, p := range l.Pins {
		if !seatgate.ValidFingerprint(p) {
			return errors.New("seat gate: a pin is not a key fingerprint")
		}
	}
	return nil
}

// Serve listens on Addr and serves h on it, answering a hello with caps, until
// the returned stop is called. It runs [SeatGateListener.Check] first, refuses
// a nil handler and an empty list of capabilities, and only then opens the
// listener: a refused listener opens nothing. h is passed to the server as it
// is; only a client whose key is one of Pins gets through the handshake, and
// h sees its fingerprint in the [seatgate.Peer] of each call. A list of
// capabilities that package seatgate refuses ends the server at once, which is
// logged; the listener is then closed and serves nothing.
//
// It writes one line once the listener is open, which names the address, the
// gate's key fingerprint and serves (what the handler serves, in words, which
// the caller made; it is made safe to log, and holds no pin).
//
// Stop stops accepting, lets the requests in flight finish for the server's
// shutdown grace, closes every connection and returns once the server has
// ended, or after a bound when it does not end (it is logged); it may be
// called more than once, and from several goroutines. A server that fails
// while the daemon runs ends the listener and is logged; the daemon goes on
// without it.
func (l *SeatGateListener) Serve(h seatgate.Handler, caps []string, serves string) (stop func(), err error) {
	if err := l.Check(); err != nil {
		return nil, err
	}
	if h == nil {
		return nil, errors.New("seat gate: no handler")
	}
	if len(caps) == 0 {
		return nil, errors.New("seat gate: no capability to serve")
	}
	listen := l.Listen
	if listen == nil {
		listen = net.Listen
	}
	ln, err := listen("tcp", l.Addr.String())
	if err != nil {
		return nil, fmt.Errorf("seat gate: cannot listen on %s: %s", l.Addr, SafeText(err.Error()))
	}
	serve := l.serve
	if serve == nil {
		serve = seatgate.Serve
	}
	wait := l.stopWait
	if wait == 0 {
		wait = seatGateStopWait
	}
	cfg := seatgate.ServerConfig{
		TLS:  seatgate.ServerTLS(l.Identity, append([]string(nil), l.Pins...)),
		Caps: append([]string(nil), caps...),
		// The server retries a failed accept until one succeeds; this line
		// says when a streak of failures starts, so that a lasting one shows.
		AcceptFailed: func() {
			l.logf("seat gate: accepting a connection failed; retrying until one succeeds")
		},
		Presence: l.Presence,
	}
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		err := serve(ctx, ln, cfg, h)
		if l.onStop != nil {
			l.onStop()
		}
		if err != nil {
			l.logf("seat gate: stopped: %s", SafeText(err.Error()))
		}
	}()
	l.logf("seat gate: listening on %s, key fingerprint %s%s", ln.Addr(), l.Identity.Fingerprint(), SafeText(serves))
	var once sync.Once
	return func() {
		once.Do(func() {
			cancel()
			t := time.NewTimer(wait)
			defer t.Stop()
			select {
			case <-ended:
			case <-t.C:
				l.logf("seat gate: the server did not stop within %s; its connections end with this process", wait)
			}
		})
	}, nil
}
