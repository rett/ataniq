package phoneapp

import (
	"io/fs"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestConfig(t *testing.T) {
	w := newWorld(t, nil)
	for _, c := range []struct {
		origin, rpID string
		ok           bool
	}{
		{testOrigin, testHost, true},
		{"https://box.example.test:8443", testHost, true},
		{testOrigin, "example.test", true},
		{"http://box.example.test", testHost, false},
		{"https://box.example.test/", testHost, false},
		{"https://box.example.test:443", testHost, false},
		{"https://box.example.test:", testHost, false},
		{"https://Box.example.test", testHost, false},
		{"https://me@box.example.test", testHost, false},
		{"https://192.0.2.1", "192.0.2.1", false},
		{"https://[2001:db8::1]", "2001:db8::1", false},
		{testOrigin, "", false},
		{testOrigin, "ox.example.test", false},
		{testOrigin, "other.test", false},
		{"", "", false},
	} {
		cfg := w.cfg
		cfg.Origin, cfg.RPID = c.origin, c.rpID
		if _, err := New(cfg); (err == nil) != c.ok {
			t.Errorf("New(%q, %q): %v", c.origin, c.rpID, err)
		}
	}
	cfg := w.cfg
	cfg.Keys = nil
	if _, err := New(cfg); err == nil {
		t.Error("a configuration without keys was taken")
	}
}

// pagesAndChanges are all addresses behind the sign-in.
var pagesAndChanges = []string{
	"GET /", "GET /question/0123456789abcdef0123456789abcdef", "GET /stop?agent=site", "POST /answer", "POST /stop",
	"POST /notices/on", "POST /notices/off", "POST /sign-out",
}

func TestNothingWithoutSignIn(t *testing.T) {
	w := newWorld(t, nil)
	p, _, _ := w.ask("notes", "Bash", `{"command":"secret-command"}`)
	good, _ := w.signedIn()
	for name, cookies := range map[string]map[string]string{
		"no cookie":        {},
		"a made-up cookie": {sessionCookie: strings.Repeat("A", 43)},
		"a short cookie":   {sessionCookie: "x"},
		"a visitor":        {visitorCookie: strings.Repeat("A", 43)},
	} {
		for _, to := range pagesAndChanges {
			method, path, _ := strings.Cut(to, " ")
			b := &browser{w: w, cookies: cookies, token: good.token}
			rec := b.send(request(method, path, b.form("id", p.ID, "digest", p.Digest, "answer", "allow", "agent", "site").Encode()))
			if rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/sign-in") {
				t.Errorf("%s with %s: %d to %q", to, name, rec.Code, rec.Header().Get("Location"))
			}
			if strings.Contains(rec.Body.String(), "secret-command") {
				t.Errorf("%s with %s shows a question", to, name)
			}
		}
	}
	if len(w.queue.List()) != 1 || len(w.agents.stopped) != 0 {
		t.Error("something happened without a sign-in")
	}
}

func TestOtherHostAndOrigin(t *testing.T) {
	w := newWorld(t, nil)
	b, _ := w.signedIn()
	p, _, _ := w.ask("notes", "Bash", `{"command":"true"}`)
	form := b.form("id", p.ID, "digest", p.Digest, "answer", "allow").Encode()
	for name, c := range map[string]struct {
		change func(*http.Request)
		code   int
	}{
		"another host":             {func(r *http.Request) { r.Host = "evil.test" }, http.StatusMisdirectedRequest},
		"the host with a port":     {func(r *http.Request) { r.Host += ":8443" }, http.StatusMisdirectedRequest},
		"a forwarded host":         {func(r *http.Request) { r.Host = "127.0.0.1"; r.Header.Set("X-Forwarded-Host", testHost) }, http.StatusMisdirectedRequest},
		"another origin":           {func(r *http.Request) { r.Header.Set("Origin", "https://evil.test") }, http.StatusForbidden},
		"the origin without TLS":   {func(r *http.Request) { r.Header.Set("Origin", "http://"+testHost) }, http.StatusForbidden},
		"the origin null":          {func(r *http.Request) { r.Header.Set("Origin", "null") }, http.StatusForbidden},
		"two origins":              {func(r *http.Request) { r.Header.Add("Origin", testOrigin) }, http.StatusForbidden},
		"another site":             {func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }, http.StatusForbidden},
		"a page beside this one":   {func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") }, http.StatusForbidden},
		"no origin and no site":    {func(r *http.Request) { r.Header.Del("Origin"); r.Header.Del("Sec-Fetch-Site") }, http.StatusForbidden},
		"no origin, from nowhere":  {func(r *http.Request) { r.Header.Del("Origin"); r.Header.Set("Sec-Fetch-Site", "none") }, http.StatusForbidden},
		"another kind of body":     {func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }, http.StatusUnsupportedMediaType},
		"no kind of body":          {func(r *http.Request) { r.Header.Del("Content-Type") }, http.StatusUnsupportedMediaType},
		"the same cookie twice":    {func(r *http.Request) { r.Header.Add("Cookie", sessionCookie+"="+strings.Repeat("A", 43)) }, http.StatusSeeOther},
		"a method that is not one": {func(r *http.Request) { r.Method = http.MethodPut }, http.StatusMethodNotAllowed},
	} {
		r := request(http.MethodPost, "/answer", form)
		c.change(r)
		if rec := b.send(r); rec.Code != c.code {
			t.Errorf("%s: %d, want %d", name, rec.Code, c.code)
		}
	}
	r := request(http.MethodGet, "/", "")
	r.Header.Set("Origin", "https://evil.test")
	if rec := b.send(r); rec.Code != http.StatusForbidden {
		t.Errorf("a page for another origin: %d", rec.Code)
	}
	if len(w.queue.List()) != 1 {
		t.Fatal("one of them answered the question")
	}
	// A browser can leave the origin out of its own form.
	r = request(http.MethodPost, "/answer", form)
	r.Header.Del("Origin")
	if rec := b.send(r); rec.Code != http.StatusSeeOther || len(w.queue.List()) != 0 {
		t.Errorf("the form of the page itself: %d", rec.Code)
	}
}

func TestTokenAndForm(t *testing.T) {
	w := newWorld(t, nil)
	b, key := w.signedIn()
	other := w.browser()
	other.signIn(key)
	other.get("/")
	visitor := w.browser()
	visitor.get("/sign-in")
	if other.token == b.token || visitor.token == b.token {
		t.Fatal("two sessions have one token")
	}
	p, _, _ := w.ask("notes", "Bash", `{"command":"true"}`)
	good := b.form("id", p.ID, "digest", p.Digest, "answer", "no")
	for name, token := range map[string]string{"none": "", "of another session": other.token, "of a visitor": visitor.token} {
		form := b.form("id", p.ID, "digest", p.Digest, "answer", "no", "token", token)
		if rec := b.send(request(http.MethodPost, "/answer", form.Encode())); rec.Code != http.StatusForbidden {
			t.Errorf("token %s: %d", name, rec.Code)
		}
	}
	for name, c := range map[string]struct {
		body string
		code int
	}{
		"a token in the address": {"id=" + p.ID, http.StatusForbidden},
		"a field twice":          {good.Encode() + "&answer=allow", http.StatusBadRequest},
		"a broken form":          {good.Encode() + "&%zz=1", http.StatusBadRequest},
		"a large form":           {good.Encode() + "&x=" + strings.Repeat("x", maxBody), http.StatusRequestEntityTooLarge},
	} {
		if rec := b.send(request(http.MethodPost, "/answer?token="+url.QueryEscape(b.token), c.body)); rec.Code != c.code {
			t.Errorf("%s: %d, want %d", name, rec.Code, c.code)
		}
	}
	if len(w.queue.List()) != 1 {
		t.Fatal("one of them answered the question")
	}
	// After a restart nothing of before is good.
	w.restart()
	if rec := b.send(request(http.MethodPost, "/answer", good.Encode())); rec.Header().Get("Location") != "/sign-in?done=again" {
		t.Errorf("after a restart: %d %s", rec.Code, rec.Header())
	}
}

// Every answer has the headers, also a refusal, and no page has a script, a
// style or an address of its own in it.
func TestHeaders(t *testing.T) {
	w := newWorld(t, nil)
	b, _ := w.signedIn()
	p, _, _ := w.ask("notes", "Bash", `{"command":"true"}`)
	if _, err := w.app.StartPairing(); err != nil {
		t.Fatal(err)
	}
	visitor := w.browser()
	inline := regexp.MustCompile(`(?i)<script>|<style|style=|\son[a-z]+=|javascript:|https?://|<iframe|<base`)
	for _, c := range []struct {
		b    *browser
		path string
		code int
	}{
		{b, "/", 200}, {b, "/question/" + p.ID, 200}, {b, "/question/none", 200}, {b, "/stop?agent=site", 200},
		{visitor, "/sign-in", 200}, {visitor, "/pair", 200}, {visitor, "/", 303}, {visitor, "/nothing", 404}, {visitor, "/answer", 405},
		{visitor, "/app.js", 200}, {visitor, "/app.css", 200}, {visitor, "/sw.js", 200}, {visitor, "/app.webmanifest", 200}, {visitor, "/icon-180.png", 200},
	} {
		rec := c.b.get(c.path)
		if rec.Code != c.code {
			t.Errorf("%s: %d, want %d", c.path, rec.Code, c.code)
		}
		for name, value := range headers {
			got := rec.Header().Get(name)
			if name == "Permissions-Policy" && (c.path == "/sign-in" || c.path == "/pair") {
				continue
			}
			if got != value {
				t.Errorf("%s: %s is %q", c.path, name, got)
			}
		}
		if strings.Contains(rec.Header().Get("Content-Type"), "html") && inline.MatchString(rec.Body.String()) {
			t.Errorf("%s has %q in it", c.path, inline.FindString(rec.Body.String()))
		}
		for _, cookie := range rec.Result().Cookies() {
			if !strings.HasPrefix(cookie.Name, "__Host-") || !cookie.Secure || !cookie.HttpOnly ||
				cookie.SameSite != http.SameSiteStrictMode || cookie.Path != "/" || cookie.Domain != "" {
				t.Errorf("%s: the cookie %s", c.path, cookie)
			}
		}
	}
	if got := visitor.get("/sign-in").Header().Get("Permissions-Policy"); !strings.HasPrefix(got, "publickey-credentials-create=(), publickey-credentials-get=(self)") {
		t.Errorf("sign-in: %s", got)
	}
	if got := visitor.get("/pair").Header().Get("Permissions-Policy"); !strings.HasPrefix(got, "publickey-credentials-create=(self), publickey-credentials-get=()") {
		t.Errorf("pair: %s", got)
	}
}

// The scripts use nothing that makes markup or code out of text.
func TestScripts(t *testing.T) {
	sink := regexp.MustCompile(`innerHTML|outerHTML|insertAdjacentHTML|document\.write|eval\(|new Function|importScripts|https?://|localStorage|sessionStorage`)
	node, noNode := exec.LookPath("node")
	for _, name := range []string{"app.js", "sw.js"} {
		src, err := fs.ReadFile(files, "assets/"+name)
		if err != nil {
			t.Fatal(err)
		}
		if found := sink.Find(src); found != nil {
			t.Errorf("%s uses %s", name, found)
		}
		if noNode == nil {
			if out, err := exec.Command(node, "--check", "assets/"+name).CombinedOutput(); err != nil {
				t.Errorf("%s: %v\n%s", name, err, out)
			}
		}
	}
}

// What a proxy says of a visitor goes to the log in quotes, and nowhere else.
func TestForwardedAddress(t *testing.T) {
	w := newWorld(t, nil)
	b := w.browser()
	c := b.challenge("/sign-in")
	made, err := authenticator(t).Get(c)
	if err != nil {
		t.Fatal(err)
	}
	r := request(http.MethodPost, "/sign-in", b.form("id", b64.EncodeToString(made.CredentialID), "client", b64.EncodeToString(made.ClientDataJSON),
		"auth", b64.EncodeToString(made.AuthenticatorData), "signature", b64.EncodeToString(made.Signature)).Encode())
	r.Header.Set("X-Forwarded-For", "192.0.2.9\nsigned in with the passkey 00"+strings.Repeat("9", 500))
	r.Header.Set("Tailscale-User-Login", "owner@example.test")
	r.Header.Set("Remote-User", "owner")
	if rec := b.send(r); rec.Code != http.StatusForbidden {
		t.Errorf("a header signed somebody in: %d", rec.Code)
	}
	if got := w.logText(); !strings.Contains(got, `"192.0.2.9\nsigned`) || strings.Contains(got, "\n") || len(got) > 250 {
		t.Errorf("the log: %q", got)
	}
}

func TestLimits(t *testing.T) {
	w := newWorld(t, nil)
	try := func(path string, most int) {
		b := w.browser()
		b.get("/sign-in")
		for i := range most + 1 {
			r := request(http.MethodPost, path, b.form().Encode())
			r.Header.Set("X-Forwarded-For", strings.Repeat("1", i%9+1)) // another address each time does not help
			if rec := b.send(r); (rec.Code == http.StatusTooManyRequests) != (i == most) {
				t.Fatalf("%s, try %d: %d", path, i+1, rec.Code)
			}
		}
	}
	try("/sign-in/challenge", w.app.signIns.most)
	try("/pair/challenge", w.app.pairs.most)
	w.pass(time.Minute)
	try("/sign-in", w.app.signIns.most)
	w.pass(codeLife)
	try("/pair", w.app.pairs.most)
}
