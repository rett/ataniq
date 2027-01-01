package agentegress

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadsandbox/sandboxnet"
)

// The names of the tests resolve to public addresses in the fake lookup
// alone. The fake connect takes each to a local upstream, so nothing leaves
// the host.
const (
	hostA = "a.example.com"
	hostB = "b.example.com"
	addrA = "93.184.216.34"
	addrB = "93.184.216.35"

	testSignature = "test-policy/1 tunnels=0123456789abcdef"
)

type journal struct {
	mu    sync.Mutex
	lines []string
}

func (j *journal) add(line string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.lines = append(j.lines, line)
}

func (j *journal) text() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return strings.Join(j.lines, "\n")
}

// upstream is a local TLS server and the dialer that reaches it. dialed holds
// the addresses the dialer connected to.
type upstream struct {
	srv    *httptest.Server
	dialer *Dialer

	mu     sync.Mutex
	dialed []string
}

func newUpstream(t *testing.T) *upstream {
	t.Helper()
	u := &upstream{srv: httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "hello from "+r.Host)
	}))}
	t.Cleanup(u.srv.Close)
	u.dialer = fakeDialer(map[string][]netip.Addr{
		hostA + ".":             addrs(addrA),
		hostB + ".":             addrs(addrB),
		"private.example.com.":  addrs("192.168.1.10"),
		"loopback.example.com.": addrs("127.0.0.1"),
		"mixed.example.com.":    addrs(addrA, "10.0.0.1"),
		"mapped.example.com.":   addrs("::ffff:127.0.0.1"),
	}, func(ctx context.Context, _, address string) (net.Conn, error) {
		u.mu.Lock()
		u.dialed = append(u.dialed, address)
		u.mu.Unlock()
		var d net.Dialer
		return d.DialContext(ctx, "tcp", u.srv.Listener.Addr().String())
	})
	return u
}

func (u *upstream) addresses() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]string(nil), u.dialed...)
}

func privateFolder(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "f")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

// serve runs a and answers the function that stops it and checks its end.
func serve(t *testing.T, a *Agent) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- a.Serve(ctx) }()
	var once sync.Once
	stop = func() {
		once.Do(func() {
			cancel()
			select {
			case err := <-served:
				if err != nil {
					t.Errorf("Serve: %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Error("Serve did not end with its context")
			}
		})
	}
	t.Cleanup(stop)
	return stop
}

func start(t *testing.T, u *upstream, folder string, log *journal, hosts ...string) (*Agent, func()) {
	t.Helper()
	a, err := listen(Config{Folder: folder, Hosts: hosts, Signature: testSignature, Log: log.add}, u.dialer, peerUID)
	if err != nil {
		t.Fatal(err)
	}
	return a, serve(t, a)
}

// get fetches https://host/ through the proxy at socket, as a client with a
// proxy setting does.
func get(t *testing.T, socket, host string) (string, error) {
	t.Helper()
	tr := &http.Transport{
		Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: "proxy.invalid"}),
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
		// The test server's certificate does not name the test's hosts.
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}
	defer tr.CloseIdleConnections()
	c := http.Client{Transport: tr, Timeout: 10 * time.Second}
	r, err := c.Get("https://" + host + "/")
	if err != nil {
		return "", err
	}
	defer r.Body.Close()
	b, err := io.ReadAll(r.Body)
	return string(b), err
}

// connect sends one CONNECT for target and answers the status and whether the
// answer carried the signature.
func connect(t *testing.T, socket, target string) (string, bool) {
	t.Helper()
	c, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(c, "CONNECT "+target+" HTTP/1.1\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	r, err := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: "CONNECT"})
	if err != nil {
		t.Fatal(err)
	}
	return r.Status, r.Header.Get("Ataniq-Egress") == testSignature
}

func TestReachesListedHostOnly(t *testing.T) {
	u, log := newUpstream(t), &journal{}
	a, stop := start(t, u, privateFolder(t), log,
		hostA, "private.example.com", "loopback.example.com", "mixed.example.com", "mapped.example.com")
	if got, err := get(t, a.Path(), hostA); err != nil || got != "hello from "+hostA {
		t.Fatalf("the listed host: %q, %v", got, err)
	}
	for target, want := range map[string]string{
		hostB + ":443":                  "403 Forbidden", // not listed
		"sub." + hostA + ":443":         "403 Forbidden",
		strings.ToUpper(hostA) + ":443": "403 Forbidden",
		hostA + ":80":                   "403 Forbidden", // another port
		addrA + ":443":                  "403 Forbidden", // raw addresses
		"127.0.0.1:443":                 "403 Forbidden",
		"[2606:4700:4700::1111]:443":    "403 Forbidden",
		"private.example.com:443":       "502 Bad Gateway", // not public
		"loopback.example.com:443":      "502 Bad Gateway",
		"mixed.example.com:443":         "502 Bad Gateway",
		"mapped.example.com:443":        "502 Bad Gateway",
	} {
		if status, signed := connect(t, a.Path(), target); status != want || !signed {
			t.Errorf("%s: %q, signed %v, want %q", target, status, signed, want)
		}
	}
	if got := u.addresses(); len(got) != 1 || got[0] != addrA+":443" {
		t.Errorf("connected to %q, want the checked address of the listed host once", got)
	}
	stop()
	if !strings.Contains(log.text(), "tunnel host="+hostA+" port=443 ") {
		t.Errorf("no tunnel line: %q", log.text())
	}
}

// TestPolicyTakesTheAnswers: a proxy with the hosts and the signature of
// provider-socket/1 gives the answers that the policy's own check expects.
func TestPolicyTakesTheAnswers(t *testing.T) {
	p, err := sandboxnet.LookupPolicy(sandboxnet.PolicyProviderSocket)
	if err != nil {
		t.Fatal(err)
	}
	if SocketName != p.ProxySocketName() {
		t.Errorf("the socket is %q, the policy's %q", SocketName, p.ProxySocketName())
	}
	u := newUpstream(t)
	u.dialer.lookup = func(context.Context, string) ([]netip.Addr, error) { return addrs(addrA), nil }
	a, err := listen(Config{Folder: privateFolder(t), Hosts: p.TunnelHosts(), Signature: p.EgressSignature(), Log: func(string) {}}, u.dialer, peerUID)
	if err != nil {
		t.Fatal(err)
	}
	serve(t, a)
	check := func(target string, status int) {
		t.Helper()
		c, err := net.Dial("unix", a.Path())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(10 * time.Second))
		if _, err := c.Write(sandboxnet.ProxyRequest(target)); err != nil {
			t.Fatal(err)
		}
		head, err := sandboxnet.ReadProxyHead(c, 4096)
		if err != nil {
			t.Fatalf("%s: %v", target, err)
		}
		if err := p.CheckProxyAnswer(head, status); err != nil {
			t.Errorf("%s: %v", target, err)
		}
	}
	for _, host := range p.TunnelHosts() {
		check(host+":443", 200)
	}
	for _, target := range p.RefusedTunnels() {
		check(target, 403)
	}
	if got := u.addresses(); len(got) != len(p.TunnelHosts()) {
		t.Errorf("connected %d times for %d hosts", len(got), len(p.TunnelHosts()))
	}
}

// TestDialEndsBeforeTheStartCheck: a provider that does not answer gives the
// proxy's own refusal, not a start check that waited in vain.
func TestDialEndsBeforeTheStartCheck(t *testing.T) {
	u := newUpstream(t)
	limit := make(chan time.Duration, 1)
	u.dialer.lookup = func(ctx context.Context, _ string) ([]netip.Addr, error) {
		end, ok := ctx.Deadline()
		if !ok {
			end = time.Now().Add(24 * time.Hour)
		}
		limit <- time.Until(end)
		return nil, errors.New("no address in this test")
	}
	a, _ := start(t, u, privateFolder(t), &journal{}, hostA)
	if status, signed := connect(t, a.Path(), hostA+":443"); status != "502 Bad Gateway" || !signed {
		t.Errorf("%q, signed %v", status, signed)
	}
	got := <-limit
	if got > sandboxnet.ProxyDialTimeout {
		t.Errorf("a dial has %v, over the policy's %v", got, sandboxnet.ProxyDialTimeout)
	}
	if got >= sandboxnet.ProxyCheckTimeout || sandboxnet.ProxyDialTimeout >= sandboxnet.ProxyCheckTimeout {
		t.Errorf("a dial has %v (the policy's limit is %v), and the start check waits only %v", got, sandboxnet.ProxyDialTimeout, sandboxnet.ProxyCheckTimeout)
	}
}

// TestLogsHostsOnly: the journal has the hosts that the agent asked for and no
// other text of the agent's.
func TestLogsHostsOnly(t *testing.T) {
	u, log := newUpstream(t), &journal{}
	a, _ := start(t, u, privateFolder(t), log, hostA)
	const word = "(not a host name)"
	long := strings.Repeat("sub.", 40) + hostB
	var want []string
	for _, c := range []struct{ host, logged string }{
		{hostB, hostB},
		{"[2606:4700:4700::1111]", "[2606:4700:4700::1111]"},
		{long, long[:64]},
		{hostB + "/home/marked", word},
		{"marked\x01" + hostB, word},
		{strings.Repeat("m", 3000), word},
		{"[fe80::1%/home/marked]", word},
	} {
		if status, _ := connect(t, a.Path(), c.host+":443"); status != "403 Forbidden" {
			t.Errorf("%q: %q", c.host, status)
		}
		want = append(want, c.logged)
	}
	var got []string
	for _, line := range strings.Split(log.text(), "\n") {
		_, host, _ := strings.Cut(line, " host=")
		got = append(got, host)
	}
	if !slices.Equal(got, want) {
		t.Errorf("logged %q, want %q", got, want)
	}
}

// TestAgentsKeptApart: two agents served at once have their own lists, limits
// and journals.
func TestAgentsKeptApart(t *testing.T) {
	u, logA, logB := newUpstream(t), &journal{}, &journal{}
	a, stopA := start(t, u, privateFolder(t), logA, hostA)
	b, stopB := start(t, u, privateFolder(t), logB, hostB)
	for range 20 { // more refusals than one minute's journal lines
		if status, _ := connect(t, a.Path(), hostB+":443"); status != "403 Forbidden" {
			t.Fatalf("the first agent reached the second's host: %q", status)
		}
	}
	if status, _ := connect(t, b.Path(), hostA+":443"); status != "403 Forbidden" {
		t.Errorf("the second agent reached the first's host: %q", status)
	}
	if _, err := get(t, a.Path(), hostA); err != nil {
		t.Errorf("the first agent's own host: %v", err)
	}
	stopA()
	if _, err := get(t, b.Path(), hostB); err != nil {
		t.Errorf("the second agent after the first stopped: %v", err)
	}
	stopB()
	if got := logA.text(); strings.Contains(got, "tunnel host="+hostB) || !strings.Contains(got, "refused-held count=") {
		t.Errorf("the first agent's journal: %q", got)
	}
	if got := logB.text(); !strings.Contains(got, "refused reason=not-listed") || strings.Contains(got, "refused-held") {
		t.Errorf("the second agent's journal: %q", got)
	}
}

// TestAnyNameReachesPublicNamesOnly: an agent with AnyName reaches a public
// name that is in no list, and no other place, while an agent without it, served
// at the same time, reaches its list alone.
func TestAnyNameReachesPublicNamesOnly(t *testing.T) {
	u := newUpstream(t)
	var mu sync.Mutex
	var resolved []string
	names := map[string][]netip.Addr{
		hostA + ".":                 addrs(addrA),
		hostB + ".":                 addrs(addrB),
		"127.0.0.1.example.com.":    addrs("127.0.0.1"),
		"localhost.example.com.":    addrs("::1"),
		"metadata.example.com.":     addrs("169.254.169.254"),
		"mixed.example.com.":        addrs(addrA, "10.0.0.1"),
		"mapped.example.com.":       addrs("::ffff:192.168.1.1"),
		"translated.example.com.":   addrs("64:ff9b::7f00:1"),
		"machine.example.com.":      addrs("93.184.216.99"),
		"printer.local.":            addrs(addrB),
		"metadata.google.internal.": addrs(addrB),
		"a.localhost.":              addrs(addrB),
		"127.0.0.0x1.":              addrs(addrB),
	}
	u.dialer.lookup = func(_ context.Context, name string) ([]netip.Addr, error) {
		mu.Lock()
		defer mu.Unlock()
		resolved = append(resolved, name)
		if a, ok := names[name]; ok {
			return a, nil
		}
		return nil, errors.New("no such name in this test")
	}
	u.dialer.own = func() ([]netip.Prefix, error) { return nets("93.184.216.99/32"), nil }

	logOn, logOff := &journal{}, &journal{}
	on, err := listen(Config{Folder: privateFolder(t), Hosts: []string{hostA}, AnyName: true, Signature: testSignature, Log: logOn.add}, u.dialer, peerUID)
	if err != nil {
		t.Fatal(err)
	}
	stopOn := serve(t, on)
	off, stopOff := start(t, u, privateFolder(t), logOff, hostA)

	for _, host := range []string{hostA, hostB} {
		if got, err := get(t, on.Path(), host); err != nil || got != "hello from "+host {
			t.Fatalf("%s: %q, %v", host, got, err)
		}
	}
	if got := u.addresses(); !slices.Equal(got, []string{addrA + ":443", addrB + ":443"}) {
		t.Errorf("connected to %q", got)
	}
	// A public name with an answer that is refused: resolved, not connected to.
	for _, host := range []string{"127.0.0.1", "localhost", "metadata", "mixed", "mapped", "translated", "machine", "unknown"} {
		if status, signed := connect(t, on.Path(), host+".example.com:443"); status != "502 Bad Gateway" || !signed {
			t.Errorf("%s: %q, signed %v", host, status, signed)
		}
	}
	mu.Lock()
	resolved = nil
	mu.Unlock()
	// Refused by the name, so not resolved.
	for _, target := range []string{
		"printer.local:443", "metadata.google.internal:443", "a.localhost:443", "localhost:443", "machine:443",
		"127.0.0.0x1:443", "127.0.0.1:443", "[::1]:443", addrB + ":443", "2130706433:443", hostB + ":80", strings.ToUpper(hostB) + ":443",
	} {
		if status, signed := connect(t, on.Path(), target); status != "403 Forbidden" || !signed {
			t.Errorf("%s: %q, signed %v", target, status, signed)
		}
	}
	if status, signed := connect(t, off.Path(), hostB+":443"); status != "403 Forbidden" || !signed {
		t.Errorf("the agent without AnyName: %q, signed %v", status, signed)
	}
	mu.Lock()
	if len(resolved) != 0 {
		t.Errorf("resolved %q", resolved)
	}
	mu.Unlock()
	if got := u.addresses(); len(got) != 2 {
		t.Errorf("connected to %q", got)
	}
	stopOn()
	stopOff()
	// 20 refused connections in one minute, 10 lines of them and one count.
	if lines := strings.Split(logOn.text(), "\n"); len(lines) != 2+10+1 || !strings.HasPrefix(lines[len(lines)-1], "refused-held count=10 ") {
		t.Errorf("the journal: %q", lines)
	}
	if got := logOff.text(); !strings.HasPrefix(got, "refused reason=not-listed ") || !strings.HasSuffix(got, " host="+hostB) {
		t.Errorf("the journal of the agent without AnyName: %q", got)
	}
}

// TestHostNetworkRefused: an agent reaches no neighbour of the host, whether
// its list names the host or AnyName lets it pass.
func TestHostNetworkRefused(t *testing.T) {
	u := newUpstream(t)
	u.dialer.own = func() ([]netip.Prefix, error) { return nets("93.184.216.34/29"), nil }
	u.dialer.lookup = func(context.Context, string) ([]netip.Addr, error) { return addrs("93.184.216.35"), nil }
	for _, c := range []Config{{Hosts: []string{hostB}}, {Hosts: []string{hostA}, AnyName: true}} {
		c.Folder, c.Signature, c.Log = privateFolder(t), testSignature, (&journal{}).add
		a, err := listen(c, u.dialer, peerUID)
		if err != nil {
			t.Fatal(err)
		}
		serve(t, a)
		if status, signed := connect(t, a.Path(), hostB+":443"); status != "502 Bad Gateway" || !signed {
			t.Errorf("AnyName %v: %q, signed %v", c.AnyName, status, signed)
		}
	}
	if got := u.addresses(); len(got) != 0 {
		t.Errorf("connected to %q", got)
	}
}

func TestRefusesAnotherUser(t *testing.T) {
	u, log := newUpstream(t), &journal{}
	peer := func(net.Conn) (uint32, error) { return uint32(os.Geteuid()) + 1, nil }
	a, err := listen(Config{Folder: privateFolder(t), Hosts: []string{hostA}, Signature: testSignature, Log: log.add}, u.dialer, peer)
	if err != nil {
		t.Fatal(err)
	}
	stop := serve(t, a)
	c, err := net.Dial("unix", a.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	r, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil || r.StatusCode != 503 {
		t.Fatalf("another user got %v, %v", r, err)
	}
	stop()
	if log.text() != "refused reason=caller" {
		t.Errorf("journal: %q", log.text())
	}
}

func TestPeerUID(t *testing.T) {
	l, err := net.Listen("unix", filepath.Join(privateFolder(t), "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	c, err := net.Dial("unix", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	s, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if uid, err := peerUID(s); err != nil || int(uid) != os.Geteuid() {
		t.Errorf("uid %d, %v", uid, err)
	}
	p, q := net.Pipe()
	defer p.Close()
	defer q.Close()
	if _, err := peerUID(p); err == nil {
		t.Error("a connection that is no Unix one has a user")
	}
}

func TestRestart(t *testing.T) {
	u, folder := newUpstream(t), privateFolder(t)
	config := Config{Folder: folder, Hosts: []string{hostA}, Signature: testSignature, Log: func(string) {}}
	a, stop := start(t, u, folder, &journal{}, hostA)
	info, err := os.Lstat(a.Path())
	if err != nil || info.Mode() != os.ModeSocket|0o600 {
		t.Fatalf("the socket: %v, %v", info, err)
	}
	if _, err := Listen(config); !errors.Is(err, unix.EWOULDBLOCK) {
		t.Errorf("a second agent in a folder in use: %v", err)
	}
	stop()
	if _, err := os.Lstat(a.Path()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the socket after a clean stop: %v", err)
	}
	if err := a.Serve(t.Context()); err == nil {
		t.Error("an agent served twice")
	}

	// A process that was killed leaves its socket behind.
	l, err := net.Listen("unix", a.Path())
	if err != nil {
		t.Fatal(err)
	}
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	if _, err := Listen(config); err == nil {
		t.Error("the socket of a listening process was replaced")
	}
	l.Close()
	if _, err := os.Lstat(a.Path()); err != nil {
		t.Fatalf("the test left no stale socket: %v", err)
	}
	a, _ = start(t, u, folder, &journal{}, hostA)
	if _, err := get(t, a.Path(), hostA); err != nil {
		t.Errorf("after a restart: %v", err)
	}
}

func TestForeignEntryIsRefusedAndLeft(t *testing.T) {
	for name, put := range map[string]func(path string) error{
		"file":   func(p string) error { return os.WriteFile(p, []byte("keep"), 0o640) },
		"folder": func(p string) error { return os.Mkdir(p, 0o700) },
		"fifo":   func(p string) error { return unix.Mkfifo(p, 0o640) },
		"link":   func(p string) error { return os.Symlink("elsewhere", p) },
	} {
		t.Run(name, func(t *testing.T) {
			folder := privateFolder(t)
			path := filepath.Join(folder, SocketName)
			if err := put(path); err != nil {
				t.Fatal(err)
			}
			before, err := os.Lstat(path)
			if err != nil {
				t.Fatal(err)
			}
			if a, err := Listen(Config{Folder: folder, Hosts: []string{hostA}, Signature: testSignature, Log: func(string) {}}); err == nil {
				a.Close()
				t.Fatal("it was accepted")
			}
			after, err := os.Lstat(path)
			if err != nil || !os.SameFile(before, after) || before.Mode() != after.Mode() || before.Size() != after.Size() {
				t.Errorf("it was changed: %v, %v", after, err)
			}
		})
	}
}

// TestReplacedSocketIsLeft: a stop does not remove what another put in the
// socket's place.
func TestReplacedSocketIsLeft(t *testing.T) {
	a, err := Listen(Config{Folder: privateFolder(t), Hosts: []string{hostA}, Signature: testSignature, Log: func(string) {}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(a.Path()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a.Path(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.Close(); err == nil {
		t.Error("the replaced socket was not reported")
	}
	if _, err := os.Lstat(a.Path()); err != nil {
		t.Error(err)
	}
}

func TestFolderAndConfigRefused(t *testing.T) {
	good, open := privateFolder(t), privateFolder(t)
	if err := os.Chmod(open, 0o750); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	log := func(string) {}
	for name, c := range map[string]Config{
		"open folder":    {Folder: open, Hosts: []string{hostA}, Signature: testSignature, Log: log},
		"link":           {Folder: link, Hosts: []string{hostA}, Signature: testSignature, Log: log},
		"missing folder": {Folder: filepath.Join(good, "none"), Hosts: []string{hostA}, Signature: testSignature, Log: log},
		"no hosts":       {Folder: good, Signature: testSignature, Log: log},
		"no hosts, any":  {Folder: good, AnyName: true, Signature: testSignature, Log: log},
		"wildcard":       {Folder: good, Hosts: []string{"*.example.com"}, Signature: testSignature, Log: log},
		"address":        {Folder: good, Hosts: []string{addrA}, Signature: testSignature, Log: log},
		"no log":         {Folder: good, Hosts: []string{hostA}, Signature: testSignature},
		"no signature":   {Folder: good, Hosts: []string{hostA}, Log: log},
	} {
		if a, err := Listen(c); err == nil {
			a.Close()
			t.Errorf("%s: accepted", name)
		}
	}
	if left, err := os.ReadDir(good); err != nil || len(left) != 0 {
		t.Errorf("a refusal left %v, %v", left, err)
	}
}
