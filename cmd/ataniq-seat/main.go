// Command ataniq-seat serves the seat web app (package seatapp) on a Unix
// socket or a loopback address. A proxy in front owns the network port and the
// TLS; this command never listens on a non-loopback address.
//
//	ataniq-seat (--origin https://HOST | --origin-file PATH) (--socket PATH | --listen 127.0.0.1:PORT)
//	            [--rpid HOST] [--socket-mode 0660] [--client-addr-header NAME]
//	            [--identity DIR (--gate HOST:PORT --gate-pin-file PATH | --gate-entry NAME,HOST:PORT,PIN_FILE ...)]
//	            [--decision-guard DIR] [--notify-socket PATH] [--seat-journal DIR]
//	ataniq-seat gate-init --identity DIR
//	ataniq-seat journal-check --seat-journal DIR [--card-sha256 HEX]
//	ataniq-seat check-journal-rollback --seat-journal DIR
//
// The origin is the address the reverse proxy serves the app on, https on
// port 443, and has no default: it comes from --origin or from the first line
// of an owner-local file named by --origin-file. The app itself speaks plain
// HTTP behind the proxy.
//
// --socket needs --client-addr-header, the header the proxy sets to the
// client's address on every request: a client of a Unix socket has no address
// of its own, so the per-source limits would otherwise be one bucket for all.
//
// gate-init makes the seat's own key for the seat gate: a new identity
// (package seatgate) written to DIR as cert.pem and key.pem, the key with mode
// 0600, DIR made with mode 0700 when it is missing. It never overwrites: a
// file already there is an error and nothing is written. It prints one line,
// the key's fingerprint (64 lower-case hex digits), which the owner carries to
// the gate's pin list, and nothing else.
//
// --gate, --gate-pin-file and --identity link the app to the daemon through
// the seat gate (package seatgate, by way of package seatlink), and are given
// all three or none. --gate is the gate's address, HOST:PORT. --gate-pin-file
// names a file holding the gate key's fingerprint, which the owner carried
// here from the gate's host; it must be a regular file, not a link, of at most
// 1 KiB, that group and other cannot write, and hold exactly one fingerprint
// (64 lower-case hex digits). --identity is the folder gate-init
// wrote the seat's key to. The link is kept up in the background, with
// pinned-key TLS at both ends, and redialled when it drops; while it is down
// pairing answers daemon_unavailable, and a code the daemon refused answers
// code_refused. The login (/login/), the card pages (/cards/, behind a
// session) and the Card page's approve and deny ask the daemon through the
// same link, and the link recomputes each login challenge and each
// decision's challenge from the pin before the phone is asked. Phone
// decisions are for scratch state and the STAND-IN door only. Without the
// three flags the daemon port is not wired: pairing and login answer with
// the fixed code daemon_unavailable, and no card offers a decision.
//
// Repeat --gate-entry NAME,HOST:PORT,PIN_FILE with one --identity to serve a
// gate directory at /. Names are unique lowercase letters, digits and hyphens
// starting with a letter or digit (32 characters at most). Each pin file follows
// the --gate-pin-file rules. Each gate has its own session and scoped links.
// /pair/ asks which gate issued the scanned code. The single-gate notifier
// is available with --gate.
//
// --decision-guard names the authority host's state folder, the one the
// release switch keeps decisions.inhibit in: /var/lib/authority-host when it
// is not given, and an absolute path when it is. Before the app relays a
// decision's challenge or a decision to the gate, every time, the command
// asks decisionguard.Check of that folder; while the inhibit is there, or the
// folder or the file cannot be looked up, nothing is relayed and the phone is
// told "Decisions are paused on this host. Nothing was sent." under the code
// decisions_inhibited (fail closed: on a host without the folder no decision
// is ever relayed). Pairing, login and the reading of cards decide nothing
// and are not guarded. Each refusal is logged with the guard's fixed code.
//
// --notify-socket names the Unix socket of the notifier, an absolute path, and
// needs the gate link (the notices follow the cards the link watches). The
// notifier is a separate unit, not part of this command: it holds the push
// key and the subscriptions and is the only part that talks to a push
// service, while this command reaches nothing but the gate and that socket.
// When cards wait that the owner has not been told of, and no page of the
// app has polled for a minute, the command tells it one integer, how many
// cards wait (at most 999, never more than 30 answered calls a day), and
// nothing about them. A notifier that does not answer is logged at most once a
// minute and tried again after a wait that starts at a minute and doubles to
// half an hour; calls it did not answer do not count toward the 30, and at
// most 200 calls of any end are made a day. The same socket carries the
// phone's turning notices on and off (the card list's controls, which the app
// serves only when the flag is set): the app relays a subscription to the
// notifier and keeps none. Without the flag nothing is told to anyone and
// nothing changes.
//
// --seat-journal names the folder of the seat's own journal, an absolute path
// in its clean form, and needs the gate link. The journal is the file
// seat-journal.v1.jsonl in it, append-only, one record to a line, chained by
// digest: for every control card decision the seat relays, the canonical bytes
// of the card the phone was shown, their digest, the decision, the assertion's
// credential id and the time, written and synced before the decision is sent,
// and the outcome written after; and the seat's own acts on a desk (close,
// lock, brake off, unlock). It is the seat's record on the authority host,
// independent of the AI host: for a start card the digest is the card_sha256
// that the home signs into the launch record. The folder is made with mode
// 0700 when it is missing (its parent must exist), and the file with mode
// 0600; a link, a file of another user, a wider mode or a second writer is
// refused. A torn last line (a crash) is cut and noted; any other damage
// refuses the journal. Without the flag, or while the journal is unusable,
// failed or full, the seat relays no control card decision or key-removal
// request, and says so with
// the fixed code seat-journal-off, seat-journal-unusable, seat-journal-failed
// or seat-journal-full; pairing, login, the reading of cards and Qargi
// decisions go on. The journal holds no signature, no authenticator or client
// data, no challenge and no host line. "ataniq-seat journal-check
// --seat-journal DIR [--card-sha256 HEX]" reads it, changes nothing and takes
// no lock; see its usage.
//
// Nothing secret is printed or read from the command line. The pairing code
// is never printed.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"ataniq/internal/seatapp"
	"ataniq/internal/seatgate"
	"ataniq/internal/seatlink"
	"ataniq/internal/seatnotice"
)

const usageLine = "Usage: ataniq-seat (--origin https://HOST | --origin-file PATH) (--socket PATH | --listen LOOPBACK:PORT) [--rpid HOST] [--socket-mode MODE] [--client-addr-header NAME] [--identity DIR (--gate HOST:PORT --gate-pin-file PATH | --gate-entry NAME,HOST:PORT,PIN_FILE ...)] [--decision-guard DIR] [--notify-socket PATH] [--seat-journal DIR]\n" +
	"       " + rollbackUsage + "\n" +
	"--origin and --origin-file exclude each other; --socket and --listen exclude each other; --socket needs --client-addr-header; --listen takes an IP literal of the loopback range; --gate, --gate-pin-file and --identity go together; --decision-guard is an absolute folder (default " + defaultGuardDir + "); --notify-socket is the absolute path of the separate notifier unit's socket and needs --gate; --seat-journal is the absolute, clean path of the seat journal's folder and needs the gate link (without it no control card decision is relayed)."

const gateInitUsage = "Usage: ataniq-seat gate-init --identity DIR\n" +
	"Makes the seat's key for the seat gate in DIR and prints its fingerprint; it never overwrites."

// identityName is the name in the certificate of the seat's gate identity.
const identityName = "ataniq-seat"

// maxOriginFile bounds the origin file.
const maxOriginFile = 1 << 10

// maxPinFile bounds the gate's pin file.
const maxPinFile = 1 << 10

// shutdownGrace is how long a shutdown lets requests in flight finish.
const shutdownGrace = 10 * time.Second

// gateLinkHook, when not nil, is called with the gate client once it is made.
// It is for tests, which watch the link come up; the command never sets it.
var gateLinkHook func(*seatgate.Client)

// daemonHook, when not nil, is called with the daemon port the app is given.
// It is for tests; the command never sets it.
var daemonHook func(seatapp.Daemon)

// unwiredDaemon is the daemon port without a gate link: every call is
// ErrDaemonUnavailable, and a card is offered no decision.
type unwiredDaemon struct{}

func (unwiredDaemon) Pair(context.Context, seatapp.PairRequest) (seatapp.PairResult, error) {
	return seatapp.PairResult{}, seatapp.ErrDaemonUnavailable
}

func (unwiredDaemon) LoginChallenge(context.Context) (seatapp.LoginChallenge, error) {
	return seatapp.LoginChallenge{}, seatapp.ErrDaemonUnavailable
}

func (unwiredDaemon) Login(context.Context, seatapp.LoginRequest) (seatapp.LoginResult, error) {
	return seatapp.LoginResult{}, seatapp.ErrDaemonUnavailable
}

func (unwiredDaemon) List(context.Context) (seatapp.Listing, error) {
	return seatapp.Listing{}, seatapp.ErrDaemonUnavailable
}

func (unwiredDaemon) Show(context.Context, string) (seatapp.Card, error) {
	return seatapp.Card{}, seatapp.ErrDaemonUnavailable
}

func (unwiredDaemon) Pages(context.Context, string, int) (seatapp.PathsPage, error) {
	return seatapp.PathsPage{}, seatapp.ErrDaemonUnavailable
}

func (unwiredDaemon) Offer(string, string, seatapp.Reading, time.Time) seatapp.Offer {
	return seatapp.Offer{}
}

func (unwiredDaemon) DecideChallenge(context.Context, seatapp.DecideChallengeRequest) (seatapp.DecideChallenge, error) {
	return seatapp.DecideChallenge{}, seatapp.ErrDaemonUnavailable
}

func (unwiredDaemon) Decide(context.Context, seatapp.DecideRequest) (seatapp.DecideResult, error) {
	return seatapp.DecideResult{}, seatapp.ErrDaemonUnavailable
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := dispatch(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// dispatch runs the subcommand args name, or the server, and returns the exit
// code.
func dispatch(ctx context.Context, args []string, out, errout io.Writer) int {
	if len(args) > 0 && args[0] == "gate-init" {
		return gateInit(args[1:], out, errout)
	}
	if len(args) > 0 && args[0] == "journal-check" {
		return journalCheck(args[1:], out, errout)
	}
	if len(args) > 0 && args[0] == "check-journal-rollback" {
		return checkJournalRollback(args[1:], out, errout)
	}
	return run(ctx, args, errout, nil)
}

// gateInit makes the seat's gate identity in the folder --identity names and
// prints its fingerprint to out, and nothing else. It returns the exit code.
func gateInit(args []string, out, errout io.Writer) int {
	fs := flag.NewFlagSet("ataniq-seat gate-init", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dir := fs.String("identity", "", "folder for the seat's gate key")
	fail := func(msg string) int {
		fmt.Fprintf(errout, "ataniq-seat gate-init: %s\n%s\n", msg, gateInitUsage)
		return 2
	}
	if err := fs.Parse(args); err != nil {
		return fail("bad flags")
	}
	if fs.NArg() != 0 {
		return fail("no arguments are taken")
	}
	if *dir == "" {
		return fail("--identity is required")
	}
	// The errors of seatgate's file helpers are fixed texts, with no path
	// and nothing of the key.
	id, err := seatgate.WriteIdentityFiles(*dir, identityName)
	if err != nil {
		fmt.Fprintf(errout, "ataniq-seat gate-init: %v\n", err)
		return 1
	}
	fmt.Fprintln(out, id.Fingerprint())
	return 0
}

type gateConnection struct {
	address string
	client  *seatgate.Client
	link    *seatlink.Daemon
}

type gateEntry struct{ name, address, pin string }

// options is what the flags select.
type options struct {
	origin, originFile, rpid, socket, listen, clientAddrHeader string
	socketMode                                                 os.FileMode
	// gate, gatePinFile and identity are the gate link's flags; gatePin is
	// the fingerprint read from gatePinFile. All are empty without a link.
	gate, gatePinFile, identity, gatePin string
	entries                              []gateEntry
	// guardDir is the state folder decisionguard.Check is asked of before
	// each decision is relayed.
	guardDir string
	// notifySocket is the notifier unit's socket, empty for no notices.
	notifySocket string
	// seatJournal is the folder of the seat journal, empty for none.
	seatJournal string
}

// parse reads the flags. On failure it has printed the diagnostic and the
// usage to errout and returns the exit code to use.
func parse(args []string, errout io.Writer) (o options, code int, ok bool) {
	fs := flag.NewFlagSet("ataniq-seat", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	mode := fs.String("socket-mode", "0660", "permission bits of the socket file, octal")
	fs.StringVar(&o.origin, "origin", "", "the app's origin, https://host")
	fs.StringVar(&o.originFile, "origin-file", "", "owner-local file holding the origin")
	fs.StringVar(&o.rpid, "rpid", "", "relying party id, which must be the origin's host; that host when empty")
	fs.StringVar(&o.socket, "socket", "", "Unix socket path")
	fs.StringVar(&o.listen, "listen", "", "loopback address and port")
	fs.StringVar(&o.clientAddrHeader, "client-addr-header", "", "header the proxy sets to the client address")
	fs.Func("gate-entry", "repeat for each gate: NAME,HOST:PORT,PIN_FILE", func(arg string) error {
		fields := strings.SplitN(arg, ",", 3)
		if len(fields) != 3 || fields[0] == "" {
			return errors.New("expected NAME,HOST:PORT,PIN_FILE")
		}
		if err := checkGate(fields[1]); err != nil {
			return err
		}
		pin, err := readPinFile(fields[2])
		if err != nil {
			return err
		}
		o.entries = append(o.entries, gateEntry{fields[0], fields[1], pin})
		return nil
	})
	fs.StringVar(&o.gate, "gate", "", "the seat gate's address, host:port")
	fs.StringVar(&o.gatePinFile, "gate-pin-file", "", "file holding the gate key's fingerprint")
	fs.StringVar(&o.identity, "identity", "", "folder of the seat's gate key, made by gate-init")
	fs.StringVar(&o.guardDir, "decision-guard", defaultGuardDir, "the authority host's state folder, which holds decisions.inhibit")
	fs.StringVar(&o.notifySocket, "notify-socket", "", "absolute path of the Unix socket of the notifier, a separate unit that sends the push; empty for no notices")
	fs.StringVar(&o.seatJournal, "seat-journal", "", "absolute folder of the seat journal; without it no control card decision is relayed")
	fail := func(msg string) (options, int, bool) {
		fmt.Fprintf(errout, "ataniq-seat: %s\n%s\n", msg, usageLine)
		return options{}, 2, false
	}
	if err := fs.Parse(args); err != nil {
		return fail("bad flags")
	}
	if fs.NArg() != 0 {
		return fail("no arguments are taken")
	}
	if (o.socket == "") == (o.listen == "") {
		return fail("give exactly one of --socket and --listen")
	}
	if o.socket != "" && o.clientAddrHeader == "" {
		// A client of a Unix socket has no address: without the header the
		// proxy sets, every client would share one rate-limit bucket.
		return fail("--socket needs --client-addr-header: a Unix peer has no address, so all clients would share one limit")
	}
	if (o.origin == "") == (o.originFile == "") {
		return fail("give exactly one of --origin and --origin-file")
	}
	if o.originFile != "" {
		b, err := readSmallFile(o.originFile)
		if err != nil {
			return fail("--origin-file: " + err.Error())
		}
		o.origin = strings.TrimSpace(string(b))
	}
	u, err := url.Parse(o.origin)
	if err != nil || u.Hostname() == "" {
		return fail("--origin is not an origin")
	}
	if o.rpid == "" {
		o.rpid = u.Hostname()
	}
	m, err := strconv.ParseUint(*mode, 8, 32)
	if err != nil || m > 0o777 {
		return fail("--socket-mode is not an octal permission")
	}
	o.socketMode = os.FileMode(m)
	if o.listen != "" {
		if err := checkLoopback(o.listen); err != nil {
			return fail(err.Error())
		}
	}
	if !filepath.IsAbs(o.guardDir) {
		return fail("--decision-guard must be an absolute folder")
	}
	if len(o.entries) > 0 {
		if o.gate != "" || o.gatePinFile != "" || o.identity == "" {
			return fail("--gate-entry needs --identity and its own address and pin file")
		}
		if o.notifySocket != "" {
			return fail("--notify-socket requires a single --gate")
		}
	} else if n := countSet(o.gate, o.gatePinFile, o.identity); n != 0 && n != 3 {
		return fail("give --gate, --gate-pin-file and --identity together, or none of them")
	}
	if o.notifySocket != "" {
		if !filepath.IsAbs(o.notifySocket) {
			return fail("--notify-socket must be an absolute path")
		}
		if o.gate == "" {
			return fail("--notify-socket needs the gate link: the notices follow the cards it watches")
		}
	}
	if o.gate != "" {
		if err := checkGate(o.gate); err != nil {
			return fail(err.Error())
		}
		pin, err := readPinFile(o.gatePinFile)
		if err != nil {
			return fail("--gate-pin-file: " + err.Error())
		}
		o.gatePin = pin
		o.entries = []gateEntry{{address: o.gate, pin: pin}}
	}
	if o.seatJournal != "" {
		if !filepath.IsAbs(o.seatJournal) || filepath.Clean(o.seatJournal) != o.seatJournal {
			return fail("--seat-journal must be an absolute folder path, in its clean form")
		}
		if len(o.entries) == 0 {
			return fail("--seat-journal needs the gate link: the journal holds the decisions it relays")
		}
	}
	return o, 0, true
}

// countSet counts the strings that are not empty.
func countSet(ss ...string) int {
	n := 0
	for _, s := range ss {
		if s != "" {
			n++
		}
	}
	return n
}

// checkGate refuses a gate address that is not host:port with a host and a
// port from 1 to 65535, or whose host is an unspecified address.
func checkGate(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host == "" {
		return errors.New("--gate is not host:port")
	}
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
		return errors.New("--gate has no valid port")
	}
	if ip, err := netip.ParseAddr(host); err == nil && ip.IsUnspecified() {
		return errors.New("--gate must name the gate's host, not an unspecified address")
	}
	return nil
}

// readPinFile reads the gate's pin: a regular file, not a link, of at most
// maxPinFile bytes, that group and other cannot write, holding exactly one
// fingerprint and nothing but space around it. Its errors hold nothing of the
// file.
func readPinFile(path string) (string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", errors.New("cannot be read, or is a link")
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxPinFile {
		return "", errors.New("is not a small regular file")
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return "", errors.New("is writable by group or other")
	}
	b, err := io.ReadAll(io.LimitReader(f, maxPinFile+1))
	if err != nil || len(b) > maxPinFile {
		return "", errors.New("is not a small regular file")
	}
	pin := strings.TrimSpace(string(b))
	if !seatgate.ValidFingerprint(pin) {
		return "", errors.New("does not hold exactly one fingerprint of 64 lower-case hex digits")
	}
	return pin, nil
}

// serverName is the name the seat sends as the TLS server name for the gate:
// the host of the address when it is a name, none for an address literal.
// The gate's key is pinned, so the name is not checked.
func serverName(addr string) string {
	host, _, _ := net.SplitHostPort(addr)
	if _, err := netip.ParseAddr(host); err == nil {
		return ""
	}
	return host
}

// readSmallFile reads a regular file of at most maxOriginFile bytes.
func readSmallFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("cannot be read")
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxOriginFile {
		return nil, errors.New("is not a small regular file")
	}
	return io.ReadAll(io.LimitReader(f, maxOriginFile))
}

// checkLoopback refuses an address that is not an IP literal of the loopback
// range with a port.
func checkLoopback(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return errors.New("--listen is not host:port")
	}
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
		return errors.New("--listen has no valid port")
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.IsLoopback() {
		return errors.New("--listen must be a loopback IP address; the proxy owns the network")
	}
	return nil
}

// listen opens the listener the options select. A stale socket file (one
// nothing answers on) is replaced; any other file at the path is an error.
func listen(o options) (net.Listener, error) {
	if o.listen != "" {
		return net.Listen("tcp", o.listen)
	}
	if fi, err := os.Lstat(o.socket); err == nil {
		if fi.Mode().Type() != os.ModeSocket {
			return nil, errors.New("the --socket path exists and is not a socket")
		}
		if c, err := net.DialTimeout("unix", o.socket, time.Second); err == nil {
			c.Close()
			return nil, errors.New("another process answers on the --socket path")
		}
		if err := os.Remove(o.socket); err != nil {
			return nil, err
		}
	}
	// The socket file is made with the mode asked, not the process's umask
	// default, so there is no moment when it is wider.
	old := syscall.Umask(int(0o777 &^ o.socketMode))
	l, err := net.Listen("unix", o.socket)
	syscall.Umask(old)
	return l, err
}

// openRunJournal opens the seat journal of the folder the flag named, for the
// run, and logs the one fixed line of the outcome: the count of the control
// decisions that have no outcome, by count only, or the code and the fixed
// reason of a refused open. A refused open gives the journal that refuses
// every control decision; no folder gives none (a nil journal, which refuses
// them as off). The function it returns closes the journal.
func openRunJournal(dir string, o journalOptions, logf func(string, ...any)) (*seatJournal, func()) {
	if dir == "" {
		return nil, func() {}
	}
	j, err := openSeatJournal(dir, o)
	if err != nil {
		logf("ataniq-seat: %s: %s\n", codeJournalUnusable, journalReason(err))
		return unusableJournal(), func() {}
	}
	logf("ataniq-seat: the seat journal is open, %d control decisions have no outcome\n", len(j.uncertainSeqs()))
	return j, func() { j.Close() }
}

// run serves until ctx ends, then shuts down gracefully. ready, when not nil,
// is called with the listener's address once it accepts. It returns the exit
// code.
func run(ctx context.Context, args []string, errout io.Writer, ready func(net.Addr)) int {
	o, code, ok := parse(args, errout)
	if !ok {
		return code
	}
	// The link's refusals and the guard's are logged from other goroutines
	// than this one, so every write to errout that can come from them goes
	// through logf, one at a time.
	var logMu sync.Mutex
	logf := func(format string, args ...any) {
		logMu.Lock()
		defer logMu.Unlock()
		fmt.Fprintf(errout, format, args...)
	}
	// The seat journal is opened once, before anything listens, and shared by
	// every gate entry: one file, one seq. When its open is refused the seat
	// still serves everything but the control card decisions.
	journal, closeJournal := openRunJournal(o.seatJournal, journalOptions{}, logf)
	defer closeJournal()
	// guard puts a daemon port behind the guard of the state folder and the
	// journal's hooks of the gate with the pin.
	guard := func(d seatapp.Daemon, pin string) seatapp.Daemon {
		g := newGuardedDaemon(d, o.guardDir, func(code string) {
			logf("ataniq-seat: a decision was refused, decisions are paused on this host: %s\n", code)
		})
		return g.withControlJournal(newControlHook(journal, pin, logf))
	}
	var daemon seatapp.Daemon = unwiredDaemon{}
	var clients []gateConnection
	var gates []seatapp.Gate
	if len(o.entries) > 0 {
		id, err := seatgate.LoadIdentity(o.identity)
		if err != nil {
			// seatgate's errors are fixed texts, with no path and nothing
			// of the key.
			fmt.Fprintf(errout, "ataniq-seat: --identity: %v\n", err)
			return 2
		}
		for _, entry := range o.entries {
			client, err := seatgate.NewClient(entry.address, seatgate.ClientConfig{
				TLS:  seatgate.ClientTLS(id, entry.pin, serverName(entry.address)),
				Caps: seatlink.Caps(),
				// The link's budget keeps room at the gate for this many pings.
				PingInterval: seatlink.PingInterval,
			})
			if err != nil {
				fmt.Fprintf(errout, "ataniq-seat: %v\n", err)
				return 2
			}
			link, err := seatlink.New(client, seatlink.WithGatePin(entry.pin), seatlink.WithLogf(logf))
			if err != nil {
				fmt.Fprintf(errout, "ataniq-seat: %v\n", err)
				return 2
			}
			clients = append(clients, gateConnection{entry.address, client, link})
			if entry.name == "" {
				daemon = link
			} else {
				gates = append(gates, seatapp.Gate{Name: entry.name, Instance: entry.pin, Daemon: guard(link, entry.pin)})
			}
			if gateLinkHook != nil {
				gateLinkHook(client)
			}
		}
	}
	if len(gates) == 0 {
		pin := ""
		if len(o.entries) > 0 {
			pin = o.entries[0].pin
		}
		daemon = guard(daemon, pin)
		if daemonHook != nil {
			daemonHook(daemon)
		}
	} else {
		daemon = nil
	}
	cfg := seatapp.Config{
		Origin:           o.origin,
		RPID:             o.rpid,
		Daemon:           daemon,
		ClientAddrHeader: o.clientAddrHeader,
		Logf:             logf,
	}
	if len(clients) == 1 && len(gates) == 0 {
		cfg.GateOffers = clients[0].link.GateOffers
	}
	if o.notifySocket != "" {
		// The notifier is a separate unit: this command dials its socket,
		// once for each call, and tells it a count.
		nc, err := seatnotice.NewClient(o.notifySocket)
		if err != nil {
			fmt.Fprintf(errout, "ataniq-seat: --notify-socket: %v\n", err)
			return 2
		}
		cfg.Notifier = pushNotifier{nc}
	}
	// Open starts the notices' goroutine when there is a notifier; Close,
	// deferred here, stops it when the command ends.
	var h *seatapp.App
	var err error
	if len(gates) != 0 {
		h, err = seatapp.OpenGates(cfg, gates)
	} else {
		h, err = seatapp.Open(cfg)
	}
	if err != nil {
		fmt.Fprintf(errout, "ataniq-seat: %v\n", err)
		return 2
	}
	defer h.Close()
	l, err := listen(o)
	if err != nil {
		fmt.Fprintf(errout, "ataniq-seat: %v\n", err)
		return 1
	}
	srv := seatapp.Server(h)
	lctx, stopLinks := context.WithCancel(ctx)
	var workers sync.WaitGroup
	defer func() {
		stopLinks()
		workers.Wait()
	}()
	for _, gate := range clients {
		workers.Go(func() { gate.client.Run(lctx) })
		workers.Go(func() { logHellos(lctx, gate.client, helloEvery, logf) })
		gate.link.StartWatch()
		defer gate.link.Close()
		logf("ataniq-seat: linking to the seat gate at %s\n", gate.address)
	}
	logf("ataniq-seat: decisions follow the guard in %s\n", o.guardDir)
	logf("ataniq-seat: serving on %s\n", l.Addr())
	if ready != nil {
		ready(l.Addr())
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(l) }()
	select {
	case err := <-done:
		logf("ataniq-seat: %v\n", err)
		return 1
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logf("ataniq-seat: shutdown: %v\n", err)
		return 1
	}
	return 0
}
