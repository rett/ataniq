package phoneapp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/approval/seatkeys"
	"ataniq/internal/approval/webauthntest"
	"ataniq/internal/localask"
	"ataniq/internal/localjobs"
	"ataniq/internal/webpush"
)

const (
	testOrigin = "https://box.example.test"
	testHost   = "box.example.test"
)

// fakeAgents are agents in memory.
type fakeAgents struct {
	mu      sync.Mutex
	list    []Agent
	results []Result
	stopped []string
	err     error
}

func (f *fakeAgents) List(context.Context) ([]Agent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Agent(nil), f.list...), f.err
}

func (f *fakeAgents) Results(context.Context) ([]Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Result(nil), f.results...), f.err
}

func (f *fakeAgents) Stop(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if name == "stuck" {
		return errors.New("it does not stop")
	}
	if name == "slow" {
		for i := range f.list {
			if f.list[i].Name == name {
				f.list[i].State = Stopping
			}
		}
		return fmt.Errorf("%w (too late)", ErrStopping)
	}
	f.stopped = append(f.stopped, name)
	for i := range f.list {
		if f.list[i].Name == name {
			f.list[i].State = Asleep
		}
	}
	return nil
}

// world is an app with everything around it, and a clock that stands still.
type world struct {
	t      testing.TB
	app    *App
	cfg    Config
	queue  *localask.Queue
	agents *fakeAgents
	keys   *seatkeys.KeyFile

	keysPath string

	mu   sync.Mutex
	now  time.Time
	gaps []chan time.Time // what After gave
	logs []string
}

func newWorld(t testing.TB, notices *Notices) *world {
	t.Helper()
	w := &world{t: t, now: time.Date(2030, 5, 6, 7, 0, 0, 0, time.UTC), agents: &fakeAgents{
		list: []Agent{{Name: "notes", State: Working, Job: "Read inbox/ and write today.md"}, {Name: "site", State: Running}, {Name: "books"}},
	}}
	dir := filepath.Join(t.TempDir(), "keys")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var err error
	w.keysPath = filepath.Join(dir, seatkeys.KeysFileName)
	if w.keys, err = seatkeys.OpenKeys(w.keysPath); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.keys.Close() })
	clock := localask.Clock{
		Now: func() time.Time {
			w.mu.Lock()
			defer w.mu.Unlock()
			return w.now
		},
		After: func(time.Duration) <-chan time.Time {
			w.mu.Lock()
			defer w.mu.Unlock()
			c := make(chan time.Time, 1)
			w.gaps = append(w.gaps, c)
			return c
		},
	}
	w.queue = localask.NewQueue(clock)
	w.cfg = Config{
		Origin: testOrigin, RPID: testHost, Questions: w.queue, Agents: w.agents, Keys: w.keys, Clock: clock, Notices: notices,
		Log: func(line string) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.logs = append(w.logs, line)
		},
	}
	w.app = w.restart()
	return w
}

// restart makes a new app with the same surroundings.
func (w *world) restart() *App {
	w.t.Helper()
	a, err := New(w.cfg)
	if err != nil {
		w.t.Fatal(err)
	}
	w.app = a
	return a
}

func (w *world) pass(d time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.now = w.now.Add(d)
}

func (w *world) logText() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return strings.Join(w.logs, "\n")
}

// ask puts a question of agent into the queue and returns it as it waits. end
// withdraws it, and result gives what the agent gets.
func (w *world) ask(agent, tool, input string) (p localask.Pending, end func(), result <-chan localask.Result) {
	w.t.Helper()
	q, err := localask.Parse(strings.NewReader(fmt.Sprintf(
		`{"hook_event_name":"PermissionRequest","cwd":"/work/%s","tool_name":%q,"tool_input":%s}`, agent, tool, input)))
	if err != nil {
		w.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	w.t.Cleanup(cancel)
	before := len(w.queue.List())
	changed := w.queue.Changed()
	c := make(chan localask.Result, 1)
	go func() { c <- w.queue.Ask(ctx, agent, q) }()
	<-changed
	list := w.queue.List()
	if len(list) != before+1 {
		w.t.Fatalf("%d questions wait, want %d", len(list), before+1)
	}
	return list[len(list)-1], cancel, c
}

// browser keeps the cookies of one visitor and sends what a browser sends.
type browser struct {
	w       *world
	cookies map[string]string
	token   string // of the page shown last
}

func (w *world) browser() *browser { return &browser{w: w, cookies: map[string]string{}} }

func (b *browser) send(r *http.Request) *httptest.ResponseRecorder {
	for name, value := range b.cookies {
		r.AddCookie(&http.Cookie{Name: name, Value: value})
	}
	rec := httptest.NewRecorder()
	b.w.app.ServeHTTP(rec, r)
	for _, c := range rec.Result().Cookies() {
		if c.MaxAge < 0 {
			delete(b.cookies, c.Name)
		} else {
			b.cookies[c.Name] = c.Value
		}
	}
	return rec
}

func request(method, path, body string) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Host = testHost
	if method == http.MethodPost {
		r.Header.Set("Origin", testOrigin)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	return r
}

var tokenInPage = regexp.MustCompile(`(?:name="token" value|data-token)="([^"]+)"`)

func (b *browser) get(path string) *httptest.ResponseRecorder {
	rec := b.send(request(http.MethodGet, path, ""))
	if m := tokenInPage.FindStringSubmatch(rec.Body.String()); m != nil {
		b.token = strings.ReplaceAll(m[1], "&#43;", "+")
	}
	return rec
}

// post sends a form with the token of the last page. Fields are name, value, ...
func (b *browser) post(path string, fields ...string) *httptest.ResponseRecorder {
	return b.send(request(http.MethodPost, path, b.form(fields...).Encode()))
}

func (b *browser) form(fields ...string) url.Values {
	form := url.Values{"token": {b.token}}
	for i := 0; i < len(fields); i += 2 {
		form.Set(fields[i], fields[i+1])
	}
	return form
}

func authenticator(t testing.TB) *webauthntest.Authenticator {
	t.Helper()
	key, err := webauthntest.New(testHost, testOrigin)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// challenge opens the page and asks for a challenge.
func (b *browser) challenge(page string) []byte {
	b.w.t.Helper()
	b.get(page)
	rec := b.post(page + "/challenge")
	c, err := b64.DecodeString(rec.Body.String())
	if rec.Code != http.StatusOK || err != nil || len(c) != 32 {
		b.w.t.Fatalf("%s/challenge: %d %q", page, rec.Code, rec.Body)
	}
	return c
}

func (b *browser) sendPair(code string, made webauthntest.Registration) *httptest.ResponseRecorder {
	return b.post("/pair", "code", code, "id", b64.EncodeToString(made.CredentialID), "client", b64.EncodeToString(made.ClientDataJSON),
		"auth", b64.EncodeToString(made.AuthenticatorData), "key", b64.EncodeToString(made.PublicKey))
}

func (b *browser) sendSignIn(made webauthntest.Assertion) *httptest.ResponseRecorder {
	return b.post("/sign-in", "id", b64.EncodeToString(made.CredentialID), "client", b64.EncodeToString(made.ClientDataJSON),
		"auth", b64.EncodeToString(made.AuthenticatorData), "signature", b64.EncodeToString(made.Signature))
}

func (b *browser) signIn(key *webauthntest.Authenticator) *httptest.ResponseRecorder {
	b.w.t.Helper()
	made, err := key.Get(b.challenge("/sign-in"))
	if err != nil {
		b.w.t.Fatal(err)
	}
	return b.sendSignIn(made)
}

// paired pairs a phone with key and says yes on the computer.
func (w *world) paired(key *webauthntest.Authenticator) {
	w.t.Helper()
	code, err := w.app.StartPairing()
	if err != nil {
		w.t.Fatal(err)
	}
	b := w.browser()
	if rec := b.sendPair(code, key.Create(b.challenge("/pair"))); rec.Code != http.StatusOK {
		w.t.Fatalf("pair: %d %s", rec.Code, rec.Body)
	}
	if err := w.app.ConfirmPairing(w.app.Pairing().ID); err != nil {
		w.t.Fatal(err)
	}
}

// signedIn returns a browser with a session, and its key.
func (w *world) signedIn() (*browser, *webauthntest.Authenticator) {
	w.t.Helper()
	key := authenticator(w.t)
	w.paired(key)
	b := w.browser()
	if rec := b.signIn(key); rec.Code != http.StatusNoContent {
		w.t.Fatalf("sign-in: %d %s", rec.Code, rec.Body)
	}
	b.get("/")
	return b, key
}

// TestLook serves the app with made-up agents and questions, to look at the
// pages in a browser of this machine:
//
//	ATANIQ_PHONE_LOOK=127.0.0.1:8099 sh scripts/go-tool.sh test -count=1 -timeout=0 -v -run TestLook ./internal/phoneapp/
func TestLook(t *testing.T) {
	addr := os.Getenv("ATANIQ_PHONE_LOOK")
	if addr == "" {
		t.Skip("only for looking at the pages by hand")
	}
	key, err := webpush.GenerateVAPIDKey()
	if err != nil {
		t.Fatal(err)
	}
	// No push leaves this machine.
	client := &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) { return nil, errors.New("no network here") })}
	w := newWorld(t, &Notices{File: filepath.Join(t.TempDir(), "phones.json"), Key: key, Subject: "mailto:nobody@example.test", Client: client})
	w.app.cfg.Clock.Now = time.Now
	w.now = time.Now()
	// A browser takes a passkey and a secure cookie from this name without TLS.
	_, port, _ := strings.Cut(addr, ":")
	w.app.host, w.app.cfg.RPID = "localhost:"+port, "localhost"
	w.app.cfg.Origin = "http://" + w.app.host

	w.agents.results = []Result{
		{Agent: "notes", Run: localjobs.Run{End: w.now.Add(-2 * time.Hour), Outcome: localjobs.Done, Text: "Wrote today.md.\nThree mails need an answer."}},
		{Agent: "site", Run: localjobs.Run{End: w.now.Add(-30 * time.Hour), Outcome: localjobs.TimeLimit}},
	}
	w.ask("notes", "Bash", `{"command":"rm -r build && make site","description":"Build the site again"}`)
	w.ask("site", "Write", `{"file_path":"/work/site/index.html","content":"`+strings.Repeat("a long page ", 6000)+`"}`)
	w.ask("site", "Write", `{"file_path":"/work/site/list.txt","content":"`+strings.Repeat(`one of very many lines\n`, 2700)+`the end"}`)
	w.ask("site", "Bash", `{"command":"`+strings.Repeat(`echo one of many lines\n`, 60)+`echo \u202e<b>end</b>"}`)
	w.ask("books", "Bash", `{"command":"`+strings.Repeat("x", 70000)+`"}`)

	srv := &http.Server{Addr: addr, Handler: w.app, ReadHeaderTimeout: 5 * time.Second}
	code, err := w.app.StartPairing()
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for w.app.Pairing().ID == "" {
			time.Sleep(200 * time.Millisecond)
		}
		t.Log("the words:", w.app.Pairing().Words)
		if err := w.app.ConfirmPairing(w.app.Pairing().ID); err != nil {
			t.Error(err)
		}
	}()
	t.Logf("open http://%s/pair#%s", w.app.host, code)
	t.Fatal(srv.ListenAndServe())
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
