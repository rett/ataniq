package transport

import (
	"bufio"
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbstate"
)

var _ rbstate.Transport = (*Transport)(nil)

// TestSubmitPollFetch runs the three steps: the key goes on submit and poll
// only, the bytes go out as given, SNI carries the name and every name is
// resolved through resolved.
func TestSubmitPollFetch(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\nimage")
	p := newProvider(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Host == dlHost {
			w.Header().Set("Content-Type", "image/png; charset=binary")
			w.Write(png)
			return
		}
		ok(w, r)
	})
	r := newRig(t, p, nil)
	sub := submitTo("https://" + apiHost + "/v1/flux")
	resp, err := r.t.Send(sub)
	if err != nil || resp.Status != 200 || !strings.Contains(string(resp.Body), "job-1") {
		t.Fatalf("submit: %+v %v", resp, err)
	}
	if _, err := r.t.Send(pollOf("job-1")); err != nil {
		t.Fatal(err)
	}
	resp, err = r.t.Send(fetchOf("https://" + dlHost + "/out/1.png?sig=abc"))
	if err != nil || resp.Status != 200 || !bytes.Equal(resp.Body, png) || resp.MediaType != "image/png" {
		t.Fatalf("fetch: %+v %v", resp, err)
	}
	got := p.seen()
	if len(got) != 3 {
		t.Fatalf("requests %+v", got)
	}
	submit, poll, fetch := got[0], got[1], got[2]
	if submit.Method != "POST" || submit.URI != "/v1/flux" || submit.Header.Get("X-Key") != key ||
		submit.Header.Get("Content-Type") != "application/json" || submit.Body != string(sub.Body) {
		t.Errorf("submit sent %+v", submit)
	}
	if poll.Method != "GET" || poll.URI != "/v1/get_result?id=job-1" || poll.Header.Get("X-Key") != key {
		t.Errorf("poll sent %+v", poll)
	}
	if fetch.Method != "GET" || fetch.Host != dlHost || fetch.URI != "/out/1.png?sig=abc" {
		t.Errorf("fetch sent %+v", fetch)
	}
	if want := []string{apiHost, apiHost, dlHost}; !slices.Equal(p.sni, want) || !slices.Equal(r.resolved.asked(), want) {
		t.Errorf("SNI %v, resolved %v, want %v", p.sni, r.resolved.asked(), want)
	}
}

type interruptedBytes struct {
	data     []byte
	withLast bool
	err      error
}

func (b *interruptedBytes) Read(p []byte) (int, error) {
	n := copy(p, b.data)
	b.data = b.data[n:]
	if n == 0 || (b.withLast && len(b.data) == 0) {
		return n, b.err
	}
	return n, nil
}

func TestInterruptedExchangePrecedence(t *testing.T) {
	submit := submitTo("https://" + apiHost + "/submit")
	poll := pollOf("job")
	fetch := fetchOf("https://" + dlHost + "/output")
	for _, tc := range []struct {
		name     string
		req      rbstate.Request
		status   int
		allowed  string
		want     rbrecord.Code
		overflow rbrecord.Code
	}{
		{"submit 200", submit, 200, "", rbrecord.ProviderNoAnswer, rbrecord.ProviderMalformed},
		{"submit 402", submit, 402, "", rbrecord.ProviderNoAnswer, rbrecord.ProviderMalformed},
		{"submit 302", submit, 302, "", rbrecord.RedirectRefused, rbrecord.RedirectRefused},
		{"submit 503", submit, 503, "", rbrecord.ProviderNoAnswer, rbrecord.ProviderNoAnswer},
		{"poll 200", poll, 200, "", rbrecord.PollFailed, rbrecord.ProviderMalformed},
		{"poll 302", poll, 302, "", rbrecord.RedirectRefused, rbrecord.RedirectRefused},
		{"poll 402", poll, 402, "", rbrecord.PollFailed, rbrecord.PollFailed},
		{"fetch 302", fetch, 302, "image/jpeg", rbrecord.RedirectRefused, rbrecord.RedirectRefused},
		{"fetch 503", fetch, 503, "image/jpeg", rbrecord.FetchFailed, rbrecord.FetchFailed},
		{"fetch disallowed", fetch, 200, "image/jpeg", rbrecord.OutputTypeMismatch, rbrecord.OutputTypeMismatch},
		{"fetch allowed", fetch, 200, "image/png", rbrecord.FetchFailed, rbrecord.OutputTooLarge},
	} {
		for _, readErr := range []error{io.ErrUnexpectedEOF, context.DeadlineExceeded} {
			t.Run(tc.name+"/"+readErr.Error(), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					req := tc.req
					req.Deadline = time.Now().Add(time.Second)
					req.MaxBytes = 8
					for _, size := range []int{0, 4, 8, 9} {
						for _, same := range []bool{false, true} {
							body := &interruptedBytes{bytes.Repeat([]byte(" "), size), same, readErr}
							resp, err := transportWithBody(t, tc.status, io.NopCloser(body)).Send(req)
							var got rbrecord.Code
							switch req.Op {
							case "submit":
								out, _ := rbstate.JudgeSubmit(resp, err, rbstate.Exchange{}, nil)
								got = out.Code
							case "poll":
								out, _ := rbstate.JudgePoll(resp, err, "job", rbstate.Exchange{})
								got = out.Code
							case "fetch":
								code, stored := rbstate.JudgeFetch(resp, err, []string{tc.allowed}, req.MaxBytes)
								if stored != nil {
									t.Fatal("published an interrupted output")
								}
								got = code
							}
							want := tc.want
							if int64(size) > req.MaxBytes {
								want = tc.overflow
							}
							wantStatus := tc.status
							if err != nil && req.Op != "fetch" {
								wantStatus = 0
							}
							if got != want || resp.Status != wantStatus {
								t.Errorf("bytes=%d same-read=%t: HTTP %d, %s; want HTTP %d, %s", size, same, resp.Status, got, wantStatus, want)
							}
						}
					}
				})
			})
		}
	}
}

// TestNoAuthOnFetch: a fetch carries no key, and a fetch that asks for one
// is refused before anything is sent.
func TestNoAuthOnFetch(t *testing.T) {
	p := newProvider(t, ok)
	r := newRig(t, p, nil)
	if _, err := r.t.Send(fetchOf("https://" + dlHost + "/out/1.png")); err != nil {
		t.Fatal(err)
	}
	for _, s := range p.seen() {
		for name, values := range s.Header {
			if strings.EqualFold(name, "x-key") || slices.ContainsFunc(values, func(v string) bool { return strings.Contains(v, key) }) {
				t.Errorf("fetch sent the key in %s: %v", name, values)
			}
		}
	}
	f := fetchOf("https://" + dlHost + "/out/1.png")
	f.AuthHeader, f.KeyLabel = ptr("x-key"), "bfl"
	if _, err := r.t.Send(f); !errors.Is(err, ErrRequestRefused) {
		t.Fatalf("fetch with a credential: %v", err)
	}
	if n := p.connections(); n != 1 {
		t.Errorf("connections %d, want 1", n)
	}
}

// TestNoCredential: a submit under a label with no owner-entered key sends
// nothing.
func TestNoCredential(t *testing.T) {
	p := newProvider(t, ok)
	r := newRig(t, p, nil)
	s := submitTo("https://" + apiHost + "/v1/flux")
	s.KeyLabel = "other"
	if _, err := r.t.Send(s); !errors.Is(err, ErrNoCredential) {
		t.Fatalf("got %v", err)
	}
	if p.connections() != 0 || len(r.resolved.asked()) != 0 {
		t.Error("a request without its key went out")
	}
}

// TestRedirectRefused: a 3xx comes back as it is, is not followed, and the
// core judges it REDIRECT_REFUSED.
func TestRedirectRefused(t *testing.T) {
	p := newProvider(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/elsewhere" {
			ok(w, r)
			return
		}
		http.Redirect(w, r, "https://"+apiHost+"/elsewhere", http.StatusFound)
	})
	r := newRig(t, p, nil)
	resp, err := r.t.Send(submitTo("https://" + apiHost + "/v1/flux"))
	if err != nil || resp.Status != http.StatusFound {
		t.Fatalf("submit: %+v %v", resp, err)
	}
	if out, _ := rbstate.JudgeSubmit(resp, err, rbstate.Exchange{}, nil); out.Code != rbrecord.RedirectRefused {
		t.Errorf("submit judged %v", out.Code)
	}
	resp, err = r.t.Send(fetchOf("https://" + dlHost + "/out/1.png"))
	if code, _ := rbstate.JudgeFetch(resp, err, []string{"image/png"}, 1<<20); code != rbrecord.RedirectRefused {
		t.Errorf("fetch judged %v (%+v %v)", code, resp, err)
	}
	for _, s := range p.seen() {
		if s.URI == "/elsewhere" {
			t.Error("a redirect was followed")
		}
	}
	if n := len(p.seen()); n != 2 {
		t.Errorf("requests %d, want 2", n)
	}
}

// TestHostMismatch: a host not pinned for the step is refused before it is
// resolved, and a pinned host whose certificate does not name it fails
// verification before the request is written.
func TestHostMismatch(t *testing.T) {
	p := newProvider(t, ok)
	r := newRig(t, p, nil)
	for _, c := range []struct {
		name string
		req  rbstate.Request
		want error
	}{
		{"unknown host", submitTo("https://" + notPinned + "/v1/flux"), ErrHostNotPinned},
		{"pack host the environment does not allow", submitTo("https://" + notAllow + "/v1/flux"), ErrHostNotPinned},
		{"download host for submit", submitTo("https://" + dlHost + "/v1/flux"), ErrHostNotPinned},
		{"api host for poll by another case", func() rbstate.Request {
			q := pollOf("job-1")
			q.URL = "https://API.example.com/v1/get_result?id=job-1"
			return q
		}(), ErrHostNotPinned},
		{"api host for fetch", fetchOf("https://" + apiHost + "/out/1.png"), ErrHostNotPinned},
		{"plain http", submitTo("http://" + apiHost + "/v1/flux"), ErrRequestRefused},
		{"explicit port", submitTo("https://" + apiHost + ":8443/v1/flux"), ErrRequestRefused},
		{"default port spelled", submitTo("https://" + apiHost + ":443/v1/flux"), ErrRequestRefused},
		{"user info", submitTo("https://user@" + apiHost + "/v1/flux"), ErrRequestRefused},
		{"trailing dot", submitTo("https://" + apiHost + "./v1/flux"), ErrHostNotPinned},
		{"address literal", submitTo("https://127.0.0.1/v1/flux"), ErrHostNotPinned},
		{"control byte", submitTo("https://" + apiHost + "/v1/\nflux"), ErrRequestRefused},
		{"wrong method", func() rbstate.Request { s := submitTo("https://" + apiHost + "/v1/flux"); s.Method = "PUT"; return s }(), ErrRequestRefused},
		{"unknown step", func() rbstate.Request { s := submitTo("https://" + apiHost + "/v1/flux"); s.Op = "cancel"; return s }(), ErrRequestRefused},
	} {
		if _, err := r.t.Send(c.req); !errors.Is(err, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, err, c.want)
		}
	}
	if p.connections() != 0 || len(r.resolved.asked()) != 0 {
		t.Fatalf("a refused host was resolved or dialled: %d connections, asked %v", p.connections(), r.resolved.asked())
	}

	_, err := r.t.Send(submitTo("https://" + wrongCert + "/v1/flux"))
	var hostname x509.HostnameError
	if !errors.As(err, &hostname) {
		t.Fatalf("certificate for another name: %v", err)
	}
	if len(p.seen()) != 0 {
		t.Error("the request was written to a server that failed verification")
	}
	if !slices.Equal(p.sni, []string{wrongCert}) {
		t.Errorf("SNI %v", p.sni)
	}
}

// TestNoCookie: a cookie the provider sets is never sent back.
func TestNoCookie(t *testing.T) {
	p := newProvider(t, func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "session", Value: "tracked", Path: "/", Domain: "example.com"})
		ok(w, r)
	})
	r := newRig(t, p, nil)
	for _, req := range []rbstate.Request{submitTo("https://" + apiHost + "/v1/flux"), pollOf("job-1"), pollOf("job-1"),
		fetchOf("https://" + dlHost + "/out/1.png")} {
		if _, err := r.t.Send(req); err != nil {
			t.Fatal(err)
		}
	}
	got := p.seen()
	if len(got) != 4 {
		t.Fatalf("requests %d", len(got))
	}
	for _, s := range got {
		if c := s.Header.Values("Cookie"); len(c) != 0 {
			t.Errorf("%s %s sent cookies %v", s.Method, s.URI, c)
		}
	}
}

// TestProxyEnvironmentIgnored: with every proxy variable pointing at a
// listener, the request still goes straight to the provider.
func TestProxyEnvironmentIgnored(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var accepted atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			c.Close()
		}
	}()
	proxy := "http://" + ln.Addr().String()
	for _, v := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		t.Setenv(v, proxy)
	}
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	p := newProvider(t, ok)
	r := newRig(t, p, nil)
	if _, err := r.t.Send(submitTo("https://" + apiHost + "/v1/flux")); err != nil {
		t.Fatal(err)
	}
	if n := accepted.Load(); n != 0 || len(p.seen()) != 1 {
		t.Errorf("proxy accepted %d, provider saw %d", n, len(p.seen()))
	}
	if r.t.httpTransport.(*http.Transport).Proxy != nil {
		t.Error("the client has a proxy function")
	}
}

// TestTimeoutFromLaunch: the request is bounded by what remains of the
// launch's wall clock, and a spent wall clock sends nothing.
func TestTimeoutFromLaunch(t *testing.T) {
	release := make(chan struct{})
	p := newProvider(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
	})
	defer close(release)
	r := newRig(t, p, nil)
	s := submitTo("https://" + apiHost + "/v1/flux")
	// The request must be sent before the wall clock ends, which takes the
	// resolver's answer, the dial, the TLS handshake and the provider's
	// handler, so the time is a second and not a moment of a busy host's.
	s.Deadline = time.Now().Add(time.Second)
	start := time.Now()
	if _, err := r.t.Send(s); !errors.Is(err, rbstate.ErrConnectionLost) || errors.Is(err, rbstate.ErrNotSent) {
		t.Fatalf("slow answer: %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %v", d)
	}
	s.Deadline = time.Time{}
	if _, err := r.t.Send(s); !errors.Is(err, rbstate.ErrWallClockBeforeDial) || !errors.Is(err, rbstate.ErrNotSent) {
		t.Fatalf("spent wall clock: %v", err)
	}
	// The provider records a request on its own goroutine, which may lag a
	// moment behind the client's return.
	for end := time.Now().Add(5 * time.Second); len(p.seen()) < 1 && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
	if n := len(p.seen()); n != 1 {
		t.Errorf("requests %d, want 1", n)
	}
}

// TestNoRetry: neither a failed answer nor a dropped connection is retried.
func TestNoRetry(t *testing.T) {
	p := newProvider(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/drop" {
			c, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				c.Close()
			}
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	r := newRig(t, p, nil)
	if _, err := r.t.Send(fetchOf("https://" + dlHost + "/drop")); err == nil {
		t.Fatal("a dropped connection answered")
	}
	resp, err := r.t.Send(pollOf("job-1"))
	if err != nil || resp.Status != http.StatusServiceUnavailable {
		t.Fatalf("poll: %+v %v", resp, err)
	}
	if n := len(p.seen()); n != 2 {
		t.Errorf("requests %d, want 2", n)
	}
}

// TestMaxBytes: the body read stops at MaxBytes+1 bytes.
func TestMaxBytes(t *testing.T) {
	p := newProvider(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Write(bytes.Repeat([]byte("a"), 4096))
	})
	r := newRig(t, p, nil)
	f := fetchOf("https://" + dlHost + "/big")
	f.MaxBytes = 10
	resp, err := r.t.Send(f)
	if err != nil || len(resp.Body) != 11 {
		t.Fatalf("got %d bytes, %v", len(resp.Body), err)
	}
}

// TestPollPacing: no poll of a job goes out sooner than the interval after
// the previous poll of that job; other jobs and other steps are not held,
// and a wait longer than the wall clock left sends nothing.
func TestPollPacing(t *testing.T) {
	p := newProvider(t, ok)
	r := newRig(t, p, nil)
	send := func(req rbstate.Request) error {
		t.Helper()
		_, err := r.t.Send(req)
		return err
	}
	for _, req := range []rbstate.Request{pollOf("job-1"), pollOf("job-2"), submitTo("https://" + apiHost + "/v1/flux"),
		fetchOf("https://" + dlHost + "/out/1.png")} {
		if err := send(req); err != nil {
			t.Fatal(err)
		}
	}
	if s := r.clock.sleeps(); len(s) != 0 {
		t.Fatalf("first polls waited %v", s)
	}
	if err := send(pollOf("job-1")); err != nil {
		t.Fatal(err)
	}
	if s := r.clock.sleeps(); !slices.Equal(s, []time.Duration{2 * time.Second}) {
		t.Fatalf("second poll of job-1 waited %v", s)
	}
	r.clock.advance(1500 * time.Millisecond)
	if err := send(pollOf("job-1")); err != nil {
		t.Fatal(err)
	}
	if s := r.clock.sleeps(); !slices.Equal(s, []time.Duration{2 * time.Second, 500 * time.Millisecond}) {
		t.Fatalf("third poll of job-1 waited %v", s)
	}
	r.clock.advance(3 * time.Second)
	if err := send(pollOf("job-1")); err != nil {
		t.Fatal(err)
	}
	if s := r.clock.sleeps(); len(s) != 2 {
		t.Fatalf("a poll after the interval waited %v", s)
	}
	before := len(p.seen())
	short := pollOf("job-1")
	short.Deadline = time.Now().Add(time.Second)
	if err := send(short); !errors.Is(err, rbstate.ErrWallClock) {
		t.Fatalf("a wait past the wall clock: %v", err)
	}
	if out, _ := rbstate.JudgePoll(rbstate.Response{}, rbstate.ErrWallClock, "job-1", rbstate.Exchange{}); out.Code != rbrecord.ProviderTimeout {
		t.Errorf("judged %v", out.Code)
	}
	if len(p.seen()) != before || len(r.clock.sleeps()) != 2 {
		t.Error("a poll went out, or waited, past the wall clock")
	}
	var polls []string
	for _, s := range p.seen() {
		if strings.HasPrefix(s.URI, "/v1/get_result") {
			polls = append(polls, s.URI)
		}
	}
	if len(polls) != 5 {
		t.Errorf("polls %v", polls)
	}
}

// TestPollPacingQueues: overlapping polls of one job go out an interval
// apart.
func TestPollPacingQueues(t *testing.T) {
	p := newProvider(t, ok)
	var mu sync.Mutex
	var waits []time.Duration
	r := newRig(t, p, func(_ *Options, h *hooks) {
		// The clock stands still, so each wait shows its place in the queue.
		h.sleep = func(_ context.Context, d time.Duration) error {
			mu.Lock()
			defer mu.Unlock()
			if d > 0 {
				waits = append(waits, d)
			}
			return nil
		}
	})
	done := make(chan error, 3)
	for range 3 {
		go func() {
			_, err := r.t.Send(pollOf("job-1"))
			done <- err
		}()
	}
	for range 3 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	got := slices.Clone(waits)
	mu.Unlock()
	slices.Sort(got)
	if len(got) != 2 || got[0] != 2*time.Second || got[1] != 4*time.Second {
		t.Errorf("waits %v", got)
	}
}

// TestSelect: the fake stays unless an owner-entered credential exists.
func TestSelect(t *testing.T) {
	var fake struct{ rbstate.Transport }
	o := Options{Allow: []string{apiHost}, Hosts: []string{apiHost}}
	for _, c := range []Credentials{nil, keys{}} {
		o.Credentials = c
		got, err := Select(fake, o)
		if err != nil || got != rbstate.Transport(fake) {
			t.Errorf("credentials %v: got %T %v", c, got, err)
		}
	}
	o.Credentials = keys{"bfl": key}
	got, err := Select(fake, o)
	if _, real := got.(*Transport); err != nil || !real {
		t.Errorf("with a credential: got %T %v", got, err)
	}
	o.Hosts = []string{dlHost}
	if got, err := Select(fake, o); err == nil || got != nil {
		t.Errorf("no pinned host: got %T %v", got, err)
	}
}

// TestNewValidates refuses options that pin nothing or name a host loosely.
func TestNewValidates(t *testing.T) {
	good := Options{Allow: []string{apiHost}, Hosts: []string{apiHost}, Credentials: keys{"bfl": key}}
	if tr, err := New(good); err != nil || tr.interval != DefaultPollInterval || tr.h.port != 443 ||
		tr.h.resolverSocket != ResolvedSocket {
		t.Fatalf("good options: %v", err)
	}
	for name, edit := range map[string]func(*Options){
		"no credentials":    func(o *Options) { o.Credentials = nil },
		"negative interval": func(o *Options) { o.PollInterval = -time.Second },
		"nothing allowed":   func(o *Options) { o.Allow = nil },
		"no pack host":      func(o *Options) { o.Hosts = nil },
		"upper case":        func(o *Options) { o.Allow = []string{"API.example.com"} },
		"address":           func(o *Options) { o.Hosts = []string{"192.0.2.1"} },
		"wildcard":          func(o *Options) { o.DownloadHosts = []string{"*.example.com"} },
	} {
		o := good
		edit(&o)
		if _, err := New(o); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestPackHosts(t *testing.T) {
	hosts, download := PackHosts(&rbstate.Pack{Hosts: []string{"a.example.com", "b.example.com"}, DownloadHosts: []string{"d.example.com"}},
		&rbstate.Pack{Hosts: []string{"b.example.com", "c.example.com"}, DownloadHosts: []string{"d.example.com", "e.example.com"}})
	if !slices.Equal(hosts, []string{"a.example.com", "b.example.com", "c.example.com"}) ||
		!slices.Equal(download, []string{"d.example.com", "e.example.com"}) {
		t.Errorf("%v %v", hosts, download)
	}
}

type delayedKeys struct {
	keys
	finished chan struct{}
}

func (k delayedKeys) Key(label string) (string, bool) {
	defer close(k.finished)
	time.Sleep(3 * time.Second)
	return k.keys.Key(label)
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPollDeadlineIncludesLookupAndHTTP(t *testing.T) {
	for _, stage := range []string{"lookup", "http"} {
		t.Run(stage, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var creds Credentials = keys{"bfl": key}
				if stage == "lookup" {
					finished := make(chan struct{})
					creds = delayedKeys{keys{}, finished}
					defer func() { <-finished }()
				}
				tr, err := New(Options{Allow: []string{apiHost}, Hosts: []string{apiHost}, Credentials: creds})
				if err != nil {
					t.Fatal(err)
				}
				calls := 0
				tr.httpTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
					calls++
					<-r.Context().Done()
					return nil, errors.New("provider request interrupted")
				})
				poll := pollOf("job-1")
				poll.Deadline = time.Now().Add(time.Second)
				start := time.Now()
				resp, err := tr.Send(poll)
				got, _ := rbstate.JudgePoll(resp, err, "job-1", rbstate.Exchange{})
				want := rbrecord.ProviderTimeout
				if stage == "http" {
					want = rbrecord.PollFailed
				}
				if got.Code != want || !time.Now().Equal(poll.Deadline) {
					t.Fatalf("poll spent %v and returned %s (%v)", time.Since(start), got.Code, err)
				}
				if (stage == "http") != (calls == 1) {
					t.Fatalf("%s: made %d HTTP requests", stage, calls)
				}
			})
		})
	}
}

type timedBody struct {
	delay time.Duration
	data  string
	err   error
	reads int
}

func (b *timedBody) Read(p []byte) (int, error) {
	b.reads++
	if b.reads > 1 {
		panic("read after deciding fact")
	}
	time.Sleep(b.delay)
	return copy(p, b.data), b.err
}

func (*timedBody) Close() error { return nil }

func TestRequiredBodyDeadline(t *testing.T) {
	for _, req := range []rbstate.Request{submitTo("https://" + apiHost + "/v1/flux"), pollOf("job-1"), fetchOf("https://" + dlHost + "/out")} {
		for _, fact := range []struct {
			name, data string
			err        error
		}{
			{"EOF", "{}", io.EOF},
			{"read error", "{}", io.ErrUnexpectedEOF},
			{"excess byte", "{}!", nil},
			{"excess byte with error", "{}!", io.ErrUnexpectedEOF},
			{"partial read", "x", nil},
		} {
			for _, offset := range []time.Duration{-time.Nanosecond, 0, time.Nanosecond} {
				if fact.name == "partial read" && offset < 0 {
					continue // A timely partial read needs another read.
				}
				t.Run(req.Op+"/"+fact.name+"/"+offset.String(), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						req.Deadline, req.MaxBytes = time.Now().Add(time.Second), 2
						body := &timedBody{delay: time.Second + offset, data: fact.data, err: fact.err}
						resp, err := transportWithBody(t, 200, body).Send(req)
						want := rbrecord.ProviderMalformed // {} lacks the required job id.
						if req.Op == "fetch" {
							switch {
							case len(fact.data) > int(req.MaxBytes):
								want = rbrecord.OutputTooLarge
							case fact.err == io.EOF:
								want = ""
							default:
								want = rbrecord.FetchFailed
							}
						}
						if offset >= 0 || fact.err != nil && fact.err != io.EOF && len(fact.data) <= int(req.MaxBytes) {
							want = incomplete(req.Op)
						}
						wantStatus := 200
						if want == incomplete(req.Op) && req.Op != "fetch" {
							wantStatus = 0
						}
						if got := exchangeCode(t, req, resp, err); got != want || resp.Status != wantStatus ||
							offset >= 0 && !errors.Is(err, rbstate.ErrConnectionLost) || offset >= 0 && len(resp.Body) != 0 {
							t.Errorf("HTTP %d, %q, %v: got %s, want %s", resp.Status, resp.Body, err, got, want)
						}
					})
				})
			}
		}
	}
}

func incomplete(op string) rbrecord.Code {
	return map[string]rbrecord.Code{"submit": rbrecord.ProviderNoAnswer, "poll": rbrecord.PollFailed, "fetch": rbrecord.FetchFailed}[op]
}

func exchangeCode(t *testing.T, req rbstate.Request, resp rbstate.Response, err error) rbrecord.Code {
	t.Helper()
	switch req.Op {
	case "submit":
		o, _ := rbstate.JudgeSubmit(resp, err, rbstate.Exchange{}, nil)
		return o.Code
	case "poll":
		o, _ := rbstate.JudgePoll(resp, err, "job-1", rbstate.Exchange{})
		return o.Code
	case "fetch":
		code, _ := rbstate.JudgeFetch(resp, err, []string{"image/png"}, req.MaxBytes)
		return code
	}
	t.Fatalf("unknown exchange %q", req.Op)
	return ""
}

func TestHeadersAtDeadline(t *testing.T) {
	for _, req := range []rbstate.Request{submitTo("https://" + apiHost + "/submit"), pollOf("job-1"), fetchOf("https://" + dlHost + "/output")} {
		for _, tc := range []struct {
			status              int
			submit, poll, fetch rbrecord.Code
		}{
			{101, rbrecord.ProviderNoAnswer, rbrecord.PollFailed, rbrecord.FetchFailed},
			{200, rbrecord.ProviderMalformed, rbrecord.ProviderMalformed, ""},
			{204, rbrecord.ProviderNoAnswer, rbrecord.PollFailed, rbrecord.FetchFailed},
			{302, rbrecord.RedirectRefused, rbrecord.RedirectRefused, rbrecord.RedirectRefused},
			{402, rbrecord.ProviderMalformed, rbrecord.PollFailed, rbrecord.FetchFailed},
			{503, rbrecord.ProviderNoAnswer, rbrecord.PollFailed, rbrecord.FetchFailed},
		} {
			for _, offset := range []time.Duration{-time.Nanosecond, 0, time.Nanosecond} {
				t.Run(req.Op+"/"+strconv.Itoa(tc.status)+"/"+offset.String(), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						body := &timedBody{data: "x", err: io.EOF}
						tr := transportWithBody(t, tc.status, body)
						provider := tr.httpTransport
						end := time.Now().Add(time.Second)
						req.Deadline = end
						// Yield between dispatch preparation and entering Send.
						time.Sleep(time.Nanosecond)
						tr.httpTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
							time.Sleep(time.Until(end.Add(offset)))
							return provider.RoundTrip(r)
						})
						resp, err := tr.Send(req)
						status, want := tc.status, map[string]rbrecord.Code{"submit": tc.submit, "poll": tc.poll, "fetch": tc.fetch}[req.Op]
						needsBody := status == 200 || req.Op == "submit" && status == 402
						if offset >= 0 {
							status, needsBody, want = 0, false, incomplete(req.Op)
						}
						if got := exchangeCode(t, req, resp, err); got != want || resp.Status != status ||
							errors.Is(err, rbstate.ErrConnectionLost) != (offset >= 0) || (body.reads != 0) != needsBody {
							t.Errorf("HTTP %d, %s, %v, reads=%d; want HTTP %d, %s, read=%t", resp.Status, got, err, body.reads, status, want, needsBody)
						}
					})
				})
			}
		}
	}
}

func TestHeaderFailureDeadline(t *testing.T) {
	for _, req := range []rbstate.Request{submitTo("https://" + apiHost + "/submit"), pollOf("job-1"), fetchOf("https://" + dlHost + "/out")} {
		for _, fact := range []string{"exchange error", "disallowed type"} {
			if fact == "disallowed type" && req.Op != "fetch" {
				continue
			}
			for _, offset := range []time.Duration{-time.Nanosecond, 0, time.Nanosecond} {
				t.Run(req.Op+"/"+fact+"/"+offset.String(), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						body := &timedBody{err: io.ErrUnexpectedEOF}
						tr := transportWithBody(t, 200, body)
						req.Deadline = time.Now().Add(time.Second)
						req.MediaTypes = []string{"image/png"}
						tr.httpTransport = roundTripFunc(func(*http.Request) (*http.Response, error) {
							time.Sleep(time.Until(req.Deadline.Add(offset)))
							if fact == "exchange error" {
								return nil, io.ErrUnexpectedEOF
							}
							return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"image/jpeg"}}, Body: body}, nil
						})
						resp, err := tr.Send(req)
						want := map[string]rbrecord.Code{"submit": rbrecord.ProviderNoAnswer, "poll": rbrecord.PollFailed, "fetch": rbrecord.FetchFailed}[req.Op]
						if fact == "disallowed type" {
							want = rbrecord.OutputTypeMismatch
						}
						if offset >= 0 {
							want = incomplete(req.Op)
						}
						if got := exchangeCode(t, req, resp, err); got != want || body.reads != 0 || errors.Is(err, rbstate.ErrConnectionLost) != (offset >= 0) {
							t.Errorf("got %s, %v, reads=%d; want %s without reading", got, err, body.reads, want)
						}
					})
				})
			}
		}
	}
}

func transportWithBody(t *testing.T, status int, body io.ReadCloser) *Transport {
	t.Helper()
	tr, err := New(Options{Allow: []string{apiHost, dlHost}, Hosts: []string{apiHost},
		DownloadHosts: []string{dlHost}, Credentials: keys{"bfl": key}})
	if err != nil {
		t.Fatal(err)
	}
	tr.httpTransport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: status, Body: body, Header: http.Header{"Content-Type": {"image/png"}}}, nil
	})
	return tr
}

func TestIncompleteBody(t *testing.T) {
	for _, tc := range []struct {
		req    rbstate.Request
		status int
	}{
		{submitTo("https://" + apiHost + "/v1/flux"), 402},
		{submitTo("https://" + apiHost + "/v1/flux"), 200},
		{pollOf("job-1"), 200},
		{fetchOf("https://" + dlHost + "/out"), 200},
	} {
		body := io.NopCloser(io.MultiReader(strings.NewReader(`{"id":"job-1"}`), iotest.ErrReader(io.ErrUnexpectedEOF)))
		resp, err := transportWithBody(t, tc.status, body).Send(tc.req)
		wantStatus := 0
		if tc.req.Op == "fetch" {
			wantStatus = tc.status
		}
		if resp.Status != wantStatus || err == nil {
			t.Errorf("%s: got status %d, err %v", tc.req.Op, resp.Status, err)
		}
		x := rbstate.Exchange{JobIDPath: "id"}
		switch tc.req.Op {
		case "submit":
			out, _ := rbstate.JudgeSubmit(resp, err, x, func(int, map[string]json.RawMessage) bool {
				t.Fatal("incomplete body reached the zero-charge rule")
				return true
			})
			if out.Code != rbrecord.ProviderNoAnswer || out.Stops() || out.HTTP != nil {
				t.Errorf("submit: %+v", out)
			}
		case "poll":
			out, _ := rbstate.JudgePoll(resp, err, "job-1", x)
			if out.Code != rbrecord.PollFailed || out.Stops() || out.HTTP != nil {
				t.Errorf("poll: %+v", out)
			}
		case "fetch":
			if code, stored := rbstate.JudgeFetch(resp, err, []string{"image/png"}, tc.req.MaxBytes); code != rbrecord.FetchFailed || stored != nil {
				t.Errorf("incomplete output: %s", code)
			}
		}
	}
}

func TestFetchContentType(t *testing.T) {
	for _, tc := range []struct {
		name    string
		fields  []string
		allowed bool
	}{
		{"conflicting", []string{"image/png", "image/jpeg"}, false},
		{"identical", []string{"image/png", "image/png"}, false},
		{"list", []string{"image/png, image/jpeg"}, false},
		{"invalid parameter", []string{"image/png; broken"}, false},
		{"absent", nil, false},
		{"single", []string{"image/png"}, true},
		{"quoted comma", []string{`IMAGE/PNG; note="one,two"`}, true},
		{"OWS", []string{" \tIMAGE/PNG\t; name=value; next=\"two words\"\t"}, true},
		{"before equals", []string{"image/png; name =value"}, false},
		{"after equals", []string{"image/png; name=\tvalue"}, false},
		{"unicode whitespace", []string{"image/png\u00a0"}, false},
		{"type whitespace", []string{"image /png"}, false},
		{"empty subtype", []string{"image/"}, false},
		{"extra slash", []string{"image/png/more"}, false},
		{"empty parameter sections", []string{"image/png;\t; note=\"\";"}, true},
		{"token punctuation", []string{"image/png; !#$%&'*+-.^_`|~=ok"}, true},
		{"quoted pair", []string{`image/png; note="semicolon; escaped \" and \\"`}, true},
		{"quoted obs-text", []string{"image/png; note=\"\xff\""}, true},
		{"quoted control", []string{"image/png; note=\"x\ry\""}, false},
		{"escaped DEL", []string{"image/png; note=\"\\\x7f\""}, false},
		{"unterminated", []string{`image/png; note="unfinished\`}, false},
		{"missing value", []string{"image/png; name="}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := io.NopCloser(strings.NewReader("output"))
			tr := transportWithBody(t, 200, body)
			tr.httpTransport = roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: body, Header: http.Header{"Content-Type": tc.fields}}, nil
			})
			fetch := fetchOf("https://" + dlHost + "/image")
			resp, err := tr.Send(fetch)
			if err != nil || !resp.MediaTypeChecked {
				t.Fatalf("fetch returned err=%v, checked=%t", err, resp.MediaTypeChecked)
			}
			code, out := rbstate.JudgeFetch(resp, err, []string{"image/png"}, fetch.MaxBytes)
			if tc.allowed {
				if code != "" || out == nil || out.MediaType != "image/png" {
					t.Errorf("valid media type: %s, output=%v", code, out)
				}
			} else if code != rbrecord.OutputTypeMismatch || out != nil {
				t.Errorf("ambiguous or invalid media type: %s, output=%v", code, out)
			}
		})
	}
}

func TestFetchContentTypeFieldLines(t *testing.T) {
	for _, first := range []string{"", "image/png"} {
		req := fetchOf("https://" + dlHost + "/out")
		tr := transportWithBody(t, 200, nil)
		tr.httpTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			wire := "HTTP/1.1 200 OK\r\nContent-Type: " + first + "\r\ncOnTeNt-TyPe: image/png\r\nContent-Length: 1\r\n\r\nx"
			return http.ReadResponse(bufio.NewReader(strings.NewReader(wire)), r)
		})
		resp, err := tr.Send(req)
		code, out := rbstate.JudgeFetch(resp, err, []string{"image/png"}, req.MaxBytes)
		if err != nil || code != rbrecord.OutputTypeMismatch || out != nil {
			t.Errorf("repeated Content-Type: code=%s output=%v err=%v", code, out, err)
		}
	}
}

type slowClosingBody struct{ io.Reader }

type unreadStatusBody struct {
	reads, closes int
}

func (b *unreadStatusBody) Read([]byte) (int, error) {
	b.reads++
	return 0, io.ErrUnexpectedEOF
}

func (b *unreadStatusBody) Close() error {
	b.closes++
	time.Sleep(2 * time.Second)
	return nil
}

func TestStatusOnlyResponse(t *testing.T) {
	submit := submitTo("https://" + apiHost + "/v1/flux")
	poll := pollOf("job-1")
	fetch := fetchOf("https://" + dlHost + "/out")
	for _, tc := range []struct {
		name     string
		req      rbstate.Request
		status   int
		location string
	}{
		{"submit redirect", submit, 307, "/next"},
		{"poll redirect", poll, 302, "%"},
		{"fetch redirect", fetch, 301, "/next"},
		{"submit informational", submit, 101, ""},
		{"submit other success", submit, 201, ""},
		{"submit failure", submit, 503, ""},
		{"poll rejection", poll, 402, ""},
		{"poll failure", poll, 503, ""},
		{"fetch failure", fetch, 404, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				tr, err := New(Options{Allow: []string{apiHost, dlHost}, Hosts: []string{apiHost},
					DownloadHosts: []string{dlHost}, Credentials: keys{"bfl": key}})
				if err != nil {
					t.Fatal(err)
				}
				body := new(unreadStatusBody)
				calls := 0
				tr.httpTransport = roundTripFunc(func(*http.Request) (*http.Response, error) {
					calls++
					return &http.Response{StatusCode: tc.status, Header: http.Header{"Location": {tc.location}}, Body: body}, nil
				})
				req := tc.req
				req.Deadline = time.Now().Add(time.Second)
				resp, err := tr.Send(req)
				if err != nil || resp.Status != tc.status || calls != 1 || body.reads != 0 || body.closes != 1 {
					t.Fatalf("status %d, err %v, calls %d, reads %d, closes %d", resp.Status, err, calls, body.reads, body.closes)
				}
			})
		})
	}
}

func (slowClosingBody) Close() error {
	time.Sleep(2 * time.Second)
	return nil
}

func TestPollDeadlineEndsAtResponse(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		code   rbrecord.Code
	}{
		{"EOF", http.StatusOK, "{}", rbrecord.ProviderMalformed},
		{"cap", http.StatusOK, "longer than cap", rbrecord.ProviderMalformed},
		{"redirect", http.StatusFound, "", rbrecord.RedirectRefused},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				tr, err := New(Options{Allow: []string{apiHost}, Hosts: []string{apiHost}, Credentials: keys{"bfl": key}})
				if err != nil {
					t.Fatal(err)
				}
				tr.httpTransport = roundTripFunc(func(*http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: tc.status, Body: slowClosingBody{strings.NewReader(tc.body)}}, nil
				})
				poll := pollOf("job-1")
				poll.Deadline, poll.MaxBytes = time.Now().Add(time.Second), 3
				start := time.Now()
				resp, err := tr.Send(poll)
				out, _ := rbstate.JudgePoll(resp, err, "job-1", rbstate.Exchange{})
				if time.Since(start) != 2*time.Second || out.Code != tc.code || resp.Status != tc.status {
					t.Fatalf("after close at %s: got %s (HTTP %d), want %s (HTTP %d)", time.Since(start), out.Code, resp.Status, tc.code, tc.status)
				}
			})
		})
	}
}
