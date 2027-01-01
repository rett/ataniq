package main

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/agentegress/ownsocket"
	"ataniq/internal/approval/seatkeys"
	"ataniq/internal/asklink"
	"ataniq/internal/localagent"
	"ataniq/internal/localask"
	"ataniq/internal/phonectl"
)

var testSettings = phonectl.Settings{Origin: testOrigin, Port: 8450}

const canary = "canary-text-of-the-agent"

// ask asks in the name of an agent, as its network helper does.
func (r *running) ask(agent string) <-chan string {
	got := make(chan string, 1)
	go func() {
		answer, _ := asklink.Ask(r.m.t.Context(), r.m.places.Ask, agent,
			[]byte(`{"hook_event_name":"PermissionRequest","tool_name":"Bash","tool_input":{"command":"`+canary+`"}}`))
		got <- string(answer)
	}()
	return got
}

func (r *running) open(n int) {
	r.m.t.Helper()
	for end := time.Now().Add(patience); ; time.Sleep(5 * time.Millisecond) {
		s, err := r.ctl.State(r.m.t.Context())
		if err != nil {
			r.m.t.Fatal(err)
		}
		if s.Open == n {
			return
		}
		if time.Now().After(end) {
			r.m.t.Fatalf("%d questions are open, want %d", s.Open, n)
		}
	}
}

func answerOf(t *testing.T, got <-chan string) string {
	t.Helper()
	select {
	case a := <-got:
		return a
	case <-time.After(patience):
		t.Fatal("no answer")
		return ""
	}
}

// The whole way: set up, pair, ask, answer, forget, end and start again.
func TestService(t *testing.T) {
	m := newMachine(t, "notes", "site")
	m.setUp(testSettings)
	m.units.run(agentUnit("notes"), jobUnit("notes"), agentUnit("site"))
	r := m.start()
	if r.address != "tcp4 127.0.0.1:8450" {
		t.Errorf("it listens on %q", r.address)
	}
	p, code := r.paired()
	s, err := r.ctl.State(t.Context())
	if err != nil || s.Version != version || s.Origin != testOrigin || s.Notices || len(s.Phones) != 1 || time.Since(s.Phones[0].Paired) > time.Hour {
		t.Errorf("the state: %+v, %v", s, err)
	}

	home := p.get("/").body
	for _, w := range []string{"working on a job", "Stop site", "No job has run yet."} {
		if !strings.Contains(home, w) {
			t.Errorf("the list does not say %q:\n%s", w, home)
		}
	}
	got := r.ask("notes")
	r.open(1)
	home = p.get("/").body
	_, id, _ := strings.Cut(home, `href="/question/`)
	id, _, _ = strings.Cut(id, `"`)
	question := p.get("/question/" + id).body
	_, digest, _ := strings.Cut(question, `name="digest" value="`)
	digest, _, _ = strings.Cut(digest, `"`)
	if !strings.Contains(question, canary) || !strings.Contains(question, "Run a command") {
		t.Errorf("the question: %s", question)
	}
	if a := p.post("/answer", "id", id, "digest", digest, "answer", "allow"); a.location != "/?done=allow" {
		t.Errorf("the answer: %+v", a)
	}
	if a := answerOf(t, got); a != string(localask.Allowed.JSON()) {
		t.Errorf("the agent got %s", a)
	}

	if a := p.post("/stop", "agent", "site"); a.location != "/?done=stopped" {
		t.Errorf("the stop: %+v", a)
	}
	if did := strings.Join(m.units.take(), " "); did != "ataniq-job-site.service ataniq-agent-site.service ataniq-egress-site.service" {
		t.Errorf("stopped are %s", did)
	}

	// A phone that is forgotten is out at once.
	other, _ := r.paired()
	if err := r.ctl.Forget(t.Context(), s.Phones[0].ID); err != nil {
		t.Error(err)
	}
	if a := p.get("/"); a.location != "/sign-in" {
		t.Errorf("the forgotten phone got %+v", a)
	}
	if a := p.signIn(); a.code != http.StatusForbidden {
		t.Errorf("the forgotten phone signed in: %+v", a)
	}
	if a := other.get("/"); a.code != http.StatusOK {
		t.Errorf("the other phone got %+v", a)
	}
	if err := r.ctl.Forget(t.Context(), "0011223344556677"); err == nil || !strings.Contains(err.Error(), "no such phone") {
		t.Errorf("forgetting nobody: %v", err)
	}

	// The end takes back what is open. That is no decision.
	got = r.ask("notes")
	r.open(1)
	if c := r.stop(); c != exitOK {
		t.Errorf("status %d", c)
	}
	if a := answerOf(t, got); a != string(localask.NoDecision.JSON()) {
		t.Errorf("at the end the agent got %s", a)
	}
	for _, socket := range []string{filepath.Join(m.places.Ask, asklink.SocketName), filepath.Join(m.places.Control, phonectl.SocketName)} {
		if _, err := os.Lstat(socket); !os.IsNotExist(err) {
			t.Errorf("%s is left: %v", socket, err)
		}
	}
	files, err := os.ReadDir(m.places.State)
	if err != nil || len(files) == 0 {
		t.Fatal(err)
	}
	for _, f := range files {
		if info, err := f.Info(); err != nil || info.Mode() != 0o600 {
			t.Errorf("%s: %v, %v", f.Name(), info, err)
		}
	}

	r = m.start()
	if s, err := r.ctl.State(t.Context()); err != nil || len(s.Phones) != 1 {
		t.Errorf("after a new start: %+v, %v", s, err)
	}
	// The sessions are only in memory.
	again := r.phone()
	again.key, again.cookies = other.key, other.cookies
	if a := again.get("/"); a.location != "/sign-in" {
		t.Errorf("a session from before the start: %+v", a)
	}
	if a := again.signIn(); a.code != http.StatusNoContent {
		t.Errorf("sign-in after a new start: %+v", a)
	}
	secrets := []string{canary, "command", code, p.token, other.token, digest}
	for _, c := range []map[string]string{p.cookies, other.cookies, again.cookies} {
		for _, v := range c {
			secrets = append(secrets, v)
		}
	}
	lacks(t, m.log.String(), secrets...)
}

func TestPairingOnTheComputer(t *testing.T) {
	m := newMachine(t)
	m.setUp(testSettings)
	r := m.start()
	p := r.phone()
	if a := p.pair2("ABCDEFGHJKMNPQRSTVWX"); a.code != http.StatusForbidden {
		t.Errorf("without a pairing: %+v", a)
	}

	// The user says that the words differ.
	code, err := r.ctl.StartPairing(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if at, err := r.ctl.Pairing(t.Context()); err != nil || !at.Open || at.Words != "" || at.ID != "" {
		t.Errorf("before a phone comes: %+v, %v", at, err)
	}
	p.pair(code)
	at, err := r.ctl.Pairing(t.Context())
	if err != nil || at.ID == "" {
		t.Fatalf("%+v, %v", at, err)
	}
	if err := r.ctl.Confirm(t.Context(), strings.Repeat("0", 16)); err == nil || !strings.Contains(err.Error(), "start a new one") {
		t.Errorf("a yes to another key: %v", err)
	}
	if err := r.ctl.Reject(t.Context()); err != nil {
		t.Error(err)
	}
	if err := r.ctl.Confirm(t.Context(), at.ID); err == nil {
		t.Error("a yes after the no was taken")
	}
	if a := p.signIn(); a.code != http.StatusForbidden {
		t.Errorf("the refused phone signed in: %+v", a)
	}

	// A no also closes a code that nobody has used.
	if code, err = r.ctl.StartPairing(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := r.ctl.Reject(t.Context()); err != nil {
		t.Error(err)
	}
	if a := p.pair2(code); a.code != http.StatusForbidden {
		t.Errorf("a closed code: %+v", a)
	}
	if s, err := r.ctl.State(t.Context()); err != nil || len(s.Phones) != 0 {
		t.Errorf("phones without a yes: %+v, %v", s, err)
	}
	if _, err := r.ctl.TestNotice(t.Context()); err == nil || !strings.Contains(err.Error(), "turned off") {
		t.Errorf("a test notice with notices off: %v", err)
	}
	lacks(t, m.log.String(), code, at.Words)
}

// pair2 is pair for a phone that gets no challenge, because no pairing is open.
func (p *phone) pair2(code string) page {
	p.get("/sign-in") // for a token
	made := p.key.Create(make([]byte, 32))
	return p.post("/pair", "code", code, "id", b64.EncodeToString(made.CredentialID), "client", b64.EncodeToString(made.ClientDataJSON),
		"auth", b64.EncodeToString(made.AuthenticatorData), "key", b64.EncodeToString(made.PublicKey))
}

func TestNotices(t *testing.T) {
	m := newMachine(t, "notes")
	on := testSettings
	on.Notices = true
	m.setUp(on)
	sent := make(chan *http.Request, 10)
	m.push = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		sent <- r
		if strings.HasSuffix(r.URL.Path, "lost") {
			return nil, errors.New("no way to " + r.URL.Host)
		}
		return &http.Response{StatusCode: http.StatusCreated, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
	})}
	r := m.start()
	if n, err := r.ctl.TestNotice(t.Context()); err != nil || n != (phonectl.Test{}) {
		t.Errorf("without a phone: %+v, %v", n, err)
	}
	p, _ := r.paired()
	p.get("/")
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	const address = "https://web.push.apple.com/secret-address"
	for _, end := range []string{"", "-lost"} {
		if a := p.post("/notices/on", "endpoint", address+end, "p256dh", b64.EncodeToString(key.PublicKey().Bytes()),
			"auth", b64.EncodeToString(make([]byte, 16))); a.code != http.StatusNoContent {
			t.Fatalf("notices on: %+v", a)
		}
	}
	if n, err := r.ctl.TestNotice(t.Context()); err != nil || n != (phonectl.Test{Phones: 2, Taken: 1}) {
		t.Errorf("a test notice: %+v, %v", n, err)
	}
	<-sent
	<-sent
	r.ask("notes")
	select {
	case n := <-sent:
		body, _ := io.ReadAll(n.Body)
		if n.Header.Get("Topic") != "questions" || bytes.Contains(body, []byte(canary)) {
			t.Errorf("the notice has the topic %q", n.Header.Get("Topic"))
		}
	case <-time.After(patience):
		t.Fatal("a question brought no notice")
	}
	s, err := r.ctl.State(t.Context())
	if err != nil || !s.Notices || len(s.Phones) != 1 {
		t.Fatalf("%+v, %v", s, err)
	}
	file := filepath.Join(m.places.State, subscriptions)
	if b, err := os.ReadFile(file); err != nil || !bytes.Contains(b, []byte(address)) {
		t.Errorf("the file of the addresses: %s, %v", b, err)
	}
	if err := r.ctl.Forget(t.Context(), s.Phones[0].ID); err != nil {
		t.Error(err)
	}
	if b, err := os.ReadFile(file); err != nil || bytes.Contains(b, []byte(address)) {
		t.Errorf("a forgotten phone is left in %s, %v", b, err)
	}
	r.stop()
	lacks(t, m.log.String(), "secret-address", canary)
}

func TestRefusals(t *testing.T) {
	m := newMachine(t, "notes")
	p := m.process()
	m.refused(p, "not set up", "ataniq phone setup")
	if _, err := os.Lstat(m.places.State); !os.IsNotExist(err) {
		t.Errorf("a refusal made the folder: %v", err)
	}
	m.setUp(testSettings)

	root := p
	root.uid = 0
	m.refused(root, "not run as root")
	taken := p
	taken.listen = func(string, string) (net.Listener, error) { return nil, os.NewSyscallError("bind", unix.EADDRINUSE) }
	m.refused(taken, "the port 8450")

	if err := os.Chmod(m.places.State, 0o755); err != nil {
		t.Fatal(err)
	}
	m.refused(p, "chmod 0700")
	if err := os.Chmod(m.places.State, 0o700); err != nil {
		t.Fatal(err)
	}
	keys := filepath.Join(m.places.State, seatkeys.KeysFileName)
	if err := os.WriteFile(keys, []byte("not a list\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.refused(p, "the list of the phones")
	if b, err := os.ReadFile(keys); err != nil || string(b) != "not a list\n" {
		t.Errorf("a damaged list was changed: %q, %v", b, err)
	}
	if err := os.Remove(keys); err != nil {
		t.Fatal(err)
	}

	r := m.start()
	m.refused(p, "another ataniq-phone already runs")
	if _, err := r.ctl.State(t.Context()); err != nil {
		t.Errorf("the first service after a second one: %v", err)
	}
}

// The service leaves it to the store of the agents that none works where the keys
// of the phone are.
func TestNoAgentInThePhonesFolder(t *testing.T) {
	m := newMachine(t)
	m.env["XDG_STATE_HOME"] = m.env["HOME"] + "/state" // without a dot, which alone is refused
	var err error
	if m.places, err = phonectl.FindPlaces(m.getenv); err != nil {
		t.Fatal(err)
	}
	m.setUp(testSettings)
	below := filepath.Join(m.places.State, "below")
	if err := os.Mkdir(below, 0o700); err != nil {
		t.Fatal(err)
	}
	s, err := localagent.Open(func(name string) string {
		if name == "XDG_RUNTIME_DIR" {
			return "/nonexistent" // as in newMachine
		}
		return m.env[name]
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, folder := range []string{below, m.places.State, filepath.Dir(m.places.State)} {
		if _, err := s.New("notes", folder, localagent.Tools{Bwrap: "/nonexistent/bwrap", Probe: "/nonexistent/probe"}); err == nil ||
			!strings.Contains(err.Error(), "the folder of Ataniq's own files") {
			t.Errorf("an agent in %s: %v", folder, err)
		}
	}
}

// What a page panics with can be an agent's text.
func TestWebServerLogHasNoText(t *testing.T) {
	log := &buffer{}
	ctx, cancel := context.WithCancel(context.Background())
	socket := filepath.Join(shortFolder(t), "web")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- serveHTTP(ctx, l, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(canary) }), logger(log))
	}()
	c, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(c, "GET / HTTP/1.1\r\nHost: x\r\n\r\n")
	io.ReadAll(c)
	c.Close()
	cancel()
	if err := <-done; err != nil {
		t.Error(err)
	}
	if got := log.String(); got != "ataniq-phone: the web server had trouble with a request\n" {
		t.Errorf("the log: %q", got)
	}
}

func TestLogIsOneLine(t *testing.T) {
	log := &buffer{}
	logger(log)("one\ntwo\x1b[2J\u202e")
	if got := log.String(); got != "ataniq-phone: one?two?[2J?\n" {
		t.Errorf("the log: %q", got)
	}
}

func TestCommandLine(t *testing.T) {
	for _, c := range []struct {
		args        []string
		code        int
		out, errout string
	}{
		{[]string{"--help"}, exitOK, "Usage:", ""},
		{[]string{"--version"}, exitOK, "ataniq-phone " + version + "\n", ""},
		{[]string{"--port", "80"}, exitUsage, "", "takes nothing"},
		{[]string{canary}, exitUsage, "", "takes nothing"},
		{[]string{""}, exitUsage, "", "takes nothing"},
	} {
		var out, errout bytes.Buffer
		code := run(t.Context(), c.args, process{out: &out, errout: &errout})
		if code != c.code || !strings.HasPrefix(out.String(), c.out) || !strings.Contains(errout.String(), c.errout) {
			t.Errorf("%q: %d, %q, %q", c.args, code, &out, &errout)
		}
		lacks(t, errout.String(), canary)
	}
}

// The real program, its real port and real signals.
func TestSignals(t *testing.T) {
	m := newMachine(t)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := testSettings
	s.Port = l.Addr().(*net.TCPAddr).Port
	l.Close()
	m.setUp(s)
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGKILL, syscall.SIGTERM} {
		ctx, cancel := context.WithTimeout(context.Background(), 2*patience)
		c := exec.CommandContext(ctx, os.Args[0])
		c.Env = []string{asCommand + "=1", "HOME=" + m.env["HOME"], "XDG_RUNTIME_DIR=" + m.env["XDG_RUNTIME_DIR"]}
		log := &buffer{}
		c.Stderr = log
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		client := phonectl.NewClient(m.places.Control)
		for end := time.Now().Add(patience); ; time.Sleep(10 * time.Millisecond) {
			if _, err = client.State(ctx); err == nil || time.Now().After(end) {
				break
			}
		}
		if err != nil {
			t.Errorf("%v: no service: %v", sig, err)
		}
		c.Process.Signal(sig)
		c.Wait()
		if code := c.ProcessState.ExitCode(); sig != syscall.SIGKILL && (code != exitOK || !strings.HasSuffix(log.String(), "ataniq-phone: ended\n")) {
			t.Errorf("%v: status %d, log %q", sig, code, log)
		}
		cancel()
	}
}

// Whatever is sent to the socket for the questions, no answer to one comes from
// there, and the link of the computer does not take one either.
func TestNoAnswerFromTheSockets(t *testing.T) {
	m := newMachine(t, "notes")
	m.setUp(testSettings)
	r := m.start()
	got := r.ask("notes")
	r.open(1)
	p, _ := r.paired()
	_, id, _ := strings.Cut(p.get("/").body, `href="/question/`)
	id, _, _ = strings.Cut(id, `"`)
	for folder, name := range map[string]string{m.places.Ask: asklink.SocketName, m.places.Control: phonectl.SocketName} {
		for _, text := range []string{
			"POST /answer HTTP/1.1\r\nHost: " + testHost + "\r\nContent-Length: 0\r\n\r\n",
			"ataniq-phone-control/1\n\x00\x00\x00\x11" + `{"call":"answer"}`,
			"ataniq-phone-control/1\n\x00\x00\x00\x39" + `{"call":"answer","id":"` + id + `"}`,
		} {
			c, err := ownsocket.Dial(t.Context(), folder, name)
			if err != nil {
				t.Fatal(err)
			}
			c.SetDeadline(time.Now().Add(patience))
			io.WriteString(c, text)
			c.CloseWrite()
			b, _ := io.ReadAll(c)
			c.Close()
			lacks(t, string(b), canary, "allow")
		}
	}
	r.open(1)
	// A stranger at the port gets no further than to the sign-in.
	stranger := r.phone()
	stranger.get("/sign-in")
	for _, path := range []string{"/", "/question/" + id, "/stop?agent=notes"} {
		if a := stranger.get(path); a.location != "/sign-in" {
			t.Errorf("a stranger at %s: %+v", path, a)
		}
	}
	if a := stranger.post("/answer", "id", id, "answer", "allow"); a.location != "/sign-in?done=again" {
		t.Errorf("a stranger's answer: %+v", a)
	}
	r.open(1)
	r.stop()
	if a := answerOf(t, got); a != string(localask.NoDecision.JSON()) {
		t.Errorf("the agent got %s", a)
	}
}
