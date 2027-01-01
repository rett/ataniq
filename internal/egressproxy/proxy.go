// Package egressproxy is the CONNECT proxy of the managed leads: it tunnels
// a lead's TLS connections to a fixed list of host names on port 443 and
// nothing else, without decrypting them.
//
// It accepts one request per connection: CONNECT with an authority host:443
// whose host is byte-equal to a listed name (lower case, no trailing dot).
// It refuses every other method (405), an unlisted name, an IP literal or
// another port (403), a malformed request (400), a header block over
// MaxHeader (431) or not complete within HeaderTime (408), and a connection
// beyond MaxConns or MaxAllConns or without a known account (503, below).
// Every one of these refusals is decided before the dialer is called, so an
// unlisted name is never resolved. Only then it dials the listed name through
// Config.Dialer within DialTime (502 on a failure). Every answer carries the
// Ataniq-Egress header with Config.Signature, so the client knows the answer
// came from this proxy.
//
// With Config.AnyName the list is no longer the limit: a CONNECT may also name
// any other host by a public DNS name. Such a name is lower case, has a dot
// and no trailing one, is no IP literal in any spelling and does not end in a
// special label such as localhost, local or internal (403, not-public). All
// the rest of this text holds as it stands. A client can then choose a name
// that resolves to any address, so only the Dialer keeps it from the host and
// its networks.
//
// With Config.Refuse the caller names hosts that no client may reach, listed or
// not (403, denied).
//
// With Config.Plain a connection whose first request line is well formed and
// names another method than CONNECT goes to that handler in place of the 405.
// It keeps its place in the limits until the handler returns.
//
// After the 200 the first TLS record must be a ClientHello whose one
// server_name equals the CONNECT host, without the encrypted_client_hello
// extension; any other first record closes both sides. The record goes
// upstream unchanged, and the bytes are copied both ways, with half-close,
// until both directions end or no byte moves for Idle. A tunnel that both
// directions ended is logged with the side that closed first
// (client-closed, upstream-closed); one that the idle watch or a shutdown
// ended is logged as idle or shutdown, also after one side half-closed.
//
// The proxy holds no credential and no key: it sees only the TLS bytes and
// never logs headers, content or ClientHello bytes. What a Plain handler holds
// and logs is that handler's part. The proxy writes one journal line through
// Config.Log per tunnel and per refusal, with the number of the client's
// account when it is known. The refusal lines and the lines of the tunnels that
// ended before an accepted ClientHello (no-hello, not-tls, sni-mismatch, ech)
// share their account's budget of RefusalLinesPerMinute; the lines over it are
// counted in the account's one refused-held line when the minute ends. A tunnel
// that carried an accepted ClientHello is always logged. A refusal line names
// the CONNECT host; it names no host for any other method, whose target can
// carry a path and a query. What a client writes before the port of a CONNECT
// can be any text too: with Config.HostsOnly the line has it only when it is a
// host name or an address.
//
// A 503 is written and the connection closed at once, without draining what
// the client sent, so a client that already sent bytes can see a reset in
// place of the signed 503.
//
// One server serves every local account on its one listener. Each managed
// lead has a workload account of its own. The server asks Config.Caller at
// each accept which account owns the client's end, and counts for each
// account the open connections (MaxConns) and the refusal lines, so no
// account can take those of another. A connection without a known account is
// refused and takes no place; the refusal lines of all such connections share
// one budget of their own. What all accounts share is MaxAllConns, which
// protects the process and not one account from another, and the process with
// its one accept loop: when it ends, every tunnel ends.
package egressproxy

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Dialer opens the upstream connection to a name that the proxy let pass. The
// pinned dialer of the render broker's transport satisfies it.
type Dialer interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
}

// Config is the proxy's fixed configuration. The limits take their defaults
// when zero.
type Config struct {
	// Hosts are the only names a CONNECT may name without AnyName: lower-case
	// DNS names, no IP literal, no trailing dot, no wildcard and no port.
	Hosts []string
	// AnyName lets a CONNECT also name any public DNS name that Hosts does
	// not list. The Dialer must then refuse every address that the client may
	// not reach, whatever name led to it.
	AnyName bool
	// Refuse tells whether a CONNECT to host is refused although Hosts or
	// AnyName would let it pass. It gets what the client wrote, and a name in
	// another case or with a trailing dot passes nowhere, so an exact comparison
	// is enough. It is called for each such CONNECT, also several at once.
	// Nil refuses none.
	Refuse func(host string) bool
	// Port is the only port a CONNECT may name; it must be 443.
	Port uint16
	// Signature is the Ataniq-Egress value of every answer: 1 to 128
	// printable ASCII characters, no space at either end.
	Signature string
	// Dialer opens the upstream connections. Its DialContext must return
	// soon after its context ends: a dial abandoned at DialTime runs on in
	// its own goroutine and no longer counts against MaxConns.
	Dialer Dialer
	// Caller answers the local account that owns the client's end of an
	// accepted connection. It runs in the accept loop, so it must answer
	// soon. Nil asks the kernel.
	Caller func(c net.Conn) (uint32, error)
	// Plain serves a connection whose first request is not a CONNECT, and the
	// server closes it when Plain returns. When the server ends, ctx ends, c is
	// closed, and Serve waits for Plain. The read deadline of HeaderTime still
	// stands: Plain moves it when it has read its header. Plain must not panic.
	// Nil refuses such a request with 405.
	Plain func(ctx context.Context, c *PlainConn)
	// Log takes one journal line at a time; the server serializes calls.
	Log func(line string)
	// HostsOnly makes a refusal line say "(not a host name)" for a CONNECT
	// host that is neither a name as Hosts takes it nor an address. Without it
	// the line has whatever the client wrote there, escaped and cut.
	HostsOnly bool
	// DialTime bounds one dial, from 1 s to 30 s. It has no default.
	DialTime time.Duration

	// MaxHeader bounds the request line and headers in bytes (4096).
	MaxHeader int
	// HeaderTime bounds reading the request line and headers (10 s).
	HeaderTime time.Duration
	// HelloTime bounds reading the first TLS record after the 200 (10 s).
	HelloTime time.Duration
	// MaxHello bounds the first TLS record's body in bytes (16384).
	MaxHello int
	// Idle closes a tunnel in which no byte moved either way for this
	// long (15 min). A tunnel has no total cap.
	Idle time.Duration
	// MaxConns bounds the connections that one account holds open at once,
	// from accept to close (64).
	MaxConns int
	// MaxAllConns bounds the connections of all accounts together (512). It
	// protects the process, not one account from another, and must not be
	// below MaxConns.
	MaxAllConns int
	// RefusalLinesPerMinute bounds one account's refusal lines of one minute,
	// together with the lines of its tunnels that ended before an accepted
	// hello (10). The connections without a known account share one such
	// budget.
	RefusalLinesPerMinute int
}

const (
	defaultMaxHeader    = 4096
	defaultHeaderTime   = 10 * time.Second
	defaultHelloTime    = 10 * time.Second
	defaultMaxHello     = 16384
	defaultIdle         = 15 * time.Minute
	defaultMaxConns     = 64
	defaultMaxAllConns  = 512
	defaultRefusalLines = 10

	minDialTime = time.Second
	maxDialTime = 30 * time.Second

	// tlsMaxPlaintext is the largest TLS record body a ClientHello may use.
	tlsMaxPlaintext = 16384
	// answerTime bounds writing an answer to the client.
	answerTime = 2 * time.Second
	// lingerTime and lingerBytes bound the read that drains a refused
	// client's unread bytes, so the close does not reset the answer away.
	lingerTime  = 500 * time.Millisecond
	lingerBytes = 64 << 10
)

// Server is a configured proxy. Serve runs it.
type Server struct {
	c     Config
	hosts map[string]bool

	// now is the clock of the journal's seconds; New takes time.Now.
	now func() time.Time
	// minute ends the refusal-line minute; nil takes a one-minute ticker.
	minute <-chan time.Time

	logMu sync.Mutex

	mu      sync.Mutex
	open    map[*session]struct{}
	usage   map[account]*usage // of the accounts that have something to count
	closing bool
	served  bool
}

// account is the local account of a connection. The zero value stands for the
// connections without a known account and is not account 0.
type account struct {
	uid   uint32
	known bool
}

// member is the uid member of a journal line, with its leading space; a line
// without a known account has none.
func (a account) member() string {
	if !a.known {
		return ""
	}
	return fmt.Sprintf(" uid=%d", a.uid)
}

// compare orders the accounts by number, the one that is not known last.
func (a account) compare(b account) int {
	if a.known != b.known {
		if a.known {
			return -1
		}
		return 1
	}
	return cmp.Compare(a.uid, b.uid)
}

// usage is what the server counts for one account.
type usage struct {
	open  int // open connections; always 0 without a known account
	shown int // refusal lines written this minute
	held  int // refusal lines held back this minute
}

// New checks c and makes a server with the real clock.
func New(c Config) (*Server, error) { return newServer(c, time.Now, nil) }

func newServer(c Config, now func() time.Time, minute <-chan time.Time) (*Server, error) {
	if len(c.Hosts) == 0 {
		return nil, errors.New("egressproxy: the host list is empty")
	}
	hosts := make(map[string]bool, len(c.Hosts))
	for _, h := range c.Hosts {
		if !validHost(h) {
			return nil, fmt.Errorf("egressproxy: the host %q is not a lower-case exact name", h)
		}
		if hosts[h] {
			return nil, fmt.Errorf("egressproxy: the host %q is listed twice", h)
		}
		hosts[h] = true
	}
	if c.Port != 443 {
		return nil, fmt.Errorf("egressproxy: the port %d is not 443", c.Port)
	}
	if !validSignature(c.Signature) {
		return nil, errors.New("egressproxy: the signature is not 1 to 128 printable ASCII characters")
	}
	if c.Dialer == nil {
		return nil, errors.New("egressproxy: no dialer")
	}
	if c.Log == nil {
		return nil, errors.New("egressproxy: no log")
	}
	if c.DialTime < minDialTime || c.DialTime > maxDialTime {
		return nil, fmt.Errorf("egressproxy: the dial time %v is not from 1s to 30s", c.DialTime)
	}
	if c.MaxHeader < 0 || c.HeaderTime < 0 || c.HelloTime < 0 || c.MaxHello < 0 || c.Idle < 0 || c.MaxConns < 0 || c.MaxAllConns < 0 || c.RefusalLinesPerMinute < 0 {
		return nil, errors.New("egressproxy: a limit is negative")
	}
	if c.MaxHello > tlsMaxPlaintext {
		return nil, fmt.Errorf("egressproxy: MaxHello %d is over %d", c.MaxHello, tlsMaxPlaintext)
	}
	setDefault(&c.MaxHeader, defaultMaxHeader)
	setDefault(&c.HeaderTime, defaultHeaderTime)
	setDefault(&c.HelloTime, defaultHelloTime)
	setDefault(&c.MaxHello, defaultMaxHello)
	setDefault(&c.Idle, defaultIdle)
	setDefault(&c.MaxConns, defaultMaxConns)
	setDefault(&c.MaxAllConns, defaultMaxAllConns)
	setDefault(&c.RefusalLinesPerMinute, defaultRefusalLines)
	if c.MaxAllConns < c.MaxConns {
		return nil, fmt.Errorf("egressproxy: MaxAllConns %d is below MaxConns %d", c.MaxAllConns, c.MaxConns)
	}
	if c.Caller == nil {
		c.Caller = kernelCaller
	}
	c.Hosts = append([]string(nil), c.Hosts...)
	return &Server{c: c, hosts: hosts, now: now, minute: minute, open: map[*session]struct{}{}, usage: map[account]*usage{}}, nil
}

func setDefault[T int | time.Duration](v *T, d T) {
	if *v == 0 {
		*v = d
	}
}

// validHost accepts a lower-case DNS name of at least two labels whose last
// label is not all digits: no IP literal, trailing dot, wildcard or port.
func validHost(h string) bool {
	if len(h) == 0 || len(h) > 253 {
		return false
	}
	if _, err := netip.ParseAddr(h); err == nil {
		return false
	}
	labels := strings.Split(h, ".")
	if len(labels) < 2 {
		return false
	}
	for _, l := range labels {
		if len(l) == 0 || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for i := 0; i < len(l); i++ {
			c := l[i]
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	last := labels[len(labels)-1]
	return strings.Trim(last, "0123456789") != ""
}

func validSignature(s string) bool {
	if len(s) == 0 || len(s) > 128 || s[0] == ' ' || s[len(s)-1] == ' ' {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// Serve accepts on l until ctx ends, then stops accepting, closes the open
// tunnels (end=shutdown) and every other open connection, waits for their
// handlers and answers nil. An accept failure other than a passing shortage
// ends it the same way with that failure. A server serves once.
func (s *Server) Serve(ctx context.Context, l net.Listener) error {
	s.mu.Lock()
	if s.served {
		s.mu.Unlock()
		return errors.New("egressproxy: the server already served")
	}
	s.served = true
	s.mu.Unlock()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var handlers sync.WaitGroup
	minuteDone := make(chan struct{})
	go func() {
		defer close(minuteDone)
		s.minutes(ctx)
	}()
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()

	var failure error
	backoff := time.Duration(0)
	for {
		conn, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			if passing(err) {
				backoff = min(max(2*backoff, 5*time.Millisecond), time.Second)
				select {
				case <-ctx.Done():
				case <-time.After(backoff):
				}
				continue
			}
			failure = err
			break
		}
		backoff = 0
		var who account
		var ss *session
		reason := "caller"
		if uid, err := s.c.Caller(conn); err == nil {
			who = account{uid: uid, known: true}
			ss, reason = s.admit(conn, who)
		}
		if ss == nil {
			// No drain here, so as not to hold the accept loop: a client
			// that already sent bytes can see a reset in place of the 503.
			s.refuse(conn, nil, who, 503, reason, "", false)
			conn.Close()
			continue
		}
		handlers.Add(1)
		go func() {
			defer handlers.Done()
			defer s.release(ss)
			s.handle(ctx, ss)
		}()
	}
	cancel()
	s.mu.Lock()
	s.closing = true
	for ss := range s.open {
		ss.force("shutdown")
	}
	s.mu.Unlock()
	handlers.Wait()
	<-minuteDone
	s.endMinute()
	return failure
}

// passing is an accept failure that a later accept may not meet.
func passing(err error) bool {
	return errors.Is(err, syscall.EMFILE) || errors.Is(err, syscall.ENFILE) ||
		errors.Is(err, syscall.ENOBUFS) || errors.Is(err, syscall.ENOMEM) ||
		errors.Is(err, syscall.ECONNABORTED) || errors.Is(err, syscall.EINTR)
}

// admit counts conn against who's MaxConns and against MaxAllConns, or
// answers no session and the reason: busy when who is at its own limit (or
// the server is closing), else full when all accounts together are at theirs.
func (s *Server) admit(conn net.Conn, who account) (*session, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.usage[who]
	if s.closing || u != nil && u.open >= s.c.MaxConns {
		return nil, "busy"
	}
	if len(s.open) >= s.c.MaxAllConns {
		return nil, "full"
	}
	ss := &session{client: conn, who: who, done: make(chan struct{})}
	s.open[ss] = struct{}{}
	s.usageOf(who).open++
	return ss, ""
}

// release closes ss and gives its place back.
func (s *Server) release(ss *session) {
	ss.closeAll()
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.open, ss)
	u := s.usage[ss.who]
	u.open--
	if *u == (usage{}) {
		delete(s.usage, ss.who)
	}
}

// usageOf is who's record, made when there is none. The caller holds s.mu and
// counts something in it. release and endMinute forget a record that counts
// nothing any more, so the records never outgrow the accounts in use.
func (s *Server) usageOf(who account) *usage {
	u := s.usage[who]
	if u == nil {
		u = &usage{}
		s.usage[who] = u
	}
	return u
}

// session is one accepted connection and, once dialed, its upstream.
type session struct {
	client net.Conn
	who    account
	done   chan struct{}

	mu       sync.Mutex
	upstream net.Conn
	forced   string // idle or shutdown, when the server ended it
	first    string // client-closed or upstream-closed: the first side seen to end
	halves   int    // the directions of the tunnel that ended at their source
	ended    bool   // the session ended without force
}

// sourceEnded records that a pump saw its source end (or its write fail)
// with reason. Only the first one counts: it is recorded before the pump
// closes or half-closes anything, so the other direction can only end
// after it.
func (ss *session) sourceEnded(reason string) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.first == "" {
		ss.first = reason
	}
}

// firstEnd is the end that sourceEnded recorded first.
func (ss *session) firstEnd() string {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return ss.first
}

// force closes both sides. Unless the session already ended without it, it
// names reason as the end, also after a half-close: a tunnel ends by its
// sides only when both directions ended.
func (ss *session) force(reason string) {
	ss.mu.Lock()
	if !ss.ended && ss.forced == "" {
		ss.forced = reason
	}
	up := ss.upstream
	ss.mu.Unlock()
	ss.client.Close()
	if up != nil {
		up.Close()
	}
}

func (ss *session) setUpstream(c net.Conn) bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.forced != "" {
		return false
	}
	ss.upstream = c
	return true
}

func (ss *session) forcedReason() string {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return ss.forced
}

// sideClosed records that one direction of the tunnel ended at its source
// and was half-closed. When both have, the tunnel ended by its sides and a
// later force no longer names the end.
func (ss *session) sideClosed() {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	ss.halves++
	if ss.halves == 2 {
		ss.ended = true
	}
}

// closeAll ends the session without force and closes both sides.
func (ss *session) closeAll() {
	ss.mu.Lock()
	ss.ended = true
	up := ss.upstream
	ss.mu.Unlock()
	ss.client.Close()
	if up != nil {
		up.Close()
	}
}

func (s *Server) handle(ctx context.Context, ss *session) {
	conn := ss.client
	br := bufio.NewReaderSize(conn, s.c.MaxHeader)
	conn.SetReadDeadline(time.Now().Add(s.c.HeaderTime))
	if s.c.Plain != nil && plainRequest(br) {
		s.c.Plain(ctx, &PlainConn{Conn: conn, r: br, s: s, who: ss.who})
		return
	}
	req, perr := readRequest(br, s.c.MaxHeader)
	if perr != nil {
		if ss.forcedReason() != "" {
			return
		}
		s.refuse(conn, br, ss.who, perr.code, perr.reason, perr.host, perr.hasHost)
		return
	}
	host := req.host
	if code, reason := s.judge(req); code != 0 {
		logHost, hasHost := req.logHost()
		s.refuse(conn, br, ss.who, code, reason, logHost, hasHost)
		return
	}
	conn.SetReadDeadline(time.Time{})

	up, err := s.dial(ctx, host)
	if err != nil {
		if ctx.Err() != nil || ss.forcedReason() != "" {
			return
		}
		s.refuse(conn, br, ss.who, 502, "dial", host, true)
		return
	}
	if !ss.setUpstream(up) {
		up.Close()
		return
	}
	start := s.now()
	t := &tunnel{s: s, ss: ss, br: br, up: up, host: host}
	end := t.run()
	if f := ss.forcedReason(); f != "" {
		end = f
	}
	secs := int64(s.now().Sub(start) / time.Second)
	line := fmt.Sprintf("tunnel host=%s port=%d up=%d down=%d seconds=%d%s end=%s",
		host, s.c.Port, t.upBytes.Load(), t.downBytes.Load(), secs, ss.who.member(), end)
	if !t.hello {
		// A tunnel that ended before an accepted hello (no-hello, not-tls,
		// sni-mismatch, ech, or a shutdown while the hello was awaited) is
		// as cheap to cause as a refusal, so its line shares their budget.
		s.refusal(ss.who, line)
		return
	}
	s.log(line)
}

// judge refuses a well-formed request that names no listed name, nor with
// AnyName a public one, on the listed port, or one that Refuse keeps back; it
// calls no dialer and no resolver.
func (s *Server) judge(r request) (int, string) {
	if r.method != "CONNECT" {
		return 405, "method"
	}
	if r.literal {
		return 403, "literal"
	}
	if r.port != strconv.Itoa(int(s.c.Port)) {
		return 403, "port"
	}
	if !s.hosts[r.host] {
		if !s.c.AnyName {
			return 403, "not-listed"
		}
		if !publicName(r.host) {
			return 403, "not-public"
		}
	}
	if s.c.Refuse != nil && s.c.Refuse(r.host) {
		return 403, "denied"
	}
	return 0, ""
}

// dial opens the upstream within DialTime, whether or not the dialer keeps
// to its context.
func (s *Server) dial(ctx context.Context, host string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, s.c.DialTime)
	defer cancel()
	type result struct {
		c   net.Conn
		err error
	}
	got := make(chan result, 1)
	addr := net.JoinHostPort(host, strconv.Itoa(int(s.c.Port)))
	go func() {
		c, err := s.c.Dialer.DialContext(ctx, "tcp", addr)
		if err == nil && c == nil {
			err = errors.New("egressproxy: the dialer answered no connection")
		}
		got <- result{c, err}
	}()
	select {
	case r := <-got:
		if r.err != nil {
			if r.c != nil {
				r.c.Close()
			}
			return nil, r.err
		}
		if ctx.Err() != nil {
			r.c.Close()
			return nil, ctx.Err()
		}
		return r.c, nil
	case <-ctx.Done():
		go func() {
			if r := <-got; r.c != nil {
				r.c.Close()
			}
		}()
		return nil, ctx.Err()
	}
}

var reasonText = map[int]string{
	400: "Bad Request",
	403: "Forbidden",
	405: "Method Not Allowed",
	408: "Request Timeout",
	431: "Request Header Fields Too Large",
	502: "Bad Gateway",
	503: "Service Unavailable",
}

// refuse logs one refusal line of who and answers code. With hasHost the line
// names host, escaped and cut, and always last: it is the one text that the
// client chose (HostsOnly narrows it). With br, the reader of a handled
// connection, it drains what the client sent, within bounds, so that closing
// does not reset the answer away; the accept loop's answers (busy, full,
// caller) pass none and do not wait, so a client that already sent bytes can
// see a reset in place of the 503.
func (s *Server) refuse(conn net.Conn, br *bufio.Reader, who account, code int, reason, host string, hasHost bool) {
	line := "refused reason=" + reason + who.member()
	if hasHost && reason != "malformed" && reason != "oversized" {
		shown := escapeHost(host)
		if s.c.HostsOnly && !hostForm(host) {
			shown = notAHost
		}
		line += " host=" + shown
	}
	s.refusal(who, line)
	answer := fmt.Sprintf("HTTP/1.1 %d %s\r\nAtaniq-Egress: %s\r\nContent-Length: 0\r\nConnection: close\r\n\r\n",
		code, reasonText[code], s.c.Signature)
	conn.SetWriteDeadline(time.Now().Add(answerTime))
	if _, err := io.WriteString(conn, answer); err != nil || br == nil {
		return
	}
	cw, ok := conn.(interface{ CloseWrite() error })
	if !ok || cw.CloseWrite() != nil {
		return
	}
	conn.SetReadDeadline(time.Now().Add(lingerTime))
	io.CopyN(io.Discard, br, lingerBytes)
}

func (s *Server) log(line string) {
	s.logMu.Lock()
	defer s.logMu.Unlock()
	s.c.Log(line)
}

// refusal writes a refusal line of who, or the line of its tunnel that ended
// before an accepted hello, unless who's lines of this minute are spent, and
// then counts it as held.
func (s *Server) refusal(who account, line string) {
	s.mu.Lock()
	u := s.usageOf(who)
	if u.shown >= s.c.RefusalLinesPerMinute {
		u.held++
		s.mu.Unlock()
		return
	}
	u.shown++
	s.mu.Unlock()
	s.log(line)
}

// minutes ends a refusal-line minute at each tick until ctx ends.
func (s *Server) minutes(ctx context.Context) {
	tick := s.minute
	if tick == nil {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		tick = t.C
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick:
			s.endMinute()
		}
	}
}

// endMinute writes the held count of each account that has one, starts a new
// minute and forgets the accounts without an open connection.
func (s *Server) endMinute() {
	held := map[account]int{}
	s.mu.Lock()
	for who, u := range s.usage {
		if u.held > 0 {
			held[who] = u.held
		}
		u.shown, u.held = 0, 0
		if u.open == 0 {
			delete(s.usage, who)
		}
	}
	s.mu.Unlock()
	for _, who := range slices.SortedFunc(maps.Keys(held), account.compare) {
		s.log(fmt.Sprintf("refused-held count=%d%s", held[who], who.member()))
	}
}

// notAHost stands in a refusal line for a text that is no host.
const notAHost = "(not a host name)"

// hostForm tells whether h is a name as validHost takes it or an address, with
// or without brackets. An address with a zone is none: the parser takes any
// text as the zone.
func hostForm(h string) bool {
	if validHost(h) {
		return true
	}
	if inner, ok := strings.CutPrefix(h, "["); ok {
		if h, ok = strings.CutSuffix(inner, "]"); !ok {
			return false
		}
	}
	a, err := netip.ParseAddr(h)
	return err == nil && a.Zone() == ""
}

// escapeHost writes h in printable ASCII, every other byte, the backslash
// and the equals sign as \xNN, cut to 64 bytes without splitting an escape.
func escapeHost(h string) string {
	const limit = 64
	var b strings.Builder
	for i := 0; i < len(h); i++ {
		c := h[i]
		piece := string(c)
		if c <= 0x20 || c >= 0x7f || c == '\\' || c == '=' {
			piece = fmt.Sprintf(`\x%02x`, c)
		}
		if b.Len()+len(piece) > limit {
			break
		}
		b.WriteString(piece)
	}
	return b.String()
}
