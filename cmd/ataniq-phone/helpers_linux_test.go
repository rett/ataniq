package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/approval/webauthntest"
	"ataniq/internal/localagent"
	"ataniq/internal/phonectl"
)

// No test starts systemctl or an agent, and none sends anything to a push service.
// The fakes below stand for them. The store of the agents is the real one, in a
// made-up home.

const (
	asCommand = "ATANIQ_PHONE_TEST_COMMAND"
	patience  = 20 * time.Second

	testHost   = "box.example.test"
	testOrigin = "https://" + testHost
)

// TestMain makes the test's program the command itself for the test that needs a
// process of its own.
func TestMain(m *testing.M) {
	if os.Getenv(asCommand) != "" {
		main()
	}
	os.Exit(m.Run())
}

// machine is the user's computer: the home with its agents and the systemd.
type machine struct {
	t      *testing.T
	env    map[string]string
	places phonectl.Places
	units  *fakeUnits
	push   *http.Client
	log    *buffer
}

// buffer is a bytes.Buffer for several goroutines.
type buffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func shortFolder(t *testing.T) string {
	t.Helper()
	// Not t.TempDir: with the test's name in it a socket's path can be too long.
	base, err := os.MkdirTemp("", "q")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				os.Chmod(p, 0o700) // the copy of the client has no write permission
			}
			return nil
		})
		if err := os.RemoveAll(base); err != nil {
			t.Error(err)
		}
	})
	if base, err = filepath.EvalSymlinks(base); err != nil {
		t.Fatal(err)
	}
	return base
}

func newMachine(t *testing.T, names ...string) *machine {
	t.Helper()
	base := shortFolder(t)
	m := &machine{
		t: t, units: &fakeUnits{active: map[string]bool{}}, log: &buffer{},
		env:  map[string]string{"HOME": base + "/h", "XDG_RUNTIME_DIR": base + "/r", "PATH": base + "/h/bin"},
		push: &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) { return nil, errors.New("no network here") })},
	}
	for _, d := range []string{"/h/bin", "/r", "/versions"} {
		if err := os.MkdirAll(base+d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// The name of the client's program is the provider's.
	b, err := os.ReadFile("../../internal/localagent/client.json")
	if err != nil {
		t.Fatal(err)
	}
	var client struct{ Program string }
	if err := json.Unmarshal(b, &client); err != nil || client.Program == "" {
		t.Fatal("the client's program is not known: ", err)
	}
	// The name of the file is the client's version, so nothing runs it.
	if err := os.WriteFile(base+"/versions/9.9.9", []byte("\x7fELF a stand-in for the client\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(base+"/versions/9.9.9", base+"/h/bin/"+client.Program); err != nil {
		t.Fatal(err)
	}
	// The path of a holder's socket can be too long in the folder for temporary
	// files, and then no agent is made.
	s, err := localagent.Open(func(name string) string {
		if name == "XDG_RUNTIME_DIR" {
			return "/nonexistent"
		}
		return m.env[name]
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if _, err := s.New(name, "", localagent.Tools{Bwrap: "/nonexistent/bwrap", Probe: "/nonexistent/probe"}); err != nil {
			t.Fatal(err)
		}
	}
	if m.places, err = phonectl.FindPlaces(m.getenv); err != nil {
		t.Fatal(err)
	}
	return m
}

func (m *machine) getenv(name string) string { return m.env[name] }

func (m *machine) setUp(s phonectl.Settings) {
	m.t.Helper()
	if err := errors.Join(m.places.Make(), phonectl.WriteSettings(m.places.State, s)); err != nil {
		m.t.Fatal(err)
	}
}

func (m *machine) process() process {
	return process{
		getenv: m.getenv, uid: 1000, out: io.Discard, errout: m.log, units: m.units, lim: testLimits, push: m.push,
		listen: func(string, string) (net.Listener, error) { return nil, errors.New("no port in this test") },
	}
}

// running is a service that runs in the test's own process.
type running struct {
	m       *machine
	ctl     *phonectl.Client
	web     string // the socket that stands for the port
	address string // where the service wanted to listen
	stop    func() int
}

func (m *machine) start() *running {
	m.t.Helper()
	r := &running{m: m, ctl: phonectl.NewClient(m.places.Control), web: filepath.Join(shortFolder(m.t), "web")}
	p := m.process()
	p.listen = func(network, address string) (net.Listener, error) {
		r.address = network + " " + address
		return net.Listen("unix", r.web)
	}
	ctx, cancel := context.WithCancel(context.Background())
	code := make(chan int, 1)
	go func() { code <- run(ctx, nil, p) }()
	r.stop = sync.OnceValue(func() int {
		cancel()
		select {
		case c := <-code:
			return c
		case <-time.After(patience):
			m.t.Error("the service does not end")
			return -1
		}
	})
	m.t.Cleanup(func() { r.stop() })
	for end := time.Now().Add(patience); ; time.Sleep(5 * time.Millisecond) {
		_, err := r.ctl.State(m.t.Context())
		if err == nil {
			return r
		}
		if time.Now().After(end) {
			m.t.Fatalf("the service is not there: %v\n%s", err, m.log)
		}
	}
}

// refused runs the service, which must end by itself and say each of the words.
func (m *machine) refused(p process, words ...string) {
	m.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), patience)
	defer cancel()
	log := &buffer{}
	p.errout = log
	if code := run(ctx, nil, p); code != exitFail || ctx.Err() != nil {
		m.t.Errorf("status %d\n%s", code, log)
	}
	for _, w := range words {
		if !strings.Contains(log.String(), w) {
			m.t.Errorf("the log does not say %q: %s", w, log)
		}
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// fakeUnits is a systemd that notes what it is asked to stop.
type fakeUnits struct {
	mu     sync.Mutex
	active map[string]bool
	did    []string
	fail   map[string]error
	slow   map[string]bool // a stop of these does not come to its end
	late   map[string]bool // of them, those that were asked to stop
	looked func()          // runs before the states are read
}

func (f *fakeUnits) States(_ context.Context, names []string) (map[string]unitState, error) {
	if f.looked != nil {
		f.looked()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail["show"]; err != nil {
		return nil, err
	}
	got := map[string]unitState{}
	for _, n := range names {
		switch {
		case f.active[n] && f.late[n]:
			got[n] = stopping
		case f.active[n]:
			got[n] = active
		}
	}
	return got, nil
}

func (f *fakeUnits) Active(_ context.Context, names []string) (map[string]bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail["show"]; err != nil {
		return nil, err
	}
	got := map[string]bool{}
	for _, n := range names {
		got[n] = f.active[n]
	}
	return got, nil
}

func (f *fakeUnits) Stop(ctx context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.did = append(f.did, name)
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := f.fail[name]; err != nil {
		return err
	}
	if f.slow[name] {
		f.late[name] = true
		f.mu.Unlock()
		<-ctx.Done()
		f.mu.Lock()
		return ctx.Err()
	}
	delete(f.active, name)
	return nil
}

func (f *fakeUnits) note(what string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.did = append(f.did, what)
}

func (f *fakeUnits) run(names ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, n := range names {
		f.active[n] = true
	}
}

func (f *fakeUnits) end(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.active, name)
}

func (f *fakeUnits) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	did := f.did
	f.did = nil
	return did
}

// phone is the browser of a phone behind the proxy.
type phone struct {
	r       *running
	key     *webauthntest.Authenticator
	client  *http.Client
	cookies map[string]string
	token   string // of the page shown last
}

var b64 = base64.RawURLEncoding

func (r *running) phone() *phone {
	r.m.t.Helper()
	key, err := webauthntest.New(testHost, testOrigin)
	if err != nil {
		r.m.t.Fatal(err)
	}
	t := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", r.web)
	}}
	r.m.t.Cleanup(t.CloseIdleConnections)
	return &phone{r: r, key: key, cookies: map[string]string{}, client: &http.Client{
		Transport: t, Timeout: patience,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

type page struct {
	code     int
	location string
	body     string
}

var tokenInPage = regexp.MustCompile(`(?:name="token" value|data-token)="([^"]+)"`)

func (p *phone) send(method, path string, form url.Values) page {
	p.r.m.t.Helper()
	req, err := http.NewRequest(method, "http://"+testHost+path, strings.NewReader(form.Encode()))
	if err != nil {
		p.r.m.t.Fatal(err)
	}
	if method == http.MethodPost {
		req.Header.Set("Origin", testOrigin)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for name, value := range p.cookies {
		req.AddCookie(&http.Cookie{Name: name, Value: value})
	}
	resp, err := p.client.Do(req)
	if err != nil {
		p.r.m.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		p.r.m.t.Fatal(err)
	}
	for _, c := range resp.Cookies() {
		p.cookies[c.Name] = c.Value
	}
	if m := tokenInPage.FindSubmatch(body); m != nil {
		p.token = strings.ReplaceAll(string(m[1]), "&#43;", "+")
	}
	return page{resp.StatusCode, resp.Header.Get("Location"), string(body)}
}

func (p *phone) get(path string) page { return p.send(http.MethodGet, path, nil) }

func (p *phone) post(path string, fields ...string) page {
	form := url.Values{"token": {p.token}}
	for i := 0; i < len(fields); i += 2 {
		form.Set(fields[i], fields[i+1])
	}
	return p.send(http.MethodPost, path, form)
}

func (p *phone) challenge(path string) []byte {
	p.r.m.t.Helper()
	p.get(path)
	c, err := b64.DecodeString(p.post(path + "/challenge").body)
	if err != nil || len(c) != 32 {
		p.r.m.t.Fatalf("%s gave no challenge: %v", path, err)
	}
	return c
}

// pair makes a passkey and returns the words that the phone shows.
func (p *phone) pair(code string) page {
	p.r.m.t.Helper()
	made := p.key.Create(p.challenge("/pair"))
	return p.post("/pair", "code", code, "id", b64.EncodeToString(made.CredentialID), "client", b64.EncodeToString(made.ClientDataJSON),
		"auth", b64.EncodeToString(made.AuthenticatorData), "key", b64.EncodeToString(made.PublicKey))
}

func (p *phone) signIn() page {
	p.r.m.t.Helper()
	made, err := p.key.Get(p.challenge("/sign-in"))
	if err != nil {
		p.r.m.t.Fatal(err)
	}
	return p.post("/sign-in", "id", b64.EncodeToString(made.CredentialID), "client", b64.EncodeToString(made.ClientDataJSON),
		"auth", b64.EncodeToString(made.AuthenticatorData), "signature", b64.EncodeToString(made.Signature))
}

// paired is a phone that the user has paired and that has signed in.
func (r *running) paired() (p *phone, code string) {
	t := r.m.t
	t.Helper()
	code, err := r.ctl.StartPairing(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	p = r.phone()
	words := p.pair(code)
	at, err := r.ctl.Pairing(t.Context())
	if err != nil || words.code != http.StatusOK || at.Words == "" || at.Words != words.body || at.Open {
		t.Fatalf("the phone shows %+v, the computer %+v, %v", words, at, err)
	}
	if err := r.ctl.Confirm(t.Context(), at.ID); err != nil {
		t.Fatal(err)
	}
	if got := p.signIn(); got.code != http.StatusNoContent {
		t.Fatalf("sign-in: %+v", got)
	}
	return p, code
}

func lacks(t *testing.T, text string, words ...string) {
	t.Helper()
	for _, w := range slices.DeleteFunc(words, func(w string) bool { return w == "" }) {
		if strings.Contains(text, w) {
			t.Errorf("%q is in:\n%s", w, text)
		}
	}
}
