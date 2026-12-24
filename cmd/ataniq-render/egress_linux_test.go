package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/egressproxy"
	"ataniq/internal/hostlayout"
	"ataniq/internal/leadsandbox/sandboxnet"
	"ataniq/internal/renderbroker/transport"
)

// The egress tests use the fake host of main_linux_test.go, an egress
// environment of their own and, to serve, a listener on 127.0.0.1 with a
// fake dialer to a second test listener. Nothing reaches a resolver, the
// network outside the process or systemd.

const egressListed = "api.example.test"

// egressHost is a fake host whose image passes the activation check and
// whose render accounts are 101, 102 and 103 and whose egress account, the
// only one the proxy runs as, is 200; the egress proxy runs as euid.
func egressHost(l hostlayout.Layout, euid int) *fakeHost {
	return &fakeHost{selfImage: "broker", euid: euid, users: map[string]uint32{
		l.RenderUser: 101, l.RenderWitnessUser: 102, l.RenderAnchorRelayUser: 103, l.RenderEgressUser: 200}}
}

// fakeEgressEnv is an egress environment with set variables and one
// listener. Its calls are counted, and with untouchable each one fails
// the test.
type fakeEgressEnv struct {
	t           *testing.T
	vars        map[string]string
	pid         int
	ln          net.Listener
	untouchable bool
	reads       atomic.Int32
	taken       atomic.Int32
}

func (e *fakeEgressEnv) LookupEnv(key string) (string, bool) {
	e.reads.Add(1)
	if e.untouchable {
		e.t.Errorf("the environment was read (%s)", key)
	}
	v, ok := e.vars[key]
	return v, ok
}

func (e *fakeEgressEnv) Getpid() int { return e.pid }

func (e *fakeEgressEnv) Listener(fd int) (net.Listener, error) {
	e.taken.Add(1)
	if e.untouchable || fd != 3 {
		e.t.Errorf("descriptor %d was taken", fd)
	}
	if e.ln == nil {
		return nil, errors.New("no descriptor 3")
	}
	return e.ln, nil
}

func activationVars(pid int) map[string]string {
	return map[string]string{"LISTEN_PID": strconv.Itoa(pid), "LISTEN_FDS": "1", "LISTEN_FDNAMES": egressFDName}
}

// unusedConfig fails the test when the configuration is read.
func unusedConfig(t *testing.T) func() (egressSetup, error) {
	return func() (egressSetup, error) {
		t.Error("the configuration was read")
		return egressSetup{}, errors.New("unused")
	}
}

func runEgress(t *testing.T, ctx context.Context, h host, l hostlayout.Layout, o egressOptions) (int, string) {
	t.Helper()
	var diag bytes.Buffer
	code := run(ctx, []string{"egress"}, &diag, h, l, options{egress: o})
	return code, diag.String()
}

func TestEgressRefusesRoot(t *testing.T) {
	l := hostlayout.Current()
	env := &fakeEgressEnv{t: t, untouchable: true}
	code, diag := runEgress(t, t.Context(), egressHost(l, 0), l, egressOptions{config: unusedConfig(t), env: env})
	if code != 1 || diag != "ataniq-render: refused: the egress proxy does not run as root\n" {
		t.Fatalf("exit %d: %q", code, diag)
	}
	// The activation check comes first.
	h := egressHost(l, 0)
	h.selfImage = "witness"
	code, diag = runEgress(t, t.Context(), h, l, egressOptions{config: unusedConfig(t), env: env})
	if code != 1 || diag != "activation: hash mismatch\nataniq-render: refused: activation-render-hash\n" {
		t.Fatalf("exit %d: %q", code, diag)
	}
}

func TestEgressRefusesRenderAccounts(t *testing.T) {
	l := hostlayout.Current()
	env := &fakeEgressEnv{t: t, untouchable: true}
	for uid, name := range map[int]string{101: l.RenderUser, 102: l.RenderWitnessUser, 103: l.RenderAnchorRelayUser} {
		code, diag := runEgress(t, t.Context(), egressHost(l, uid), l, egressOptions{config: unusedConfig(t), env: env})
		if code != 1 || diag != "ataniq-render: refused: the egress proxy does not run as "+name+"\n" {
			t.Fatalf("uid %d: exit %d: %q", uid, code, diag)
		}
	}
	for _, missing := range []string{l.RenderUser, l.RenderWitnessUser, l.RenderAnchorRelayUser} {
		h := egressHost(l, 200)
		delete(h.users, missing)
		code, diag := runEgress(t, t.Context(), h, l, egressOptions{config: unusedConfig(t), env: env})
		if code != 1 || !strings.HasPrefix(diag, "ataniq-render: refused: the account \""+missing+"\"") {
			t.Fatalf("without %s: exit %d: %q", missing, code, diag)
		}
	}
}

func TestEgressRefusesOtherAccounts(t *testing.T) {
	l := hostlayout.Current()
	env := &fakeEgressEnv{t: t, untouchable: true}
	code, diag := runEgress(t, t.Context(), egressHost(l, 300), l, egressOptions{config: unusedConfig(t), env: env})
	if code != 1 || diag != "ataniq-render: refused: the egress proxy runs only as "+l.RenderEgressUser+"\n" {
		t.Fatalf("uid 300: exit %d: %q", code, diag)
	}
	h := egressHost(l, 200)
	delete(h.users, l.RenderEgressUser)
	code, diag = runEgress(t, t.Context(), h, l, egressOptions{config: unusedConfig(t), env: env})
	if code != 1 || !strings.HasPrefix(diag, "ataniq-render: refused: the account \""+l.RenderEgressUser+"\"") {
		t.Fatalf("without %s: exit %d: %q", l.RenderEgressUser, code, diag)
	}
	// The proxy's own account passes the check: its configuration is read.
	reads := 0
	config := func() (egressSetup, error) { reads++; return egressSetup{}, errors.New("read") }
	code, diag = runEgress(t, t.Context(), egressHost(l, 200), l, egressOptions{config: config, env: env})
	if code != 1 || reads != 1 || diag != "ataniq-render: refused: the egress configuration: read\n" {
		t.Fatalf("uid 200: exit %d, %d reads: %q", code, reads, diag)
	}
}

// fakeEgressPolicy is a network policy of the test's own, with hosts under
// .test.
type fakeEgressPolicy struct {
	name         string
	proxy, ready bool
	hosts        []string
	addr         netip.AddrPort
	signature    string
}

func (p fakeEgressPolicy) Name() sandboxnet.PolicyName   { return sandboxnet.PolicyName(p.name) }
func (p fakeEgressPolicy) HasProxy() bool                { return p.proxy }
func (p fakeEgressPolicy) Ready() bool                   { return p.ready }
func (p fakeEgressPolicy) TunnelHosts() []string         { return slices.Clone(p.hosts) }
func (p fakeEgressPolicy) ProxyHostAddr() netip.AddrPort { return p.addr }
func (p fakeEgressPolicy) EgressSignature() string       { return p.signature }

// The fake policies: one without a proxy (ready, as such a policy is), one
// with a proxy that is not ready and one that is.
func fakeWithoutProxy() fakeEgressPolicy {
	return fakeEgressPolicy{name: "fake-local/1", ready: true}
}

func fakeUnready() fakeEgressPolicy {
	p := fakeReady()
	p.ready = false
	return p
}

func fakeReady() fakeEgressPolicy {
	return fakeEgressPolicy{name: "fake-proxy/1", proxy: true, ready: true,
		hosts:     []string{"api.provider-a.test", "login.provider-b.test"},
		addr:      netip.MustParseAddrPort("127.0.0.1:4430"),
		signature: "fake-proxy/1 tunnels=0123456789abcdef"}
}

// wireDialer is a dialer the tests compare by identity; it never dials.
type wireDialer struct{ id int }

func (*wireDialer) DialContext(context.Context, string, string) (net.Conn, error) {
	return nil, errors.New("the wire tests do not dial")
}

// dialRecorder is a dial function that records the host lists it is asked
// for and answers d or err.
type dialRecorder struct {
	d     egressproxy.Dialer
	err   error
	calls [][]string
}

func (r *dialRecorder) dial(hosts []string) (egressproxy.Dialer, error) {
	r.calls = append(r.calls, hosts)
	if r.err != nil {
		return nil, r.err
	}
	return r.d, nil
}

func TestEgressWireRefusesPolicyWithoutProxy(t *testing.T) {
	rec := &dialRecorder{d: &wireDialer{}}
	for _, p := range []fakeEgressPolicy{fakeWithoutProxy(), {name: "fake-local/2"}} {
		_, err := egressSetupOf(p, rec.dial)
		if want := "refused: the managed network policy " + p.name + " has no egress proxy"; err == nil || err.Error() != want {
			t.Fatalf("%s: %v, want %q", p.name, err, want)
		}
	}
	if len(rec.calls) != 0 {
		t.Fatalf("a policy without a proxy asked for a dialer: %q", rec.calls)
	}
}

func TestEgressWireRefusesUnreadyPolicy(t *testing.T) {
	rec := &dialRecorder{d: &wireDialer{}}
	_, err := egressSetupOf(fakeUnready(), rec.dial)
	if want := "refused: the managed network policy fake-proxy/1 is not ready"; err == nil || err.Error() != want {
		t.Fatalf("%v, want %q", err, want)
	}
	if len(rec.calls) != 0 {
		t.Fatalf("a policy that is not ready asked for a dialer: %q", rec.calls)
	}
}

func TestEgressWireTakesEveryValueFromThePolicy(t *testing.T) {
	p := fakeReady()
	d := &wireDialer{}
	rec := &dialRecorder{d: d}
	setup, err := egressSetupOf(p, rec.dial)
	if err != nil {
		t.Fatal(err)
	}
	c := setup.Config
	if !slices.Equal(c.Hosts, p.hosts) || c.Port != 443 || c.Signature != p.signature || c.DialTime != sandboxnet.ProxyDialTimeout {
		t.Fatalf("config %+v, want the policy's hosts %q, port 443, signature %q and dial time %v", c, p.hosts, p.signature, sandboxnet.ProxyDialTimeout)
	}
	if setup.Listen != p.addr {
		t.Fatalf("listen %v, want %v", setup.Listen, p.addr)
	}
	if c.Dialer != egressproxy.Dialer(d) || c.Log != nil {
		t.Fatalf("dialer %v, log set %v", c.Dialer, c.Log != nil)
	}
	if len(rec.calls) != 1 || !slices.Equal(rec.calls[0], p.hosts) {
		t.Fatalf("the dial function was asked for %q, want once %q", rec.calls, p.hosts)
	}
	// The dial function's list is its own.
	rec.calls[0][0] = "changed.test"
	if !slices.Equal(setup.Config.Hosts, p.hosts) {
		t.Fatalf("the dial function's list is the configuration's: %q", setup.Config.Hosts)
	}
	// A dial function's failure is a refusal that names it.
	_, err = egressSetupOf(p, (&dialRecorder{err: errors.New("no such dialer")}).dial)
	if want := "refused: the egress dialer of the managed network policy fake-proxy/1: no such dialer"; err == nil || err.Error() != want {
		t.Fatalf("%v, want %q", err, want)
	}
}

// sameSetup fails the test unless two setups and their errors are equal.
func sameSetup(t *testing.T, got egressSetup, gotErr error, want egressSetup, wantErr error) {
	t.Helper()
	if (gotErr == nil) != (wantErr == nil) || gotErr != nil && gotErr.Error() != wantErr.Error() {
		t.Fatalf("error %v, want %v", gotErr, wantErr)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("setup %+v, want %+v", got, want)
	}
}

func TestEgressWireReadsTheManagedPolicy(t *testing.T) {
	p, err := sandboxnet.LookupPolicy(sandboxnet.ManagedPolicy)
	if err != nil {
		t.Fatal(err)
	}
	d := &wireDialer{}
	gotRec, wantRec := &dialRecorder{d: d}, &dialRecorder{d: d}
	got, gotErr := managedEgressWith(gotRec.dial)
	want, wantErr := egressSetupOf(p, wantRec.dial)
	sameSetup(t, got, gotErr, want, wantErr)
	if !reflect.DeepEqual(gotRec.calls, wantRec.calls) {
		t.Fatalf("the dial function was asked for %q, want %q", gotRec.calls, wantRec.calls)
	}
}

func TestEgressWirePinnedDial(t *testing.T) {
	hosts := []string{"api.provider-a.test", "login.provider-b.test"}
	d, err := pinnedDial(hosts)
	if err != nil {
		t.Fatal(err)
	}
	pd, ok := d.(*transport.PinnedDialer)
	if !ok {
		t.Fatalf("the dialer is a %T, want a *transport.PinnedDialer", d)
	}
	if !slices.Equal(pd.Hosts(), hosts) {
		t.Fatalf("pinned to %q, want %q", pd.Hosts(), hosts)
	}
	for _, bad := range [][]string{nil, {}, {"api.provider-a.test", "Not A Host"}, {"192.0.2.1"}} {
		if d, err := pinnedDial(bad); err == nil || d != nil {
			t.Fatalf("%q: %v, %v; want an error and no dialer", bad, d, err)
		}
	}
}

// readyPolicy is a real policy that claims to be ready, so that its list
// goes through the whole setup whatever its readiness.
type readyPolicy struct{ sandboxnet.Policy }

func (readyPolicy) Ready() bool { return true }

func TestEgressWireAcceptsThePolicysHosts(t *testing.T) {
	p, err := sandboxnet.LookupPolicy(sandboxnet.PolicyProviderOnly)
	if err != nil {
		t.Fatal(err)
	}
	hosts := p.TunnelHosts()
	if len(hosts) == 0 {
		t.Fatal("the policy lists no host")
	}
	log := func(string) {}
	if _, err := egressproxy.New(egressproxy.Config{Hosts: hosts, Port: 443, Signature: p.EgressSignature(),
		Dialer: &wireDialer{}, Log: log, DialTime: sandboxnet.ProxyDialTimeout}); err != nil {
		t.Fatalf("the proxy refuses the policy's list: %v", err)
	}
	if _, err := transport.NewPinnedDialer(hosts); err != nil {
		t.Fatalf("the pinned dialer refuses the policy's list: %v", err)
	}
	// The whole setup, with the real pinned dial.
	setup, err := egressSetupOf(readyPolicy{p}, pinnedDial)
	if err != nil {
		t.Fatal(err)
	}
	if !setup.Listen.Addr().Is4() || setup.Listen.Port() == 0 {
		t.Fatalf("the policy's listen address %v is not an IPv4 address and port", setup.Listen)
	}
	setup.Config.Log = log
	if _, err := egressproxy.New(setup.Config); err != nil {
		t.Fatalf("the proxy refuses the policy's setup: %v", err)
	}
}

func TestEgressWireRefusesBeforeTheDescriptor(t *testing.T) {
	l := hostlayout.Current()
	for _, tc := range []struct {
		p    fakeEgressPolicy
		want string
	}{
		{fakeWithoutProxy(), "refused: the managed network policy fake-local/1 has no egress proxy"},
		{fakeUnready(), "refused: the managed network policy fake-proxy/1 is not ready"},
	} {
		env := &fakeEgressEnv{t: t, untouchable: true}
		rec := &dialRecorder{d: &wireDialer{}}
		config := func() (egressSetup, error) { return egressSetupOf(tc.p, rec.dial) }
		code, diag := runEgress(t, t.Context(), egressHost(l, 200), l, egressOptions{config: config, env: env})
		if code != 1 || diag != "ataniq-render: "+tc.want+"\n" {
			t.Fatalf("exit %d: %q, want %q", code, diag, tc.want)
		}
		if env.reads.Load() != 0 || env.taken.Load() != 0 || len(rec.calls) != 0 {
			t.Fatalf("%s: the refused configuration read the environment or asked for a dialer", tc.p.name)
		}
	}
	// A configuration's own failure is a refusal too.
	env := &fakeEgressEnv{t: t, untouchable: true}
	failing := func() (egressSetup, error) { return egressSetup{}, errors.New("no policy") }
	code, diag := runEgress(t, t.Context(), egressHost(l, 200), l, egressOptions{config: failing, env: env})
	if code != 1 || diag != "ataniq-render: refused: the egress configuration: no policy\n" {
		t.Fatalf("exit %d: %q", code, diag)
	}

	// The real configuration serves the managed policy, whichever it is.
	p, err := sandboxnet.LookupPolicy(sandboxnet.ManagedPolicy)
	if err != nil {
		t.Fatal(err)
	}
	if !p.HasProxy() || !p.Ready() {
		want := "refused: the managed network policy " + string(p.Name()) + " has no egress proxy"
		if p.HasProxy() {
			want = "refused: the managed network policy " + string(p.Name()) + " is not ready"
		}
		code, diag := runEgress(t, t.Context(), egressHost(l, 200), l, egressOptions{env: env})
		if code != 1 || diag != "ataniq-render: "+want+"\n" {
			t.Fatalf("the real configuration: exit %d: %q, want %q", code, diag, want)
		}
		if env.reads.Load() != 0 || env.taken.Load() != 0 {
			t.Fatal("the real configuration read the environment before it refused")
		}
		return
	}
	setup, err := managedEgress()
	if err != nil {
		t.Fatalf("the real configuration of %s: %v", p.Name(), err)
	}
	pd, ok := setup.Config.Dialer.(*transport.PinnedDialer)
	if !ok {
		t.Fatalf("the real dialer is a %T, want a *transport.PinnedDialer", setup.Config.Dialer)
	}
	if !slices.Equal(pd.Hosts(), p.TunnelHosts()) {
		t.Fatalf("the real dialer is pinned to %q, want %q", pd.Hosts(), p.TunnelHosts())
	}
}

func testEgressConfig(d egressproxy.Dialer, listen netip.AddrPort) func() (egressSetup, error) {
	return func() (egressSetup, error) {
		return egressSetup{Listen: listen, Config: egressproxy.Config{
			Hosts: []string{egressListed}, Port: 443, Signature: "egress-command-test", Dialer: d, DialTime: time.Second}}, nil
	}
}

func listen4(t *testing.T) (net.Listener, netip.AddrPort) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	return ln, ln.Addr().(*net.TCPAddr).AddrPort()
}

func TestEgressRefusesMissingOrWrongListener(t *testing.T) {
	l := hostlayout.Current()
	const pid = 4711
	with := func(k, v string) map[string]string {
		m := activationVars(pid)
		if v == "" {
			delete(m, k)
		} else {
			m[k] = v
		}
		return m
	}
	same := func(a netip.AddrPort) netip.AddrPort { return a }
	otherAddr := func(a netip.AddrPort) netip.AddrPort {
		return netip.AddrPortFrom(netip.MustParseAddr("127.0.0.2"), a.Port())
	}
	otherPort := func(a netip.AddrPort) netip.AddrPort {
		if a.Port() == 65535 {
			return netip.AddrPortFrom(a.Addr(), 1)
		}
		return netip.AddrPortFrom(a.Addr(), a.Port()+1)
	}
	fixed := func(s string) func(netip.AddrPort) netip.AddrPort {
		return func(netip.AddrPort) netip.AddrPort {
			if s == "" {
				return netip.AddrPort{}
			}
			return netip.MustParseAddrPort(s)
		}
	}
	// In want, HAVE is the listener's address and WANT the configured one.
	for _, tc := range []struct {
		name   string
		vars   map[string]string
		listen func(netip.AddrPort) netip.AddrPort
		want   string
	}{
		{"none", map[string]string{}, same, "refused: LISTEN_PID is not set"},
		{"no LISTEN_FDS", with("LISTEN_FDS", ""), same, "refused: LISTEN_FDS is not 1"},
		{"LISTEN_FDS 2", with("LISTEN_FDS", "2"), same, "refused: LISTEN_FDS is not 1"},
		{"LISTEN_FDS 01", with("LISTEN_FDS", "01"), same, "refused: LISTEN_FDS is not 1"},
		{"no LISTEN_FDNAMES", with("LISTEN_FDNAMES", ""), same, "refused: LISTEN_FDNAMES is not " + egressFDName},
		{"another LISTEN_FDNAMES", with("LISTEN_FDNAMES", "render.sock"), same, "refused: LISTEN_FDNAMES is not " + egressFDName},
		{"two names", with("LISTEN_FDNAMES", egressFDName+":"+egressFDName), same, "refused: LISTEN_FDNAMES is not " + egressFDName},
		{"LISTEN_PID of another pid", with("LISTEN_PID", "4712"), same, "refused: LISTEN_PID is not this process's ID"},
		{"LISTEN_PID not canonical", with("LISTEN_PID", "04711"), same, "refused: LISTEN_PID is not this process's ID"},
		{"wrong address", activationVars(pid), otherAddr, "refused: the inherited egress socket listens on HAVE, not WANT"},
		{"wrong port", activationVars(pid), otherPort, "refused: the inherited egress socket listens on HAVE, not WANT"},
		{"IPv6 address", activationVars(pid), fixed("[::1]:443"), "refused: the egress address [::1]:443 is not an IPv4 address and port"},
		{"no address", activationVars(pid), fixed(""), "refused: the egress address invalid AddrPort is not an IPv4 address and port"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ln, have := listen4(t)
			listen := tc.listen(have)
			want := strings.NewReplacer("HAVE", have.String(), "WANT", listen.String()).Replace(tc.want)
			env := &fakeEgressEnv{t: t, vars: tc.vars, pid: pid, ln: ln}
			var dials atomic.Int32
			d := dialFunc(func(context.Context, string, string) (net.Conn, error) { dials.Add(1); return nil, errors.New("no") })
			code, diag := runEgress(t, t.Context(), egressHost(l, 200), l, egressOptions{config: testEgressConfig(d, listen), env: env})
			if code != 1 || diag != "ataniq-render: "+want+"\n" {
				t.Fatalf("exit %d: %q, want %q", code, diag, want)
			}
			if dials.Load() != 0 {
				t.Fatal("a refused start dialed")
			}
			if strings.Contains(want, "listens on") {
				if _, err := ln.Accept(); err == nil {
					t.Fatal("the refused listener was left open")
				}
			} else if env.taken.Load() != 0 {
				t.Fatal("the descriptor was taken before the variables were checked")
			}
		})
	}
}

type dialFunc func(ctx context.Context, network, address string) (net.Conn, error)

func (f dialFunc) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return f(ctx, network, address)
}

// syncBuffer is a buffer the serving goroutine writes and the test reads.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestEgressServesWithTestConfig(t *testing.T) {
	l := hostlayout.Current()
	const pid = 4711
	ln, addr := listen4(t)
	upstream, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	var dials atomic.Int32
	var dialed atomic.Value
	d := dialFunc(func(ctx context.Context, network, address string) (net.Conn, error) {
		dials.Add(1)
		dialed.Store(network + " " + address)
		var nd net.Dialer
		return nd.DialContext(ctx, "tcp4", upstream.Addr().String())
	})
	env := &fakeEgressEnv{t: t, vars: activationVars(pid), pid: pid, ln: ln}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var diag syncBuffer
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"egress"}, &diag, egressHost(l, 200), l, options{egress: egressOptions{config: testEgressConfig(d, addr), env: env}})
	}()

	c, err := net.Dial("tcp4", addr.String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(20 * time.Second))
	if _, err := io.WriteString(c, "CONNECT "+egressListed+":443 HTTP/1.1\r\nHost: "+egressListed+":443\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(c)
	var answer strings.Builder
	for !strings.HasSuffix(answer.String(), "\r\n\r\n") {
		b, err := r.ReadByte()
		if err != nil {
			t.Fatalf("the answer %q: %v", answer.String(), err)
		}
		answer.WriteByte(b)
	}
	if answer.String() != "HTTP/1.1 200 Connection established\r\nAtaniq-Egress: egress-command-test\r\n\r\n" {
		t.Fatalf("answer %q", answer.String())
	}
	// A real ClientHello for the listed name goes through to the upstream
	// unchanged. The client sends nothing else, so the counts are certain.
	hello := clientHelloRecord(t, egressListed)
	if _, err := c.Write(hello); err != nil {
		t.Fatal(err)
	}
	up, err := upstream.Accept()
	if err != nil {
		t.Fatal(err)
	}
	up.SetDeadline(time.Now().Add(20 * time.Second))
	got := make([]byte, len(hello))
	if _, err := io.ReadFull(up, got); err != nil || !bytes.Equal(got, hello) {
		t.Fatalf("the upstream read %x, %v", got, err)
	}
	// The upstream closes first; the client closes once it saw that end.
	up.Close()
	if rest, err := io.ReadAll(r); err != nil || len(rest) != 0 {
		t.Fatalf("the client read %q, %v after the upstream's end", rest, err)
	}
	c.Close()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(diag.String(), "tunnel ") && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit %d: %q", code, diag.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the egress command did not stop")
	}
	line := strings.TrimSuffix(diag.String(), "\n")
	prefix := "tunnel host=" + egressListed + " port=443 up=" + strconv.Itoa(len(hello)) + " down=0 seconds="
	if !strings.HasPrefix(line, prefix) || !strings.HasSuffix(line, " end=upstream-closed") || strings.Contains(line, "\n") {
		t.Fatalf("journal %q, want a line starting %q and ending end=upstream-closed", line, prefix)
	}
	if dials.Load() != 1 || dialed.Load() != "tcp "+egressListed+":443" {
		t.Fatalf("dials %d: %v", dials.Load(), dialed.Load())
	}
}

func TestEgressWireUnsetsListenVariables(t *testing.T) {
	l := hostlayout.Current()
	const pid = 4711
	unset := func(h *fakeHost) string {
		h.mu.Lock()
		defer h.mu.Unlock()
		return strings.Join(h.unset, " ")
	}
	noDial := dialFunc(func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("no") })
	// A socket refused before or after it is taken leaves them set.
	for _, tc := range []struct {
		name string
		fds  string
		addr func(netip.AddrPort) netip.AddrPort
	}{
		{"LISTEN_FDS 2", "2", func(a netip.AddrPort) netip.AddrPort { return a }},
		{"wrong address", "1", func(a netip.AddrPort) netip.AddrPort {
			return netip.AddrPortFrom(netip.MustParseAddr("127.0.0.2"), a.Port())
		}},
	} {
		ln, addr := listen4(t)
		vars := activationVars(pid)
		vars["LISTEN_FDS"] = tc.fds
		h := egressHost(l, 200)
		env := &fakeEgressEnv{t: t, vars: vars, pid: pid, ln: ln}
		if code, diag := runEgress(t, t.Context(), h, l, egressOptions{config: testEgressConfig(noDial, tc.addr(addr)), env: env}); code != 1 {
			t.Fatalf("%s: exit %d: %q", tc.name, code, diag)
		}
		if got := unset(h); got != "" {
			t.Fatalf("%s: a refused start unset %q", tc.name, got)
		}
	}

	// Once the socket is taken, the three are unset before the proxy
	// answers.
	ln, addr := listen4(t)
	h := egressHost(l, 200)
	env := &fakeEgressEnv{t: t, vars: activationVars(pid), pid: pid, ln: ln}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var diag syncBuffer
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"egress"}, &diag, h, l, options{egress: egressOptions{config: testEgressConfig(noDial, addr), env: env}})
	}()
	c, err := net.Dial("tcp4", addr.String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(20 * time.Second))
	if _, err := io.WriteString(c, "GET / HTTP/1.1\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	if line, err := bufio.NewReader(c).ReadString('\n'); err != nil || line != "HTTP/1.1 405 Method Not Allowed\r\n" {
		t.Fatalf("answer %q, %v", line, err)
	}
	if got := unset(h); got != "LISTEN_PID LISTEN_FDS LISTEN_FDNAMES" {
		t.Fatalf("unset %q while serving, want LISTEN_PID LISTEN_FDS LISTEN_FDNAMES", got)
	}
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit %d: %q", code, diag.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the egress command did not stop")
	}
}

// clientHelloRecord is the first TLS record crypto/tls sends for name,
// taken from a pipe; the handshake is then abandoned.
func clientHelloRecord(t *testing.T, name string) []byte {
	t.Helper()
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	go tls.Client(a, &tls.Config{ServerName: name}).Handshake()
	b.SetDeadline(time.Now().Add(10 * time.Second))
	hdr := make([]byte, 5)
	if _, err := io.ReadFull(b, hdr); err != nil || hdr[0] != 22 {
		t.Fatalf("the TLS client sent %x, %v", hdr, err)
	}
	body := make([]byte, int(hdr[3])<<8|int(hdr[4]))
	if _, err := io.ReadFull(b, body); err != nil || body[0] != 1 {
		t.Fatalf("the TLS client sent no ClientHello: %v", err)
	}
	return append(hdr, body...)
}

// dupFD answers a copy of a socket's descriptor for the real Listener to
// take.
func dupFD(t *testing.T, sc syscall.Conn) int {
	t.Helper()
	raw, err := sc.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	fd := -1
	if err := raw.Control(func(s uintptr) { fd, err = syscall.Dup(int(s)) }); err != nil {
		t.Fatal(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	return fd
}

func TestEgressListenerChecksDescriptor(t *testing.T) {
	refused := func(name string, fd int) {
		t.Helper()
		defer syscall.Close(fd)
		if l, err := (realEgressEnv{}).Listener(fd); err == nil {
			l.Close()
			t.Errorf("%s: the descriptor was taken", name)
		}
	}

	tcp, addr := listen4(t)
	fd := dupFD(t, tcp.(*net.TCPListener))
	got, err := (realEgressEnv{}).Listener(fd)
	if err != nil {
		syscall.Close(fd)
		t.Fatalf("a listening TCP socket: %v", err)
	}
	if _, err := syscall.GetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_TYPE); err == nil {
		t.Error("the taken descriptor was left open")
	}
	defer got.Close()
	if got.Addr().String() != addr.String() {
		t.Fatalf("the listener is on %v, want %v", got.Addr(), addr)
	}

	udp, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	refused("a UDP socket", dupFD(t, udp.(*net.UDPConn)))

	unixDir, err := os.MkdirTemp("", "eg")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(unixDir)
	unix, err := net.Listen("unix", filepath.Join(unixDir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close()
	refused("a Unix socket", dupFD(t, unix.(*net.UnixListener)))

	s, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Bind(s, &syscall.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		syscall.Close(s)
		t.Fatal(err)
	}
	refused("a TCP socket that does not listen", s)

	if tcp6, err := net.Listen("tcp6", "[::1]:0"); err == nil {
		defer tcp6.Close()
		refused("a listening IPv6 socket", dupFD(t, tcp6.(*net.TCPListener)))
	}

	f, err := os.CreateTemp(t.TempDir(), "file")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	refused("a regular file", dupFD(t, f))
}

func TestUsageListsEgress(t *testing.T) {
	if !strings.Contains(usage, "\n       ataniq-render egress\n") {
		t.Fatalf("the usage does not list the egress command:\n%s", usage)
	}
	src, err := os.ReadFile("main_linux.go")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(src, []byte("\n//\tataniq-render egress\n")) {
		t.Fatal("the command's doc comment does not list the egress command")
	}
	for _, args := range [][]string{{"egress", "now"}, {"egress", "--listen"}} {
		var diag bytes.Buffer
		if code := run(t.Context(), args, &diag, nil, hostlayout.Layout{}, options{}); code != 2 || diag.String() != usage+"\n" {
			t.Fatalf("%v: exit %d: %q", args, code, diag.String())
		}
	}
}
