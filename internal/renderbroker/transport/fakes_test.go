package transport

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/renderbroker/rbstate"
)

// The tests run the real client against an httptest TLS server on
// loopback, whose certificate names example.com and *.example.com. Names
// resolve through a fake systemd-resolved: a Varlink server on a temporary
// socket. Nothing reaches the network or the host's resolved socket.

const (
	apiHost   = "api.example.com"
	dlHost    = "dl.example.com"
	wrongCert = "api.test.invalid" // pinned and resolved, but not in the certificate
	notPinned = "evil.example.com"
	notAllow  = "pack-only.example.com" // a pack host the environment does not allow
	key       = "owner-entered-key"
)

// keys are owner-entered credentials by label.
type keys map[string]string

func (k keys) Entered() bool { return len(k) > 0 }

func (k keys) Key(label string) (string, bool) {
	v, ok := k[label]
	return v, ok
}

// fakeResolved is a Varlink server that answers ResolveHostname from a table.
type fakeResolved struct {
	path string

	mu      sync.Mutex
	answers map[string]string // name: the reply's JSON, without its NUL
	raw     []string          // every message received, without its NUL
	names   []string          // every name asked
	silent  bool              // accept and never answer
}

func newFakeResolved(t *testing.T) *fakeResolved {
	t.Helper()
	dir, err := os.MkdirTemp("", "rbt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	f := &fakeResolved{path: filepath.Join(dir, "resolve.sock"), answers: map[string]string{}}
	ln, err := net.Listen("unix", f.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	return f
}

func (f *fakeResolved) serve(c net.Conn) {
	defer c.Close()
	msg, err := bufio.NewReader(c).ReadBytes(0)
	if err != nil {
		return
	}
	msg = msg[:len(msg)-1]
	var call struct {
		Method     string `json:"method"`
		Parameters struct {
			Name string `json:"name"`
		} `json:"parameters"`
	}
	_ = json.Unmarshal(msg, &call)
	f.mu.Lock()
	f.raw = append(f.raw, string(msg))
	f.names = append(f.names, call.Parameters.Name)
	reply, ok := f.answers[call.Parameters.Name]
	silent := f.silent
	f.mu.Unlock()
	if silent {
		io.Copy(io.Discard, c)
		return
	}
	switch {
	case call.Method != "io.systemd.Resolve.ResolveHostname":
		reply = `{"error":"org.varlink.service.MethodNotFound","parameters":{}}`
	case !ok:
		reply = `{"error":"io.systemd.Resolve.NoSuchResourceRecord","parameters":{}}`
	}
	c.Write(append([]byte(reply), 0))
}

func (f *fakeResolved) set(name, reply string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answers[name] = reply
}

func (f *fakeResolved) asked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.names...)
}

// addresses is a ResolveHostname reply with the addresses as resolved
// writes them: a family and an array of byte values.
func addresses(addrs ...string) string {
	var list []string
	for _, s := range addrs {
		a := netip.MustParseAddr(s)
		family := afInet6
		if a.Is4() {
			family = afInet
		}
		raw, _ := json.Marshal(func() []int {
			var out []int
			for _, b := range a.AsSlice() {
				out = append(out, int(b))
			}
			return out
		}())
		list = append(list, fmt.Sprintf(`{"ifindex":2,"family":%d,"address":%s}`, family, raw))
	}
	return `{"parameters":{"addresses":[` + strings.Join(list, ",") + `],"name":"x","flags":1}}`
}

// seen is one request the provider received.
type seen struct {
	Method, Host, URI string
	Header            http.Header
	Body              string
}

// provider is the httptest TLS server standing in for the provider.
type provider struct {
	srv *httptest.Server

	mu       sync.Mutex
	conns    int
	sni      []string
	requests []seen
}

func newProvider(t *testing.T, h http.HandlerFunc) *provider {
	t.Helper()
	p := &provider{}
	p.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		p.mu.Lock()
		p.requests = append(p.requests, seen{Method: r.Method, Host: r.Host, URI: r.RequestURI,
			Header: r.Header.Clone(), Body: string(body)})
		p.mu.Unlock()
		h(w, r)
	}))
	p.srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	p.srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			p.mu.Lock()
			p.conns++
			p.mu.Unlock()
		}
	}
	p.srv.TLS = &tls.Config{GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		p.mu.Lock()
		p.sni = append(p.sni, hello.ServerName)
		p.mu.Unlock()
		return nil, nil
	}}
	p.srv.StartTLS()
	t.Cleanup(p.srv.Close)
	return p
}

func (p *provider) seen() []seen {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]seen(nil), p.requests...)
}

func (p *provider) connections() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.conns
}

// fakeClock is the pacing clock: a sleep moves it on at once.
type fakeClock struct {
	mu    sync.Mutex
	at    time.Time
	slept []time.Duration
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *fakeClock) sleep(_ context.Context, d time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if d > 0 {
		c.slept = append(c.slept, d)
		c.at = c.at.Add(d)
	}
	return nil
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(d)
}

func (c *fakeClock) sleeps() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]time.Duration(nil), c.slept...)
}

// rig is a transport wired to a provider and a fake resolved.
type rig struct {
	t        *Transport
	p        *provider
	resolved *fakeResolved
	clock    *fakeClock
}

// newRig makes the transport against p. The test hooks accept the loopback
// server as a destination unless edit puts the real predicate back.
func newRig(t *testing.T, p *provider, edit func(*Options, *hooks)) *rig {
	t.Helper()
	r := &rig{p: p, resolved: newFakeResolved(t), clock: &fakeClock{at: time.Unix(1_800_000_000, 0)}}
	for _, name := range []string{apiHost, dlHost, wrongCert, notPinned, notAllow} {
		r.resolved.set(name, addresses("127.0.0.1"))
	}
	pool := x509.NewCertPool()
	pool.AddCert(p.srv.Certificate())
	o := Options{
		Allow:         []string{apiHost, dlHost, wrongCert},
		Hosts:         []string{apiHost, wrongCert, notAllow},
		DownloadHosts: []string{dlHost},
		Credentials:   keys{"bfl": key},
		PollInterval:  2 * time.Second,
	}
	h := hooks{
		resolverSocket: r.resolved.path,
		global:         func(netip.Addr) bool { return true },
		ownAddrs:       func() ([]netip.Addr, error) { return nil, nil },
		port:           uint16(p.srv.Listener.Addr().(*net.TCPAddr).Port),
		roots:          pool,
		now:            r.clock.now,
		sleep:          r.clock.sleep,
	}
	if edit != nil {
		edit(&o, &h)
	}
	tr, err := newTransport(o, h)
	if err != nil {
		t.Fatal(err)
	}
	r.t = tr
	return r
}

func ptr[T any](v T) *T { return &v }

func submitTo(url string) rbstate.Request {
	return rbstate.Request{Op: "submit", Method: "POST", URL: url, AuthHeader: ptr("x-key"), KeyLabel: "bfl",
		ContentType: ptr("application/json"), Body: []byte(`{"prompt":"a lighthouse"}`),
		Deadline: time.Now().Add(10 * time.Second), MaxBytes: 1 << 20}
}

func pollOf(job string) rbstate.Request {
	return rbstate.Request{Op: "poll", Method: "GET", URL: "https://" + apiHost + "/v1/get_result?id=" + job,
		AuthHeader: ptr("x-key"), KeyLabel: "bfl", Deadline: time.Now().Add(10 * time.Second), MaxBytes: 1 << 20}
}

func fetchOf(url string) rbstate.Request {
	return rbstate.Request{Op: "fetch", Method: "GET", URL: url, Deadline: time.Now().Add(10 * time.Second), MaxBytes: 1 << 20}
}

// ok answers every request with a small JSON body.
func ok(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	io.WriteString(w, `{"id":"job-1","status":"Pending"}`)
}
