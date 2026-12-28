package mailboxconnect

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"slices"
	"time"

	"ataniq/internal/exchange/dialcheck"
	"ataniq/internal/exchange/mailboxwire"
	"ataniq/internal/peercred"
)

// The exit statuses of [Run].
const (
	statusDelivered = 0
	statusRefused   = 1
	statusUsage     = 2
	statusUnclear   = 3
)

// Limits are the time limits of one Run. A zero field is its default.
type Limits struct {
	// Dial bounds the connect; the default is 5 seconds.
	Dial time.Duration
	// Send bounds the hello and the body; the default is 15 seconds.
	Send time.Duration
	// Answer bounds the wait for the answer after that; the default is 30
	// seconds.
	Answer time.Duration
}

func (l Limits) withDefaults() Limits {
	if l.Dial <= 0 {
		l.Dial = 5 * time.Second
	}
	if l.Send <= 0 {
		l.Send = 15 * time.Second
	}
	if l.Answer <= 0 {
		l.Answer = 30 * time.Second
	}
	return l
}

// Config is the configuration of one Run. The fields up to Markers are the
// command's; the others are for tests only (see the package documentation),
// and their zero value is the production value.
type Config struct {
	// Socket is the path of the service's socket.
	Socket string
	// Project and Role are the lead's names.
	Project, Role string
	// Kind is what the file is, and Nonce the 32 hex digits of this delivery.
	Kind  mailboxwire.Kind
	Nonce string
	// File is the path of the file to deliver.
	File string
	// Markers are byte strings that no log and no letter may hold: what keys
	// and tokens begin with. Both kinds need at least one, and a result, which
	// has no place for free text, takes none.
	Markers [][]byte

	// WantFolderOwner is the user that must own the socket's folder. Test
	// only; zero means root.
	WantFolderOwner uint32
	// WantListener is the user that the listener must run as. Test only;
	// zero means root.
	WantListener uint32
	// Peer reads the listener's account. Test only; nil means the system's
	// reader.
	Peer peercred.Reader
	// Limits are the time limits. Test only; zero means the defaults.
	Limits Limits
}

// Run makes one delivery: see the package documentation.
func Run(cfg Config, stdout, stderr io.Writer) int {
	if stderr == nil {
		stderr = io.Discard
	}
	// The hello without its size and hash shows whether the words are in form.
	h := mailboxwire.Hello{Project: cfg.Project, Role: cfg.Role, Kind: cfg.Kind, Nonce: cfg.Nonce, SHA256: hash(nil)}
	if _, err := mailboxwire.FormatHello(h); err != nil || stdout == nil || !cfg.markersFit() {
		fmt.Fprintln(stderr, "ataniq-intake deliver: usage: the project and the role must be names, the kind and the nonce in form, and a log and a letter need markers")
		return statusUsage
	}
	number, code, clear := deliver(cfg, h)
	line, status := "unclear", statusUnclear
	switch {
	case !clear:
	case code != "":
		line, status = "refused "+string(code), statusRefused
	default:
		line, status = "delivered "+mailboxwire.FormatNumber(number), statusDelivered
	}
	if _, err := fmt.Fprintln(stdout, line); err != nil && status == statusDelivered {
		return statusUnclear
	}
	return status
}

// markersFit reports whether the kind has the markers that it needs. An empty
// one would be in every text.
func (cfg Config) markersFit() bool {
	if slices.ContainsFunc(cfg.Markers, func(m []byte) bool { return len(m) == 0 }) {
		return false
	}
	return (len(cfg.Markers) > 0) == (cfg.Kind != mailboxwire.KindResult)
}

// deliver returns the number of the file or the code of the refusal. clear is
// false when neither is known.
func deliver(cfg Config, h mailboxwire.Hello) (number int, code mailboxwire.Code, clear bool) {
	lim := cfg.Limits.withDefaults()
	var body []byte
	if cfg.Kind == mailboxwire.KindLog {
		body, code = readLog(cfg.File)
	} else {
		body, code = readFile(cfg.File, mailboxwire.MaxBody(cfg.Kind))
	}
	if code == "" && holdsMarker(body, cfg.Markers) {
		code = mailboxwire.CodeSecret
	}
	if code == "" && cfg.Kind == mailboxwire.KindResult && ofAnother(body, cfg.Project, cfg.Role) {
		code = mailboxwire.CodeProject
	}
	if code != "" {
		return 0, code, true
	}
	h.Size, h.SHA256 = int64(len(body)), hash(body)
	hello, err := mailboxwire.FormatHello(h)
	if err != nil {
		return 0, mailboxwire.CodeSize, true
	}
	if dialcheck.Socket(cfg.Socket, cfg.WantFolderOwner) != nil {
		return 0, mailboxwire.CodeSocket, true
	}
	c, err := net.DialTimeout("unix", cfg.Socket, lim.Dial)
	if err != nil {
		return 0, mailboxwire.CodeConnect, true
	}
	defer c.Close()
	conn, ok := c.(*net.UnixConn)
	if !ok {
		return 0, mailboxwire.CodeConnect, true
	}
	if !dialcheck.ListenerIs(cfg.Peer, conn, cfg.WantListener) {
		return 0, mailboxwire.CodePeer, true
	}

	conn.SetDeadline(time.Now().Add(lim.Send))
	message := append(hello, body...)
	n, err := conn.Write(message)
	// A failed write is not the end: a service that refused early may have
	// closed already, and its answer is still there to read. But without the
	// whole body it cannot have delivered anything.
	sent := err == nil && n == len(message)
	conn.CloseWrite()
	conn.SetDeadline(time.Now().Add(lim.Answer))
	line, rerr := mailboxwire.ReadLine(conn)
	a, perr := mailboxwire.ParseAnswer(line)
	switch {
	case rerr == nil && perr == nil && a.Code != "":
		// ParseAnswer gives a code of the closed list only.
		return 0, a.Code, true
	case rerr == nil && perr == nil && sent:
		return a.Number, "", true
	case sent:
		return 0, "", false
	case len(line) == 0:
		return 0, mailboxwire.CodeNoAnswer, true
	}
	return 0, mailboxwire.CodeReply, true
}

// ofAnother reports whether the body is a result that names another lead. What is
// no result at all is for the service to refuse.
func ofAnother(body []byte, project, role string) bool {
	r, err := mailboxwire.ParseResult(body)
	return err == nil && (r.Project != project || r.Role != role)
}

func hash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
