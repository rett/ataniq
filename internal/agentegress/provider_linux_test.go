package agentegress

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ataniq/internal/egressproxy"
)

const (
	apiHost = "api.example.com"
	testKey = "made-up-key-0123456789"
)

// route is a provider route in front of a local TLS server.
type route struct {
	t    *testing.T
	a    *Agent
	log  *journal
	stop func()

	mu     sync.Mutex
	dialed []string
	conns  atomic.Int32 // the connections that the TLS server accepted
}

// routeSetup is what a test changes. The zero value is a good provider.
type routeSetup struct {
	names   []string // of the certificate; nil takes apiHost
	expired bool
	distrust,
	oldTLS bool
	address string // that apiHost resolves to; "" takes a public one
	key     func() (string, error)
	tune    func(*provider)
}

// certificate makes a self-signed one.
func certificate(t *testing.T, names []string, end time.Time) (tls.Certificate, *x509.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: names,
		NotBefore: time.Now().Add(-48 * time.Hour), NotAfter: end, IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, parsed
}

func newRoute(t *testing.T, s routeSetup, h http.HandlerFunc) *route {
	t.Helper()
	r := &route{t: t, log: &journal{}}
	if s.names == nil {
		s.names = []string{apiHost}
	}
	end := time.Now().Add(time.Hour)
	if s.expired {
		end = time.Now().Add(-time.Hour)
	}
	pair, parsed := certificate(t, s.names, end)
	roots := x509.NewCertPool()
	if !s.distrust {
		roots.AddCert(parsed)
	}
	srv := httptest.NewUnstartedServer(h)
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			r.conns.Add(1)
		}
	}
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	if s.oldTLS {
		srv.TLS.MinVersion, srv.TLS.MaxVersion = tls.VersionTLS10, tls.VersionTLS11
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	if s.address == "" {
		s.address = addrA
	}
	d := fakeDialer(map[string][]netip.Addr{apiHost + ".": addrs(s.address), hostA + ".": addrs(addrB)},
		func(ctx context.Context, _, address string) (net.Conn, error) {
			r.mu.Lock()
			r.dialed = append(r.dialed, address)
			r.mu.Unlock()
			var d net.Dialer
			return d.DialContext(ctx, "tcp", srv.Listener.Addr().String())
		})
	if s.key == nil {
		s.key = func() (string, error) { return testKey, nil }
	}
	a, err := listen(Config{Folder: privateFolder(t), Hosts: []string{hostA}, Signature: testSignature, Log: r.log.add,
		APIHost: apiHost, APIKey: s.key,
		tuneProvider: func(p *provider) {
			p.transport.TLSClientConfig.RootCAs = roots
			if s.tune != nil {
				s.tune(p)
			}
		}}, d, peerUID)
	if err != nil {
		t.Fatal(err)
	}
	r.a, r.stop = a, serve(t, a)
	t.Cleanup(func() {
		r.stop()
		r.checkJournal()
	})
	return r
}

var providerLine = regexp.MustCompile(`^provider method=(GET|HEAD|POST|other) status=[0-9]+ seconds=[0-9]+ end=[a-z-]+ uid=[0-9]+$`)

// checkJournal: no line has anything that a client or the provider wrote.
func (r *route) checkJournal() {
	r.t.Helper()
	for _, line := range strings.Split(r.log.text(), "\n") {
		if line != "" && !providerLine.MatchString(line) && !strings.HasPrefix(line, "refused-held count=") && !strings.HasPrefix(line, "refused reason=") && !strings.HasPrefix(line, "tunnel host=") {
			r.t.Errorf("the journal has the line %q", line)
		}
		if strings.Contains(line, testKey) || strings.Contains(line, "marked") {
			r.t.Errorf("the journal tells too much: %q", line)
		}
	}
}

var seconds = regexp.MustCompile(`seconds=[0-9]+`)

// lines is the journal without its times, since a busy machine can be slow.
func (r *route) lines() string { return seconds.ReplaceAllString(r.log.text(), "seconds=N") }

// waitLine waits for a journal line with text in it.
func (r *route) waitLine(text string) {
	r.t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if strings.Contains(r.lines(), text) {
			return
		}
	}
	r.t.Errorf("no journal line has %q: %q", text, r.log.text())
}

func (r *route) addresses() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.dialed)
}

// open connects and sends text.
func (r *route) open(text string) *net.UnixConn {
	r.t.Helper()
	c, err := net.Dial("unix", r.a.Path())
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(20 * time.Second))
	if _, err := io.WriteString(c, text); err != nil {
		r.t.Fatal(err)
	}
	return c.(*net.UnixConn)
}

// raw sends text and answers all that comes back.
func (r *route) raw(text string) string {
	r.t.Helper()
	b, err := io.ReadAll(r.open(text))
	if err != nil {
		r.t.Errorf("reading the answer: %v after %q", err, b)
	}
	return string(b)
}

// own checks that answer is the helper's own refusal with this status and text.
func (r *route) own(name, answer string, status int, message string) {
	r.t.Helper()
	got, err := http.ReadResponse(bufio.NewReader(strings.NewReader(answer)), nil)
	if err != nil {
		r.t.Errorf("%s: %q: %v", name, answer, err)
		return
	}
	body, err := io.ReadAll(got.Body)
	want := `{"type":"error","error":{"type":"ataniq_egress","message":"` + message + `"}}` + "\n"
	if err != nil || got.StatusCode != status || got.Header.Get("Ataniq-Egress") != testSignature || string(body) != want ||
		got.Header.Get("Content-Type") != "application/json" || !got.Close {
		r.t.Errorf("%s: %q, want %d %q", name, answer, status, message)
	}
	if strings.Contains(answer, testKey) || strings.Contains(answer, "marked") {
		r.t.Errorf("%s: the answer tells too much: %q", name, answer)
	}
}

// client is an ordinary HTTP client of the route.
func (r *route) client() *http.Client {
	tr := &http.Transport{DisableCompression: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", r.a.Path())
	}}
	r.t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: tr, Timeout: 20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

const getModels = "GET /provider/v1/models HTTP/1.1\r\nHost: x\r\n"

func TestProviderPassesARequest(t *testing.T) {
	var got *http.Request
	var body []byte
	r := newRoute(t, routeSetup{}, func(w http.ResponseWriter, q *http.Request) {
		got = q
		body, _ = io.ReadAll(q.Body)
		c, _, _ := w.(http.Hijacker).Hijack()
		defer c.Close()
		io.WriteString(c, "HTTP/1.1 201 Created\r\nRequest-Id: r1\r\nSet-Cookie: marked=1\r\nset-cookie: marked=2\r\nAtaniq-Egress: "+testSignature+
			"\r\nConnection: X-Hop\r\nX-Hop: 1\r\nProxy-Authenticate: Basic\r\nAlt-Svc: h3\r\nContent-Length: 10\r\n\r\nthe answer")
	})
	sent := strings.Repeat("the body ", 50000)
	q, _ := http.NewRequest("POST", "http://marked.example.com/provider/v1/messages/count_tokens?beta=true&x=%2F", strings.NewReader(sent))
	for name, value := range map[string]string{
		"X-Api-Key": "marked", "x_api_key": "marked", "Authorization": "Bearer marked", "Cookie": "a=marked", "Proxy-Authorization": "marked",
		"Proxy-Connection": "keep-alive", "Connection": "X-Gone, x-api-key", "X-Gone": "1", "Keep-Alive": "timeout=5", "Te": "trailers", "Upgrade": "h2c",
		"X-HTTP-Method-Override": "DELETE", "X-Original-URL": "/marked",
		"Content-Type": "application/json", "Some-Version": "1", "Accept": "text/event-stream", "Accept-Encoding": "gzip",
	} {
		q.Header[name] = []string{value}
	}
	answer, err := r.client().Do(q)
	if err != nil {
		t.Fatal(err)
	}
	text, err := io.ReadAll(answer.Body)
	answer.Body.Close()
	if err != nil || answer.StatusCode != 201 || string(text) != "the answer" || answer.Header.Get("Request-Id") != "r1" {
		t.Errorf("the answer: %v %q %v", answer, text, err)
	}
	for _, name := range []string{"Set-Cookie", "Ataniq-Egress", "X-Hop", "Proxy-Authenticate", "Alt-Svc"} {
		if v := answer.Header.Values(name); len(v) != 0 {
			t.Errorf("the answer has %s: %q", name, v)
		}
	}
	want := http.Header{"X-Api-Key": {testKey}, "Accept-Encoding": {"identity"}, "User-Agent": {"Go-http-client/1.1"}, "Content-Length": {fmt.Sprint(len(sent))},
		"Content-Type": {"application/json"}, "Some-Version": {"1"}, "Accept": {"text/event-stream"}, "Connection": {"close"}}
	for name, values := range got.Header {
		if !slices.Equal(values, want[name]) {
			t.Errorf("the provider got %s: %q, want %q", name, values, want[name])
		}
	}
	if len(got.Header) != len(want) || got.Method != "POST" || got.Host != apiHost || got.RequestURI != "/v1/messages/count_tokens?beta=true&x=%2F" ||
		got.TLS.Version < tls.VersionTLS12 || got.TLS.ServerName != apiHost || string(body) != sent {
		t.Errorf("the provider got %s %s of %s with %d bytes and %q", got.Method, got.RequestURI, got.Host, len(body), got.Header)
	}
	if got := r.addresses(); !slices.Equal(got, []string{addrA + ":443"}) {
		t.Errorf("connected to %q", got)
	}
	r.waitLine("provider method=POST status=201 seconds=N end=answered uid=")
}

// TestProviderSendsNoUserAgentOfItsOwn: what the client leaves out stays out.
func TestProviderSendsNoUserAgentOfItsOwn(t *testing.T) {
	r := newRoute(t, routeSetup{}, func(w http.ResponseWriter, q *http.Request) { fmt.Fprint(w, q.Header["User-Agent"]) })
	if got := r.raw(getModels + "\r\n"); !strings.HasSuffix(got, "\r\n\r\n[]") {
		t.Errorf("%q", got)
	}
}

// TestProviderRefuses: none of these reaches the provider or a resolver.
func TestProviderRefuses(t *testing.T) {
	r := newRoute(t, routeSetup{}, func(http.ResponseWriter, *http.Request) {})
	ask := func(name, text string, no refusal) {
		t.Helper()
		r.own(name, r.raw(text), no.status, no.text)
	}
	for _, target := range []string{
		"/", "/v1/messages", "/provider", "/provider/", "/provider/v1", "/provider/v1/", "/provider/v2/messages", "/providerv1/x", "/provider/v1x/y",
		"/Provider/v1/messages", "//provider/v1/messages", "/provider//v1/messages",
		"/provider/v1//messages", "/provider/v1/messages/", "/provider/v1/../marked", "/provider/v1/./messages", "/provider/v1/a/..", "/provider/v1/...",
		"/provider/../v1/messages", "/provider/v1/..%2fmarked", "/provider/v1/%2e%2e/marked", "/provider/v1/a%2Fb", "/provider/v1%2Fmessages",
		"/provider/v1/a%00", "/provider/v1/a%0d%0aX-Marked:1", `/provider/v1/..\marked`, "/provider/v1/a;b", "/provider/v1/a:b",
		"/provider/v1/@marked.example.com", "/provider@marked.example.com/v1/x", "/provider/v1/messages?a#marked", "/provider/v1/messages#marked",
		"/provider/v1/\x80", "/provider/v1/messages?\xff",
		"http://marked.example.com/provider/v1/messages", "https://" + apiHost + "/provider/v1/messages", "http://" + apiHost + "@marked.example.com/v1/x",
		"*", "marked.example.com:443",
	} {
		ask("the target "+target, "GET "+target+" HTTP/1.1\r\nHost: "+apiHost+"\r\n\r\n", refusePath)
	}
	for _, target := range []string{"provider/v1/messages", "/provider/v1/%zz"} {
		ask("the target "+target, "GET "+target+" HTTP/1.1\r\nHost: x\r\n\r\n", refuseMalformed)
	}
	for _, method := range []string{"PUT", "DELETE", "PATCH", "OPTIONS", "TRACE", "get", "connect", "MARKED"} {
		answer := r.raw(method + " /provider/v1/messages HTTP/1.1\r\nHost: x\r\n\r\n")
		r.own(method, answer, 405, refuseMethod.text)
		if !strings.Contains(answer, "\r\nAllow: GET, HEAD, POST\r\n") {
			t.Errorf("%s: %q", method, answer)
		}
	}
	post := "POST /provider/v1/messages HTTP/1.1\r\nHost: x\r\n"
	ask("HTTP/1.0", "GET /provider/v1/models HTTP/1.0\r\n\r\n", refuseVersion)
	ask("two hosts", getModels+"Host: marked\r\n\r\n", refuseMalformed)
	ask("a space before the colon", getModels+"X-Api-Key : marked\r\n\r\n", refuseMalformed)
	ask("a name that is no token", getModels+"X(Marked): 1\r\n\r\n", refuseMalformed)
	ask("a folded line", getModels+"X-Marked: a\r\n X-Api-Key: marked\r\nX-Other: \x7f\r\n\r\n", refuseMalformed)
	ask("a control character", getModels+"X-Marked: a\x01b\r\n\r\n", refuseMalformed)
	ask("a bare return", getModels+"X-Marked: a\rX-Api-Key: marked\r\n\r\n", refuseMalformed)
	ask("two lengths", post+"Content-Length: 1\r\nContent-Length: 2\r\n\r\nab", refuseMalformed)
	ask("a negative length", post+"Content-Length: -1\r\n\r\n", refuseMalformed)
	ask("another encoding", post+"Transfer-Encoding: gzip, chunked\r\n\r\n0\r\n\r\n", refuseMalformed)
	ask("a GET with a body", getModels+"Content-Length: 1\r\n\r\na", refuseBody)
	ask("another expectation", post+"Expect: marked\r\nContent-Length: 1\r\n\r\na", refuseExpect)
	ask("a long header", getModels+"X-Marked: "+strings.Repeat("a", providerMaxHeader)+"\r\n\r\n", refuseOversized)
	ask("a body over the limit", post+fmt.Sprintf("Content-Length: %d\r\n\r\n", providerMaxBody+1), refuseTooLarge)
	if got := r.raw("HEAD /v1/messages HTTP/1.1\r\n\r\n"); !strings.HasPrefix(got, "HTTP/1.1 404 ") || !strings.HasSuffix(got, "\r\n\r\n") {
		t.Errorf("HEAD: %q", got)
	}
	if got := r.addresses(); len(got) != 0 || r.conns.Load() != 0 {
		t.Errorf("connected to %q", got)
	}
}

// TestProviderTakesOneRequest: what a client hides behind its request is
// neither a part of it nor another request.
func TestProviderTakesOneRequest(t *testing.T) {
	var seen []string
	r := newRoute(t, routeSetup{}, func(w http.ResponseWriter, q *http.Request) {
		b, _ := io.ReadAll(q.Body)
		seen = append(seen, fmt.Sprintf("%s %s %q %q", q.Method, q.RequestURI, b, q.Trailer))
	})
	hidden := "DELETE /v1/marked HTTP/1.1\r\nHost: x\r\n\r\n"
	post := "POST /provider/v1/messages HTTP/1.1\r\nHost: x\r\n"
	for _, text := range []string{
		post + "Content-Length: 2\r\n\r\nab" + hidden,
		post + "Transfer-Encoding: chunked\r\nContent-Length: 500\r\n\r\n2\r\nab\r\n0\r\nX-Api-Key: marked\r\n\r\n" + hidden,
		"GET /provider/v1/messages HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n" + hidden,
	} {
		if got := r.raw(text); !strings.HasPrefix(got, "HTTP/1.1 200 OK\r\n") || strings.Count(got, "HTTP/1.1") != 1 {
			t.Errorf("%q", got)
		}
	}
	if want := []string{`POST /v1/messages "ab" map[]`, `POST /v1/messages "ab" map[]`, `GET /v1/messages "" map[]`}; !slices.Equal(seen, want) {
		t.Errorf("the provider got %q, want %q", seen, want)
	}
}

func TestProviderStreams(t *testing.T) {
	next := make(chan struct{})
	r := newRoute(t, routeSetup{}, func(w http.ResponseWriter, q *http.Request) {
		io.Copy(io.Discard, q.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		for i := range 5 {
			<-next
			fmt.Fprintf(w, "event: e\ndata: %d\n\n", i)
			w.(http.Flusher).Flush()
		}
		<-next
	})
	answer, err := r.client().Post("http://x/provider/v1/messages", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err) // the header did not come before the first event
	}
	defer answer.Body.Close()
	for i := range 5 {
		next <- struct{}{}
		want := fmt.Sprintf("event: e\ndata: %d\n\n", i)
		got := make([]byte, len(want))
		if _, err := io.ReadFull(answer.Body, got); err != nil || string(got) != want {
			t.Fatalf("event %d: %q, %v", i, got, err)
		}
	}
	next <- struct{}{}
	if rest, err := io.ReadAll(answer.Body); err != nil || len(rest) != 0 {
		t.Errorf("the end: %q, %v", rest, err)
	}
}

func TestProviderAnswerForms(t *testing.T) {
	r := newRoute(t, routeSetup{}, func(w http.ResponseWriter, q *http.Request) {
		switch q.URL.Path {
		case "/v1/204":
			w.WriteHeader(204)
		case "/v1/304":
			w.WriteHeader(304)
		case "/v1/529":
			w.WriteHeader(529)
			io.WriteString(w, "busy")
		case "/v1/empty":
		case "/v1/cut":
			w.Header().Set("Content-Length", "100")
			io.WriteString(w, "part")
		case "/v1/cut-stream":
			io.WriteString(w, "part")
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		default:
			w.Header().Set("Content-Length", "4")
			io.WriteString(w, "text")
		}
	})
	for _, c := range []struct {
		method, path string
		status       int
		body         string
		whole        bool
	}{
		{"GET", "204", 204, "", true}, {"GET", "304", 304, "", true}, {"GET", "529", 529, "busy", true}, {"GET", "empty", 200, "", true},
		{"HEAD", "text", 200, "", true}, {"GET", "text", 200, "text", true}, {"POST", "text", 200, "text", true},
		{"GET", "cut", 200, "part", false}, {"GET", "cut-stream", 200, "part", false},
	} {
		q, _ := http.NewRequest(c.method, "http://x/provider/v1/"+c.path, nil)
		answer, err := r.client().Do(q)
		if err != nil {
			t.Errorf("%s %s: %v", c.method, c.path, err)
			continue
		}
		body, err := io.ReadAll(answer.Body)
		answer.Body.Close()
		if answer.StatusCode != c.status || string(body) != c.body || (err == nil) != c.whole {
			t.Errorf("%s %s: %d %q %v", c.method, c.path, answer.StatusCode, body, err)
		}
		if c.method == "HEAD" && answer.ContentLength != 4 {
			t.Errorf("HEAD: the length %d", answer.ContentLength)
		}
	}
	r.waitLine("method=GET status=200 seconds=N end=upstream-closed")
}

func TestProviderFollowsNoRedirect(t *testing.T) {
	var seen atomic.Int32
	r := newRoute(t, routeSetup{}, func(w http.ResponseWriter, q *http.Request) {
		seen.Add(1)
		var code int
		fmt.Sscanf(q.URL.Path, "/v1/%d", &code)
		if code == 101 {
			c, _, _ := w.(http.Hijacker).Hijack()
			io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: marked\r\n\r\nmarked")
			c.Close()
			return
		}
		w.Header().Set("Location", "https://"+hostA+"/marked")
		w.WriteHeader(code)
	})
	codes := []int{101, 300, 301, 302, 303, 305, 307, 308, 399}
	for _, code := range codes {
		r.own(fmt.Sprint(code), r.raw(fmt.Sprintf("GET /provider/v1/%d HTTP/1.1\r\nHost: x\r\n\r\n", code)), 502, refuseRedirect.text)
	}
	if got := r.addresses(); int(seen.Load()) != len(codes) || len(got) != len(codes) || slices.Contains(got, addrB+":443") {
		t.Errorf("the provider got %d requests, connected to %q", seen.Load(), got)
	}
}

func TestProviderReadsTheKeyEachTime(t *testing.T) {
	var key func() (string, error)
	r := newRoute(t, routeSetup{key: func() (string, error) { return key() }}, func(w http.ResponseWriter, q *http.Request) {
		if q.Header.Get("X-Api-Key") == "second-made-up-key" {
			io.WriteString(w, "changed")
		}
	})
	for name, f := range map[string]func() (string, error){
		"empty":      func() (string, error) { return "", nil },
		"failing":    func() (string, error) { return testKey, errors.New("cannot read " + testKey) },
		"panicking":  func() (string, error) { panic("the key is " + testKey) },
		"two lines":  func() (string, error) { return testKey + "\r\nX-Marked: 1", nil },
		"a line end": func() (string, error) { return testKey + "\n", nil },
		"not ASCII":  func() (string, error) { return testKey + "\u00e9", nil },
	} {
		key = f
		r.own(name, r.raw(getModels+"\r\n"), 503, "the API key of this agent cannot be read")
	}
	if got := r.addresses(); len(got) != 0 {
		t.Errorf("connected to %q without a key", got)
	}
	r.waitLine("provider method=GET status=503 seconds=N end=key uid=")
	for _, k := range []string{testKey, "second-made-up-key"} {
		key = func() (string, error) { return k, nil }
		if got := r.raw(getModels + "\r\n"); !strings.HasPrefix(got, "HTTP/1.1 200 OK\r\n") || strings.HasSuffix(got, "changed") != (k != testKey) {
			t.Errorf("%q", got)
		}
	}
}

// TestProviderHidesAnEchoedKey: a provider that sends the key back does not
// bring it to the agent.
func TestProviderHidesAnEchoedKey(t *testing.T) {
	r := newRoute(t, routeSetup{}, func(w http.ResponseWriter, q *http.Request) {
		key := q.Header.Get("X-Api-Key")
		switch q.URL.Path {
		case "/v1/header":
			w.Header()["X-Echo"] = []string{"fine", "Bearer " + key + "."}
			w.Header()["X-"+key] = []string{"1"}
			w.Header().Set("X-Upper", strings.ToUpper(key))
			w.Header().Set("X-Kept", "1")
			io.WriteString(w, "text")
		case "/v1/status":
			c, _, _ := w.(http.Hijacker).Hijack()
			io.WriteString(c, "HTTP/1.1 401 no "+key+"\r\nContent-Length: 4\r\n\r\ntext")
			c.Close()
		case "/v1/length":
			w.Header().Set("Content-Length", fmt.Sprint(2*len(key)+2))
			io.WriteString(w, key+"ab"+key)
		case "/v1/pieces":
			for _, c := range []byte("ma" + key + "de" + key[:5]) {
				w.Write([]byte{c})
				w.(http.Flusher).Flush()
			}
		}
	})
	stars := strings.Repeat("*", len(testKey))
	for path, want := range map[string]string{"header": "text", "status": "text", "length": stars + "ab" + stars, "pieces": "ma" + stars + "de" + testKey[:5]} {
		answer, err := r.client().Get("http://x/provider/v1/" + path)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(answer.Body)
		answer.Body.Close()
		if err != nil || string(body) != want {
			t.Errorf("%s: %q, %v, want %q", path, body, err, want)
		}
		if all := fmt.Sprint(answer.Status, answer.Header); strings.Contains(strings.ToLower(all), testKey) {
			t.Errorf("%s: %q", path, all)
		}
		if path == "header" && answer.Header.Get("X-Kept") != "1" {
			t.Errorf("another header is gone: %q", answer.Header)
		}
	}
}

func TestMasker(t *testing.T) {
	const key = "aab-aac"
	for _, text := range []string{"", "a", key, "aaab-aac", key + key, "aab-aaab-aac", "xaab-aacx", "aab-aa", "data: 1\n\n"} {
		want := strings.ReplaceAll(text, key, "*******")
		for size := 1; size <= len(text)+1; size++ {
			m, got := masker{key: []byte(key)}, ""
			for rest := text; ; rest = rest[size:] {
				if len(rest) <= size {
					got += string(m.next([]byte(rest), true))
					break
				}
				got += string(m.next([]byte(rest[:size]), false))
			}
			if got != want {
				t.Errorf("%q in pieces of %d: %q", text, size, got)
			}
		}
	}
	m := masker{key: []byte(key)}
	if got := m.next([]byte("data: a\n\n"), false); string(got) != "data: a\n\n" {
		t.Errorf("held back: %q", got)
	}
}

// TestProviderChecksTheServer: a server that cannot show that it is the API
// host gets no request.
func TestProviderChecksTheServer(t *testing.T) {
	for name, c := range map[string]struct {
		setup routeSetup
		want  refusal
	}{
		"not trusted":  {routeSetup{distrust: true}, refuseCertificate},
		"another name": {routeSetup{names: []string{hostA, "example.com", "*.api.example.com"}}, refuseCertificate},
		"expired":      {routeSetup{expired: true}, refuseCertificate},
		"old TLS":      {routeSetup{oldTLS: true}, refuseUnreached},
		"private":      {routeSetup{address: "192.168.1.10"}, refuseUnreached},
		"loopback":     {routeSetup{address: "127.0.0.1"}, refuseUnreached},
		"metadata":     {routeSetup{address: "169.254.169.254"}, refuseUnreached},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRoute(t, c.setup, func(http.ResponseWriter, *http.Request) { t.Error("the server got a request") })
			r.own(name, r.raw(getModels+"\r\n"), c.want.status, c.want.text)
			if got := r.addresses(); c.setup.address != "" && len(got) != 0 {
				t.Errorf("connected to %q", got)
			}
		})
	}
}

func TestProviderIgnoresProxyVariables(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	var asked atomic.Int32
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			asked.Add(1)
			c.Close()
		}
	}()
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
		t.Setenv(name, "http://"+l.Addr().String())
	}
	r := newRoute(t, routeSetup{tune: func(p *provider) {
		// The standard library reads the variables only once in a process, so the
		// request alone does not show it.
		if p.transport.Proxy != nil {
			t.Error("the transport has a proxy function")
		}
	}}, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "direct") })
	if got := r.raw(getModels + "\r\n"); !strings.HasSuffix(got, "direct") || asked.Load() != 0 {
		t.Errorf("%q, the proxy was asked %d times", got, asked.Load())
	}
}

func TestProviderBodyLimit(t *testing.T) {
	var whole atomic.Int32
	r := newRoute(t, routeSetup{tune: func(p *provider) {
		if p.maxBody != 64<<20 {
			t.Errorf("the limit is %d", p.maxBody)
		}
		p.maxBody = 100000
	}}, func(w http.ResponseWriter, q *http.Request) {
		if n, err := io.Copy(io.Discard, q.Body); err == nil {
			whole.Add(1)
			fmt.Fprint(w, n)
		}
	})
	chunked := func(n int) string {
		return "POST /provider/v1/messages HTTP/1.1\r\nHost: x\r\nTransfer-Encoding: chunked\r\n\r\n" + fmt.Sprintf("%x\r\n%s\r\n0\r\n\r\n", n, strings.Repeat("b", n))
	}
	if got := r.raw(chunked(100000)); !strings.HasSuffix(got, "\r\n\r\n100000") {
		t.Errorf("a body at the limit: %q", got)
	}
	r.own("a chunked body over the limit", r.raw(chunked(100001)), 413, refuseTooLarge.text)
	r.own("a broken chunk", r.raw("POST /provider/v1/messages HTTP/1.1\r\nHost: x\r\nTransfer-Encoding: chunked\r\n\r\nzz\r\nmarked"), 400, refuseBody.text)
	if n := whole.Load(); n != 1 {
		t.Errorf("the provider got %d whole bodies, want 1", n)
	}
}

// TestProviderRefusalReachesASendingClient: a client that sends a long body
// gets the refusal and not a reset.
func TestProviderRefusalReachesASendingClient(t *testing.T) {
	r := newRoute(t, routeSetup{key: func() (string, error) { return "", nil }}, nil)
	answer, err := r.client().Post("http://x/provider/v1/messages", "text/plain", bytes.NewReader(make([]byte, 8<<20)))
	if err != nil {
		t.Fatal(err)
	}
	answer.Body.Close()
	if answer.StatusCode != 503 {
		t.Errorf("%v", answer.Status)
	}
}

func TestProviderExpect(t *testing.T) {
	r := newRoute(t, routeSetup{}, func(w http.ResponseWriter, q *http.Request) { io.Copy(w, q.Body) })
	c := r.open("POST /provider/v1/messages HTTP/1.1\r\nHost: x\r\nExpect: 100-continue\r\nContent-Length: 4\r\n\r\n")
	in := bufio.NewReader(c)
	first, err := http.ReadResponse(in, nil)
	if err != nil || first.StatusCode != 100 || first.Header.Get("Ataniq-Egress") != testSignature {
		t.Fatalf("%v, %v", first, err)
	}
	io.WriteString(c, "body")
	if rest, err := io.ReadAll(in); err != nil || !strings.HasPrefix(string(rest), "HTTP/1.1 200 OK\r\n") || !strings.HasSuffix(string(rest), "\r\n\r\nbody") {
		t.Errorf("%q, %v", rest, err)
	}
}

// TestProviderEarlyAnswer: an answer that comes before the whole body does not
// wait for the rest.
func TestProviderEarlyAnswer(t *testing.T) {
	r := newRoute(t, routeSetup{}, func(w http.ResponseWriter, _ *http.Request) {
		c, _, _ := w.(http.Hijacker).Hijack()
		defer c.Close()
		io.WriteString(c, "HTTP/1.1 429 Too Many Requests\r\nContent-Length: 4\r\n\r\nlate")
	})
	got := r.raw("POST /provider/v1/messages HTTP/1.1\r\nHost: x\r\nContent-Length: 9000\r\n\r\npart")
	if !strings.HasPrefix(got, "HTTP/1.1 429 ") || !strings.HasSuffix(got, "\r\n\r\nlate") {
		t.Errorf("%q", got)
	}
}

func TestProviderTimeLimits(t *testing.T) {
	hold := func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/v1/started" {
			io.WriteString(w, "part")
			w.(http.Flusher).Flush()
		}
		io.Copy(io.Discard, q.Body)
		<-q.Context().Done()
	}
	t.Run("wait", func(t *testing.T) {
		r := newRoute(t, routeSetup{tune: func(p *provider) {
			if p.transport.ResponseHeaderTimeout != 10*time.Minute {
				t.Errorf("the wait is %v", p.transport.ResponseHeaderTimeout)
			}
			p.transport.ResponseHeaderTimeout = 50 * time.Millisecond
		}}, hold)
		r.own("wait", r.raw(getModels+"\r\n"), 504, refuseWait.text)
	})
	t.Run("idle", func(t *testing.T) {
		r := newRoute(t, routeSetup{tune: func(p *provider) {
			if p.idle != 15*time.Minute {
				t.Errorf("the idle limit is %v", p.idle)
			}
			p.idle = time.Second
		}}, hold)
		r.own("a body that stands still", r.raw("POST /provider/v1/messages HTTP/1.1\r\nHost: x\r\nContent-Length: 9\r\n\r\npart"), 408, refuseIdle.text)
		if got := r.raw("GET /provider/v1/started HTTP/1.1\r\nHost: x\r\n\r\n"); !strings.HasSuffix(got, "\r\n\r\n4\r\npart\r\n") {
			t.Errorf("an answer that stands still: %q", got)
		}
		r.waitLine("method=GET status=200 seconds=N end=idle")
	})
	t.Run("idle reader", func(t *testing.T) {
		r := newRoute(t, routeSetup{tune: func(p *provider) { p.idle = 200 * time.Millisecond }}, func(w http.ResponseWriter, q *http.Request) {
			for q.Context().Err() == nil {
				w.Write(make([]byte, 64<<10))
			}
		})
		r.open(getModels + "\r\n")
		r.waitLine("end=idle")
	})
	t.Run("moving", func(t *testing.T) {
		r := newRoute(t, routeSetup{tune: func(p *provider) { p.idle = time.Second }}, func(w http.ResponseWriter, _ *http.Request) {
			for range 15 {
				time.Sleep(100 * time.Millisecond)
				io.WriteString(w, ".")
				w.(http.Flusher).Flush()
			}
		})
		if got := r.raw(getModels + "\r\n"); !strings.HasSuffix(got, "0\r\n\r\n") {
			t.Errorf("an answer longer than the idle limit: %q", got)
		}
	})
	t.Run("header", func(t *testing.T) {
		p, err := newProvider(Config{APIHost: apiHost, APIKey: func() (string, error) { return testKey, nil }, Signature: testSignature}, fakeDialer(nil, nil))
		if err != nil {
			t.Fatal(err)
		}
		s, err := egressproxy.New(egressproxy.Config{Hosts: []string{hostA}, Port: port, Signature: testSignature, Dialer: fakeDialer(nil, nil), Log: func(string) {},
			DialTime: time.Second, HeaderTime: 100 * time.Millisecond, Caller: func(net.Conn) (uint32, error) { return 1, nil }, Plain: p.serve})
		if err != nil {
			t.Fatal(err)
		}
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		served := make(chan error, 1)
		go func() { served <- s.Serve(ctx, l) }()
		defer func() { cancel(); <-served }()
		c, err := net.Dial("tcp", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		io.WriteString(c, getModels)
		b, _ := io.ReadAll(c)
		(&route{t: t}).own("header", string(b), 408, refuseHeaderTime.text)
	})
}

// TestProviderEndsWithItsSides: the request to the provider ends when the
// client leaves and when the agent's helper ends.
func TestProviderEndsWithItsSides(t *testing.T) {
	for _, path := range []string{"waiting", "started"} {
		for _, side := range []string{"client", "server"} {
			t.Run(path+" "+side, func(t *testing.T) {
				arrived, ended := make(chan struct{}), make(chan struct{})
				r := newRoute(t, routeSetup{}, func(w http.ResponseWriter, q *http.Request) {
					if path == "started" {
						io.WriteString(w, "part")
						w.(http.Flusher).Flush()
					}
					close(arrived)
					<-q.Context().Done()
					close(ended)
				})
				c := r.open("GET /provider/v1/" + path + " HTTP/1.1\r\nHost: x\r\n\r\n")
				<-arrived
				if path == "started" {
					if _, err := io.ReadAtLeast(c, make([]byte, 500), 10); err != nil {
						t.Fatal(err)
					}
				}
				if side == "client" {
					c.Close()
				} else {
					r.stop()
				}
				select {
				case <-ended:
				case <-time.After(5 * time.Second):
					t.Fatal("the request to the provider went on")
				}
				status := map[string]string{"waiting": "0", "started": "200"}[path]
				end := map[string]string{"client": "client-closed", "server": "shutdown"}[side]
				r.waitLine("provider method=GET status=" + status + " seconds=N end=" + end)
			})
		}
	}
}

// TestProviderLines: requests that the provider did not answer share the budget
// of the refusal lines, the others are always logged.
func TestProviderLines(t *testing.T) {
	r := newRoute(t, routeSetup{}, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(404) })
	for range 8 {
		r.raw("GET /marked HTTP/1.1\r\nHost: marked\r\n\r\n")
		connect(t, r.a.Path(), hostB+":443")
	}
	for range 12 {
		r.raw("GET /provider/v1/marked?marked HTTP/1.1\r\nX-Marked: marked\r\n\r\n")
	}
	r.stop()
	count := map[string]int{}
	for _, line := range strings.Split(r.lines(), "\n") {
		count[strings.Split(line, " uid=")[0]]++
	}
	path, connects := count["provider method=GET status=404 seconds=N end=path"], count["refused reason=not-listed"]
	if path+connects != 10 || path == 0 || connects == 0 || count["refused-held count=6"] != 1 || count["provider method=GET status=404 seconds=N end=answered"] != 12 {
		t.Errorf("the journal: %q", r.log.text())
	}
}

// TestProviderPanicIsSilent: a panic ends the one request and shows no text.
func TestProviderPanicIsSilent(t *testing.T) {
	r := newRoute(t, routeSetup{tune: func(p *provider) { p.transport = nil }}, nil)
	if got := r.raw(getModels + "\r\n"); got != "" {
		t.Errorf("%q", got)
	}
	r.waitLine("provider method=GET status=0 seconds=N end=internal")
	if status, _ := connect(t, r.a.Path(), hostB+":443"); status != "403 Forbidden" {
		t.Errorf("after the panic: %q", status)
	}
}

// TestProviderBesideTunnels: the route opens no tunnel to its host, and the
// tunnels work beside it.
func TestProviderBesideTunnels(t *testing.T) {
	r := newRoute(t, routeSetup{names: []string{apiHost, hostA}}, func(w http.ResponseWriter, q *http.Request) { io.WriteString(w, q.Host) })
	if status, signed := connect(t, r.a.Path(), apiHost+":443"); status != "403 Forbidden" || !signed {
		t.Errorf("a tunnel to the API host: %q, signed %v", status, signed)
	}
	if got, err := get(t, r.a.Path(), hostA); err != nil || got != hostA {
		t.Errorf("a tunnel to a listed host: %q, %v", got, err)
	}
}

func TestProviderConfig(t *testing.T) {
	key := func() (string, error) { return testKey, nil }
	folder := privateFolder(t)
	for name, c := range map[string]Config{
		"no host":     {APIKey: key},
		"no key":      {APIHost: apiHost},
		"address":     {APIHost: addrA, APIKey: key},
		"port":        {APIHost: apiHost + ":443", APIKey: key},
		"URL":         {APIHost: "https://" + apiHost, APIKey: key},
		"path":        {APIHost: apiHost + "/v1", APIKey: key},
		"wildcard":    {APIHost: "*.example.com", APIKey: key},
		"upper case":  {APIHost: "API.example.com", APIKey: key},
		"last dot":    {APIHost: apiHost + ".", APIKey: key},
		"local name":  {APIHost: "api.local", APIKey: key},
		"one label":   {APIHost: "localhost", APIKey: key},
		"hex address": {APIHost: "127.0.0.0x1", APIKey: key},
	} {
		c.Folder, c.Hosts, c.Signature, c.Log = folder, []string{hostA}, testSignature, func(string) {}
		if a, err := Listen(c); err == nil {
			a.Close()
			t.Errorf("%s: accepted", name)
		}
	}
	if left, err := os.ReadDir(folder); err != nil || len(left) != 0 {
		t.Errorf("a refusal left %v, %v", left, err)
	}
}

func TestNoProviderRouteWithoutAKey(t *testing.T) {
	a, _ := start(t, newUpstream(t), privateFolder(t), &journal{}, hostA)
	c, err := net.Dial("unix", a.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	io.WriteString(c, getModels+"\r\n")
	got, _ := io.ReadAll(c)
	if want := "HTTP/1.1 405 Method Not Allowed\r\nAtaniq-Egress: " + testSignature + "\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"; string(got) != want {
		t.Errorf("%q", got)
	}
}
