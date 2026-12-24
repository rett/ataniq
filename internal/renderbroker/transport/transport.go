// Package transport is the render broker's provider transport: the real
// implementation of rbstate.Transport (formats.md section 7.1).
//
// It is an in-process HTTPS client pinned to exact host names. A request
// goes out only to a host in both the environment allowlist and the pack's
// hosts for its step: service.hosts for submit and poll, download_hosts for
// a fetch. The envelope's own host lists are applied by the core before it
// builds the request (admission checks the stored origin against
// hosts.submit and hosts.poll, and a fetch address against hosts.download
// and the pack's download_hosts); a Request carries no envelope, so this
// package cannot intersect with them again.
//
// Names are resolved only through the systemd-resolved Varlink socket
// (resolve.go), never through Go's resolver or a resolver listening on a
// local IP address. At dial time every destination that is not global
// unicast, and every address of the host's own interfaces, is refused
// (address.go). Without resolved the transport fails closed. The connection
// goes to the resolved address, while TLS server name indication and
// certificate verification stay on the host name.
//
// The client follows no redirect (a 3xx comes back as it is, and the core
// judges it REDIRECT_REFUSED), keeps no cookie jar, ignores the proxy
// environment, retries nothing and reuses no connection. Every request is
// bounded by the broker's absolute deadline. The key header goes on submit
// and poll only, never on a fetch.
// Polls of one job are paced (pace.go).
//
// PinnedDialer (pinned.go) is the pinned dial on its own: the resolve,
// address checks and dial above for a fixed list of exact host names on port
// 443. It holds no key, ignores the proxy environment and takes its bound
// from the caller's context. It is the dial of both the broker (the
// Transport dials through the same code) and the egress proxy (ataniq-render
// egress, a later task).
package transport

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbstate"
)

// Errors the transport answers before or instead of an answer. Each is
// returned before any byte of the request is written to the network (a
// refusal at the dial comes before the connection exists), and each wraps
// rbstate.ErrNotSent, so the core knows that nothing was sent; the missing
// key wraps rbstate.ErrNoKey, which the core refuses as CREDENTIAL_POLICY
// and releases. Any other error the transport answers (a TLS failure, a
// connection lost, a timeout) is possibly sent, which keeps the reservation.
var (
	// ErrRequestRefused: the request is not one the transport sends (an
	// unknown step, a wrong method, an address that is not a plain https
	// URL, or a credential asked for on a fetch).
	ErrRequestRefused = notSent("transport: request refused", rbstate.ErrNotSent)
	// ErrHostNotPinned: the request's host is not pinned for its step.
	ErrHostNotPinned = notSent("transport: host not pinned", rbstate.ErrTransportRefused)
	// ErrNoCredential: no owner-entered key is on file under the label.
	ErrNoCredential = notSent("transport: no owner-entered credential under the key label", rbstate.ErrNoKey)
	// ErrResolver: the name could not be resolved through systemd-resolved.
	ErrResolver = notSent("transport: name resolution through systemd-resolved failed", rbstate.ErrTransportRefused)
	// ErrAddressRefused: a destination address is not global unicast.
	ErrAddressRefused = notSent("transport: destination address refused", rbstate.ErrTransportRefused)
	// ErrOwnAddress: a destination address belongs to this host.
	ErrOwnAddress = notSent("transport: destination address belongs to this host", rbstate.ErrTransportRefused)
)

// notSentError is a refusal before any byte of the request was written: its
// own message, and the core's error it stands for (rbstate.ErrNotSent or
// rbstate.ErrNoKey) underneath.
type notSentError struct {
	msg   string
	under error
}

func notSent(msg string, under error) error { return &notSentError{msg, under} }

func (e *notSentError) Error() string { return e.msg }
func (e *notSentError) Unwrap() error { return e.under }

// Credentials holds the keys the owner entered.
type Credentials interface {
	// Entered tells whether any owner-entered credential exists.
	Entered() bool
	// Key answers the owner-entered key on file under label.
	Key(label string) (string, bool)
}

// Options configures the real transport.
type Options struct {
	// Allow is the environment allowlist: exact host names.
	Allow []string
	// Hosts are the pack's service.hosts, for submit and poll.
	Hosts []string
	// DownloadHosts are the pack's service.download_hosts, for a fetch.
	DownloadHosts []string
	// Credentials answers the key header's value.
	Credentials Credentials
	// PollInterval is the least time between two polls of one job; zero
	// takes DefaultPollInterval. generator-rules/1 declares no poll
	// interval, so it comes from the configuration, not the pack.
	PollInterval time.Duration
}

// DefaultPollInterval is the poll interval when Options names none.
const DefaultPollInterval = time.Second

// PackHosts answers the hosts and download hosts of the packs, each in the
// order first seen, for Options.Hosts and Options.DownloadHosts.
func PackHosts(packs ...*rbstate.Pack) (hosts, download []string) {
	for _, p := range packs {
		for _, h := range p.Hosts {
			if !slices.Contains(hosts, h) {
				hosts = append(hosts, h)
			}
		}
		for _, h := range p.DownloadHosts {
			if !slices.Contains(download, h) {
				download = append(download, h)
			}
		}
	}
	return hosts, download
}

// Select answers the transport the broker sends through: the real client
// only when an owner-entered credential exists, and fake otherwise.
func Select(fake rbstate.Transport, o Options) (rbstate.Transport, error) {
	if o.Credentials == nil || !o.Credentials.Entered() {
		return fake, nil
	}
	t, err := New(o)
	if err != nil {
		return nil, err
	}
	return t, nil
}

var _ rbstate.KeyHolder = (*Transport)(nil)

// Transport is the real provider transport.
type Transport struct {
	api, download []string
	creds         Credentials
	lookupSlot    chan struct{} // at most one uncancellable store read in progress
	httpTransport http.RoundTripper
	h             hooks

	pacing   sync.Mutex
	interval time.Duration
	polled   map[string]time.Time
}

// hooks are what the tests replace: the resolver socket, the address
// predicates, the port dialled, the trusted roots and the clock.
type hooks struct {
	resolverSocket string
	global         func(netip.Addr) bool
	ownAddrs       func() ([]netip.Addr, error)
	port           uint16
	roots          *x509.CertPool
	now            func() time.Time
	sleep          func(context.Context, time.Duration) error
}

func defaultHooks() hooks {
	return hooks{resolverSocket: ResolvedSocket, global: globalUnicast, ownAddrs: interfaceAddrs, port: 443,
		now: time.Now, sleep: sleepContext}
}

// New makes the real transport.
func New(o Options) (*Transport, error) { return newTransport(o, defaultHooks()) }

func newTransport(o Options, h hooks) (*Transport, error) {
	if o.Credentials == nil {
		return nil, errors.New("transport: no credentials")
	}
	if o.PollInterval < 0 {
		return nil, errors.New("transport: negative poll interval")
	}
	for _, list := range [][]string{o.Allow, o.Hosts, o.DownloadHosts} {
		for _, host := range list {
			if !rbjson.ValidHostname(host) {
				return nil, fmt.Errorf("transport: %q is not an exact host name", host)
			}
		}
	}
	t := &Transport{api: intersect(o.Allow, o.Hosts), download: intersect(o.Allow, o.DownloadHosts),
		creds: o.Credentials, lookupSlot: make(chan struct{}, 1), h: h, interval: o.PollInterval, polled: map[string]time.Time{}}
	if len(t.api) == 0 {
		return nil, errors.New("transport: no host is both allowed and the pack's")
	}
	if t.interval == 0 {
		t.interval = DefaultPollInterval
	}
	t.httpTransport = &http.Transport{
		Proxy:                  nil,
		DialContext:            t.dial,
		TLSClientConfig:        &tls.Config{RootCAs: h.roots, MinVersion: tls.VersionTLS12},
		DisableKeepAlives:      true,
		DisableCompression:     true,
		MaxResponseHeaderBytes: 64 << 10,
	}
	return t, nil
}

func intersect(a, b []string) []string {
	var out []string
	for _, s := range a {
		if slices.Contains(b, s) && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// Send sends one request and answers the provider's response: its status,
// its body up to MaxBytes+1 bytes and, from its Content-Type, its media type.
func (t *Transport) Send(r rbstate.Request) (rbstate.Response, error) {
	if !time.Now().Before(r.Deadline) {
		return rbstate.Response{}, rbstate.ErrWallClockBeforeDial
	}
	ctx, cancel := context.WithDeadline(context.Background(), r.Deadline)
	defer cancel()
	resp, err := t.request(ctx, r)
	late := !time.Now().Before(r.Deadline)
	if err != nil {
		if late && !errors.Is(err, rbstate.ErrWallClockBeforeDial) {
			return rbstate.Response{}, rbstate.ErrConnectionLost
		}
		return rbstate.Response{}, err
	}
	defer resp.Body.Close()
	if late {
		return rbstate.Response{}, rbstate.ErrConnectionLost
	}
	result := rbstate.Response{Status: resp.StatusCode, MediaTypeChecked: true,
		MediaType: responseMediaType(resp.Header.Values("Content-Type"))}
	if resp.StatusCode != 200 && !(r.Op == "submit" && resp.StatusCode >= 400 && resp.StatusCode < 500) {
		return result, nil
	}
	if r.Op == "fetch" && (result.MediaType == "" || r.MediaTypes != nil && !slices.Contains(r.MediaTypes, result.MediaType)) {
		return result, nil
	}
	result.Body, err = readBody(resp.Body, r.MaxBytes, r.Deadline)
	if err != nil {
		if r.Op != "fetch" {
			return rbstate.Response{}, rbstate.ErrConnectionLost
		}
		result.Body = nil
		return result, rbstate.ErrConnectionLost
	}
	if r.Op != "fetch" && int64(len(result.Body)) > r.MaxBytes {
		// An incomplete JSON document cannot supply provider evidence.
		result.Body = nil
	}
	return result, err
}

// The deciding read is EOF, an error or the overflow byte. Local cleanup
// (including Close) occurs after the exchange has its outcome.
func readBody(body io.Reader, maxBytes int64, deadline time.Time) ([]byte, error) {
	reader := timedReader{body, deadline}
	data, err := io.ReadAll(io.LimitReader(reader, max(maxBytes, 0)+1))
	if errors.Is(err, rbstate.ErrWallClock) {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		// A timely overflow byte decides even when Read also reports an error.
		return data, nil
	}
	return data, err
}

type timedReader struct {
	body     io.Reader
	deadline time.Time
}

func (r timedReader) Read(p []byte) (int, error) {
	if !time.Now().Before(r.deadline) {
		return 0, rbstate.ErrWallClock
	}
	n, err := r.body.Read(p)
	if !time.Now().Before(r.deadline) {
		return 0, rbstate.ErrWallClock
	}
	if err != nil && err != io.EOF {
		return n, fmt.Errorf("%w: %v", rbstate.ErrConnectionLost, err)
	}
	return n, err
}

func (t *Transport) request(ctx context.Context, r rbstate.Request) (*http.Response, error) {
	if err := t.check(r); err != nil {
		return nil, err
	}
	header := http.Header{}
	if r.AuthHeader != nil {
		key, err := t.requestKey(ctx, r.KeyLabel)
		if err != nil {
			return nil, err
		}
		header.Set(*r.AuthHeader, key)
	}
	if r.ContentType != nil {
		header.Set("Content-Type", *r.ContentType)
	}
	if r.Op == "poll" {
		deadline, _ := ctx.Deadline()
		if err := t.pace(ctx, r.URL, time.Until(deadline)); err != nil {
			return nil, err
		}
	}
	var body io.Reader
	if r.Body != nil {
		body = bytes.NewReader(r.Body)
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, r.URL, body)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRequestRefused, err)
	}
	req.Header = header
	// One exchange. http.Client would parse a redirect's Location even
	// when configured to refuse redirects, losing a malformed 3xx.
	if ctx.Err() != nil {
		return nil, rbstate.ErrWallClockBeforeDial
	}
	return t.httpTransport.RoundTrip(req)
}

// requestKey bounds the wait for a store whose Key method cannot be
// cancelled. A slow read keeps the slot until it finishes. Later requests
// can time out waiting for that slot without starting more blocked reads.
func (t *Transport) requestKey(ctx context.Context, label string) (string, error) {
	if label == "" {
		return "", ErrNoCredential
	}
	select {
	case t.lookupSlot <- struct{}{}:
	case <-ctx.Done():
		return "", rbstate.ErrWallClockBeforeDial
	}
	type result struct {
		key string
		ok  bool
	}
	done := make(chan result, 1)
	go func() {
		defer func() { <-t.lookupSlot }()
		if ctx.Err() == nil {
			key, ok := t.creds.Key(label)
			done <- result{key, ok}
		}
	}()
	select {
	case r := <-done:
		if !r.ok {
			return "", ErrNoCredential
		}
		return r.key, nil
	case <-ctx.Done():
		return "", rbstate.ErrWallClockBeforeDial
	}
}

// checker is Credentials that can tell whether the key under a label would
// be used without handing the key out (the credentials store).
type checker interface {
	Check(label string) error
}

// HoldsKey tells whether an owner-entered key is on file under label. The
// core asks at admission and in the send-time recheck (rbstate.KeyHolder),
// and refuses CREDENTIAL_POLICY without one.
func (t *Transport) HoldsKey(label string) bool {
	if label == "" {
		return false
	}
	if c, ok := t.creds.(checker); ok {
		return c.Check(label) == nil
	}
	_, ok := t.creds.Key(label)
	return ok
}

// check refuses a request the transport does not send: an unknown step or
// method, a credential on a fetch, and an address that is not a plain https
// URL on the default port whose host is pinned for the step.
func (t *Transport) check(r rbstate.Request) error {
	pinned := t.api
	switch {
	case r.Op == "submit" && r.Method == http.MethodPost:
	case r.Op == "poll" && r.Method == http.MethodGet:
	case r.Op == "fetch" && r.Method == http.MethodGet:
		if r.AuthHeader != nil {
			return fmt.Errorf("%w: a fetch carries no credential", ErrRequestRefused)
		}
		pinned = t.download
	default:
		return fmt.Errorf("%w: %s %s", ErrRequestRefused, r.Op, r.Method)
	}
	for i := 0; i < len(r.URL); i++ {
		if r.URL[i] <= ' ' || r.URL[i] > '~' {
			return fmt.Errorf("%w: address holds a control or non-ASCII byte", ErrRequestRefused)
		}
	}
	u, err := url.Parse(r.URL)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.Port() != "" ||
		!strings.HasPrefix(r.URL, "https://"+u.Host) {
		return fmt.Errorf("%w: not a plain https address", ErrRequestRefused)
	}
	if !slices.Contains(pinned, u.Host) {
		return fmt.Errorf("%w: %s for %s", ErrHostNotPinned, u.Host, r.Op)
	}
	return nil
}

// pinned tells whether host is pinned for any step.
func (t *Transport) pinned(host string) bool {
	return slices.Contains(t.api, host) || slices.Contains(t.download, host)
}

// dial connects to a pinned host through dialPinned, on t.h as it is at the
// moment of the call.
func (t *Transport) dial(ctx context.Context, network, address string) (net.Conn, error) {
	return dialPinned(ctx, &t.h, t.pinned, network, address)
}

// dialPinned connects to a listed host: it refuses an address whose port is
// not 443 or whose host is not listed before any resolve, resolves the name
// through resolved, refuses the whole name if any of its addresses is
// refused, and dials the addresses in order with the dial-time check. It has
// no bound of its own: ctx bounds it. It is the one dial of the Transport and
// the PinnedDialer.
func dialPinned(ctx context.Context, h *hooks, listed func(string) bool, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "443" || !listed(host) {
		return nil, fmt.Errorf("%w: %s", ErrHostNotPinned, address)
	}
	addrs, err := resolve(ctx, h.resolverSocket, host)
	if err != nil {
		return nil, err
	}
	for _, a := range addrs {
		if err := h.destination(a); err != nil {
			return nil, err
		}
	}
	d := net.Dialer{Control: h.control}
	return dialAddresses(ctx, addrs, h.port, d.DialContext)
}

func dialAddresses(ctx context.Context, addrs []netip.Addr, port uint16, dial func(context.Context, string, string) (net.Conn, error)) (net.Conn, error) {
	var last error
	for _, a := range addrs {
		conn, err := dial(ctx, "tcp", netip.AddrPortFrom(a, port).String())
		if err == nil {
			return conn, nil
		}
		if errors.Is(err, rbstate.ErrTransportRefused) {
			// A later hook refusal cannot prove that an earlier dial stayed local.
			if last != nil {
				return nil, last
			}
			return nil, err
		}
		last = err
		if ctx.Err() != nil {
			break
		}
	}
	return nil, last
}

func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
