package phoneapp

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"ataniq/internal/approval/credkind"
	"ataniq/internal/approval/seatkeys"
	"ataniq/internal/approval/seatpair"
	"ataniq/internal/localask"
	"ataniq/internal/localjobs"
)

// maxBody is the most bytes of a request body. The largest is a registration.
const maxBody = 16 << 10

// Questions is the part of a *localask.Queue that the app uses.
type Questions interface {
	List() []localask.Pending
	Answer(id, digest string, allow bool, who string) error
	History() []localask.Decided
	Changed() <-chan struct{}
}

// Who is the name under which the app answers a question.
const Who = "phone"

// State is what an agent is doing.
type State int

const (
	Asleep State = iota
	Running
	Working  // on a job
	Stopping // asked to end, and not at its end yet
)

// canStop says that there is something to stop.
func (s State) canStop() bool { return s == Running || s == Working }

// ErrStopping is for a stop that goes on after the time that the app waits.
var ErrStopping = errors.New("it is still being stopped")

// Agent is an agent as the list shows it.
type Agent struct {
	Name  string
	State State
	Job   string // what it works on, if State is Working
}

// Result is how the last run of a job ended.
type Result struct {
	Agent string
	Run   localjobs.Run
}

// Agents is what the app sees of the agents and can do with them. An open page
// asks for both lists every few seconds.
type Agents interface {
	List(context.Context) ([]Agent, error)
	// Results returns the last results, newest first. The app shows ten.
	Results(context.Context) ([]Result, error)
	// Stop ends what the agent is doing now. The name is one of List. The error is
	// ErrStopping if nothing went wrong, but the end has not come when ctx ends.
	Stop(ctx context.Context, name string) error
}

// Keys is the list of the paired passkeys. A *seatkeys.KeyFile is one.
type Keys interface {
	Keys() ([]seatkeys.StoredKey, error)
	AddKey(seatkeys.NewKey) (seatkeys.StoredKey, error)
	RaiseCounter(id string, counter uint32, at time.Time) error
}

// Config is what an App is made of. Only Notices may be nil.
type Config struct {
	// Origin is https://HOST or https://HOST:PORT, as the browser writes it.
	Origin string
	// RPID is the relying party id: HOST or a domain that HOST is in.
	RPID      string
	Questions Questions
	Agents    Agents
	Keys      Keys
	Clock     localask.Clock
	// Log takes a line without a secret and without text of an agent.
	Log     func(line string)
	Notices *Notices
}

// App is the web app. Make one with New.
type App struct {
	cfg     Config
	host    string
	handler http.Handler
	secret  [32]byte // makes the tokens of the pages
	push    *push    // nil without notices

	mu         sync.Mutex
	sessions   map[cookieHash]session
	challenges map[cookieHash]challenge
	signIns    limiter
	pairs      limiter

	pairMu   sync.Mutex // never held together with mu
	pairing  *seatpair.Pairing
	codeTime time.Time           // zero if no code is open
	claim    credkind.Credential // of the key that waits for the user's yes
}

// New checks the configuration and returns the app.
func New(cfg Config) (*App, error) {
	host, err := originHost(cfg.Origin, cfg.RPID)
	if err != nil {
		return nil, err
	}
	if cfg.Questions == nil || cfg.Agents == nil || cfg.Keys == nil || cfg.Log == nil ||
		cfg.Clock.Now == nil || cfg.Clock.After == nil {
		return nil, errors.New("phoneapp: the configuration is not complete")
	}
	a := &App{
		cfg: cfg, host: host,
		sessions:   map[cookieHash]session{},
		challenges: map[cookieHash]challenge{},
		signIns:    limiter{most: 60, window: time.Minute},
		pairs:      limiter{most: 30, window: codeLife},
		pairing:    seatpair.NewPairing(nil, cfg.Clock.Now),
	}
	_, _ = rand.Read(a.secret[:]) // never returns an error
	if cfg.Notices != nil {
		if a.push, err = newPush(*cfg.Notices, cfg.Clock.Now); err != nil {
			return nil, err
		}
	}
	a.handler = a.routes()
	return a, nil
}

// originHost returns the Host header of a request to origin.
func originHost(origin, rpID string) (string, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || origin != "https://"+u.Host ||
		origin != strings.ToLower(origin) || strings.HasSuffix(u.Host, ":") || u.Port() == "443" {
		return "", errors.New("phoneapp: the origin is not https://HOST or https://HOST:PORT")
	}
	name := u.Hostname()
	if _, err := netip.ParseAddr(name); err == nil {
		return "", errors.New("phoneapp: a passkey needs a name, and the origin is an address")
	}
	if rpID == "" || name != rpID && !strings.HasSuffix(name, "."+rpID) {
		return "", errors.New("phoneapp: the host of the origin is not in the domain of the passkeys")
	}
	return u.Host, nil
}

func (a *App) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", a.signedIn(a.home))
	mux.HandleFunc("GET /question/{id}", a.signedIn(a.question))
	mux.HandleFunc("POST /answer", a.signedIn(a.answer))
	mux.HandleFunc("GET /stop", a.signedIn(a.stopPage))
	mux.HandleFunc("POST /stop", a.signedIn(a.stop))
	mux.HandleFunc("POST /notices/on", a.signedIn(a.noticesOn))
	mux.HandleFunc("POST /notices/off", a.signedIn(a.noticesOff))
	mux.HandleFunc("POST /sign-out", a.signedIn(a.signOut))

	mux.HandleFunc("GET /sign-in", a.signInPage)
	mux.HandleFunc("POST /sign-in/challenge", a.visitor(a.signInChallenge))
	mux.HandleFunc("POST /sign-in", a.visitor(a.signIn))
	mux.HandleFunc("GET /pair", a.pairPage)
	mux.HandleFunc("POST /pair/challenge", a.visitor(a.pairChallenge))
	mux.HandleFunc("POST /pair", a.visitor(a.pair))

	for _, f := range []struct{ path, kind string }{
		{"app.css", "text/css; charset=utf-8"},
		{"app.js", "text/javascript; charset=utf-8"},
		{"sw.js", "text/javascript; charset=utf-8"},
		{"app.webmanifest", "application/manifest+json"},
		{"icon-180.png", "image/png"},
		{"icon-512.png", "image/png"},
	} {
		body, err := files.ReadFile("assets/" + f.path)
		if err != nil {
			panic(err) // the file is part of the program
		}
		mux.HandleFunc("GET /"+f.path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", f.kind)
			_, _ = w.Write(body)
		})
	}
	return mux
}

// headers are on every answer. The one Trusted Types policy is for the address
// of the service worker, which app.js registers. The referrer policy must not
// be no-referrer: then a browser sends "Origin: null" with a form.
var headers = map[string]string{
	"Content-Security-Policy": "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; " +
		"img-src 'self'; manifest-src 'self'; worker-src 'self'; base-uri 'none'; form-action 'self'; " +
		"frame-ancestors 'none'; require-trusted-types-for 'script'; trusted-types phone-sw",
	"Strict-Transport-Security":    "max-age=63072000",
	"X-Content-Type-Options":       "nosniff",
	"Referrer-Policy":              "same-origin",
	"X-Frame-Options":              "DENY",
	"Cache-Control":                "no-store",
	"Cross-Origin-Opener-Policy":   "same-origin",
	"Cross-Origin-Resource-Policy": "same-origin",
	"Permissions-Policy":           permissions("()", "()"),
}

// permissions says which pages may make and use a passkey.
func permissions(create, get string) string {
	return "publickey-credentials-create=" + create + ", publickey-credentials-get=" + get +
		", camera=(), microphone=(), geolocation=(), payment=(), usb=(), serial=(), hid=()"
}

func (a *App) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	for k, v := range headers {
		w.Header().Set(k, v)
	}
	if r.Host != a.host {
		http.Error(w, "This address is not served here.", http.StatusMisdirectedRequest)
		return
	}
	if !a.ownOrigin(r) {
		http.Error(w, "This request came from another page.", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	a.handler.ServeHTTP(w, r)
}

// ownOrigin reports whether no header says that another origin made the
// request. A change needs more: the Origin header, or the word of a browser that
// leaves it out of a form and says same-origin instead.
func (a *App) ownOrigin(r *http.Request) bool {
	origin, site := r.Header.Values("Origin"), r.Header.Values("Sec-Fetch-Site")
	if len(origin) > 1 || len(site) > 1 || len(origin) == 1 && origin[0] != a.cfg.Origin {
		return false
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return true
	}
	same := len(site) == 1 && site[0] == "same-origin"
	return same || len(site) == 0 && len(origin) == 1
}

// readForm reads the body of a change and checks its token, which belongs to
// the cookie. Without ok it has answered.
func (a *App) readForm(w http.ResponseWriter, r *http.Request, cookie string) (ok bool) {
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "application/x-www-form-urlencoded" {
		http.Error(w, "This is not a form.", http.StatusUnsupportedMediaType)
		return false
	}
	if err := r.ParseForm(); err != nil {
		status := http.StatusBadRequest
		if tooLarge := (*http.MaxBytesError)(nil); errors.As(err, &tooLarge) {
			status = http.StatusRequestEntityTooLarge
		}
		http.Error(w, "This form cannot be read.", status)
		return false
	}
	for _, values := range r.PostForm {
		if len(values) != 1 {
			http.Error(w, "This form names a field twice.", http.StatusBadRequest)
			return false
		}
	}
	if cookie == "" || !sameText(r.PostForm.Get("token"), a.token(cookie)) {
		http.Error(w, "This page is too old. Load it again.", http.StatusForbidden)
		return false
	}
	return true
}

// log writes a line about a request, with the address that the proxy names.
func (a *App) log(r *http.Request, format string, args ...any) {
	a.cfg.Log(fmt.Sprintf(format, args...) + fmt.Sprintf(" (address as the proxy says: %.64q)", r.Header.Get("X-Forwarded-For")))
}

// limiter allows most events in a window.
type limiter struct {
	most   int
	window time.Duration
	seen   []time.Time
}

func (l *limiter) allow(now time.Time) bool {
	for len(l.seen) > 0 && over(l.seen[0], now, l.window) {
		l.seen = l.seen[1:]
	}
	if len(l.seen) >= l.most {
		return false
	}
	l.seen = append(l.seen, now)
	return true
}

// over reports whether life has passed since start. The monotonic clock stands
// still while the machine sleeps and the wall clock can be set back, so either
// of them is enough to end something.
func over(start, now time.Time, life time.Duration) bool {
	wall := now.Round(0).Sub(start.Round(0))
	return now.Sub(start) >= life || wall >= life || wall < -time.Minute
}

//go:embed assets
var files embed.FS

var pages = template.Must(template.New("").Funcs(template.FuncMap{
	"parts": parts, "number": number, "lists": lists, "want": want, "fieldWords": func(name string) string { return fieldWords[name] },
}).ParseFS(files, "assets/*.html"))

// view is what every page is given.
type view struct {
	Title   string
	Say     string // what the last change did
	Token   string
	Data    any
	State   string        // changes with Content
	Content template.HTML // the page in the layout

	// Key, if it is set, stands for all that can change in Content. So the page
	// need not be made for each look of a phone at its state.
	Key string
}

// says are the words that an address may ask a page to show, by ?done=.
var says = map[string]string{
	"allow":       "Allowed.",
	"no":          "You said no.",
	"not-taken":   "Your answer was not taken.",
	"stopped":     "Stopped.",
	"stopping":    "It is being stopped. The list shows when that is done.",
	"not-stopped": "It could not be stopped. Try again, or stop it on the computer.",
	"again":       "Sign in again. Nothing was sent.",
}

// show writes the page name. To a script that asks with X-State it writes only
// the state, so that an open page knows when to load itself again.
func (a *App) show(w http.ResponseWriter, r *http.Request, name string, v view) {
	var content, page bytes.Buffer
	var err error
	asks := r.Header.Get("X-State") != ""
	if !asks || v.Key == "" {
		err = pages.ExecuteTemplate(&content, name, v)
	}
	if err == nil {
		of := content.Bytes()
		if v.Key != "" {
			of = []byte(v.Key)
		}
		sum := sha256.Sum256(of)
		v.State = hex.EncodeToString(sum[:])
		if asks {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte(v.State))
			return
		}
		v.Say = says[r.URL.Query().Get("done")]
		v.Content = template.HTML(content.String()) // html/template made it
		err = pages.ExecuteTemplate(&page, "layout", v)
	}
	if err != nil {
		a.cfg.Log("a page could not be made: " + name)
		http.Error(w, "This page could not be made.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(page.Bytes())
}
