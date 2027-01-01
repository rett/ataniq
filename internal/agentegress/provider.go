package agentegress

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ataniq/internal/egressproxy"
	"ataniq/internal/leadsandbox/sandboxnet"
)

// ProviderPrefix is the path below which the provider route serves the API.
const ProviderPrefix = "/provider"

const (
	providerMaxHeader = 32 << 10
	providerMaxBody   = 64 << 20
	// providerWait bounds the time from the whole request to the start of the
	// provider's answer.
	providerWait = 10 * time.Minute
	// providerIdle is the default of egressproxy.Config.Idle.
	providerIdle = 15 * time.Minute

	providerAnswerTime = 2 * time.Second
	// providerLinger bounds the read of what a client still sends after its
	// answer, so that the close does not take the answer away from it.
	providerLinger = 2 * time.Second
)

// provider is the route to the API of Config.APIHost. Each connection carries
// one request.
type provider struct {
	host      string
	key       func() (string, error)
	signature string
	transport *http.Transport
	maxBody   int64
	idle      time.Duration
}

func newProvider(c Config, d egressproxy.Dialer) (*provider, error) {
	if c.APIKey == nil || c.APIHost == "" {
		return nil, errors.New("agentegress: an API host and the function for its key go together")
	}
	if !egressproxy.PublicName(c.APIHost) {
		return nil, fmt.Errorf("agentegress: the API host %q is not the exact lower-case name of a public host", c.APIHost)
	}
	address := net.JoinHostPort(c.APIHost, fmt.Sprint(port))
	p := &provider{host: c.APIHost, key: c.APIKey, signature: c.Signature, maxBody: providerMaxBody, idle: providerIdle}
	p.transport = &http.Transport{
		// The address is fixed here and not taken from a request.
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			ctx, cancel := context.WithTimeout(ctx, sandboxnet.ProxyDialTimeout)
			defer cancel()
			return d.DialContext(ctx, "tcp", address)
		},
		// No Proxy function: the process's variables do not count.
		TLSClientConfig:        &tls.Config{ServerName: c.APIHost, MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  providerWait,
		MaxResponseHeaderBytes: 64 << 10,
		// One connection for each request. The transport sends nothing twice
		// then, and never logs what it finds on an idle connection.
		DisableKeepAlives:  true,
		DisableCompression: true,
		Protocols:          new(http.Protocols),
	}
	p.transport.Protocols.SetHTTP1(true)
	if c.tuneProvider != nil {
		c.tuneProvider(p)
	}
	return p, nil
}

// refusal is an answer of the helper itself. The texts are fixed, so nothing of
// a request, an error or the key gets into one.
type refusal struct {
	status     int
	word, text string
}

var (
	refuseMalformed   = refusal{400, "malformed", "the request is malformed"}
	refuseBody        = refusal{400, "body", "the request body is malformed or not allowed here"}
	refusePath        = refusal{404, "path", "only clean paths below /provider/v1/ are served"}
	refuseMethod      = refusal{405, "method", "only GET, HEAD and POST are served"}
	refuseHeaderTime  = refusal{408, "header-time", "the request header did not arrive in time"}
	refuseIdle        = refusal{408, "idle", "the request stood still for too long"}
	refuseTooLarge    = refusal{413, "too-large", "the request body is too large"}
	refuseExpect      = refusal{417, "expect", "the expectation is not supported"}
	refuseOversized   = refusal{431, "oversized", "the request header is too large"}
	refuseUnreached   = refusal{502, "unreached", "the provider cannot be reached"}
	refuseCertificate = refusal{502, "certificate", "the provider's certificate is not valid"}
	refuseRedirect    = refusal{502, "redirect", "the provider answered with a redirect, which is not followed"}
	refuseKey         = refusal{503, "key", "the API key of this agent cannot be read"}
	refuseVersion     = refusal{505, "version", "only HTTP/1.1 is served"}
	refuseWait        = refusal{504, "wait", "the provider did not answer in time"}
)

// The causes that end an exchange early. Any other cause is the server's end.
var (
	errIdle       = errors.New("agentegress: idle")
	errClientGone = errors.New("agentegress: the client is gone")
)

// exchange is one request and its answer.
type exchange struct {
	p      *provider
	c      *egressproxy.PlainConn
	br     *bufio.Reader
	body   *clientBody
	ctx    context.Context
	cancel context.CancelCauseFunc
	idle   *time.Timer
	after  sync.WaitGroup // the goroutine that waits for the client's end

	method   string      // as the journal names it
	status   int         // of the answer; 0 when there was none
	answered atomic.Bool // the answer is the provider's
}

// serve is the egressproxy.Config.Plain of the route.
func (p *provider) serve(ctx context.Context, c *egressproxy.PlainConn) {
	start := time.Now()
	x := &exchange{p: p, c: c, method: "other"}
	x.ctx, x.cancel = context.WithCancelCause(ctx)
	x.idle = time.AfterFunc(p.idle, func() {
		x.cancel(errIdle)
		c.SetReadDeadline(time.Unix(1, 0))
		// A refusal is written after the cancel, with a deadline of its own.
		if x.answered.Load() {
			c.SetWriteDeadline(time.Unix(1, 0))
		}
	})
	end := x.run()
	line := fmt.Sprintf("provider method=%s status=%d seconds=%d end=%s", x.method, x.status, int64(time.Since(start)/time.Second), end)
	if x.answered.Load() {
		c.Log(line)
	} else {
		c.LogRefusal(line)
	}
	x.finish()
}

// run answers how the exchange ended, in a fixed word.
func (x *exchange) run() (end string) {
	// The text of a panic is dropped: it could hold a part of the request.
	defer func() {
		if recover() != nil {
			end = "internal"
		}
	}()
	r, no := x.read()
	if no != nil {
		return x.refuse(*no)
	}
	key, ok := x.p.readKey()
	if !ok {
		return x.refuse(refuseKey)
	}
	if r.Header.Get("Expect") != "" {
		x.c.SetWriteDeadline(time.Now().Add(providerAnswerTime))
		if _, err := fmt.Fprintf(x.c, "HTTP/1.1 100 Continue\r\nAtaniq-Egress: %s\r\n\r\n", x.p.signature); err != nil {
			return x.endOr("client-closed")
		}
		x.c.SetWriteDeadline(time.Time{})
	}
	path, query, _ := providerPath(r.RequestURI)
	out := &http.Request{
		Method:        r.Method,
		URL:           &url.URL{Scheme: "https", Host: x.p.host, Path: path, RawQuery: query},
		Header:        requestHeader(r.Header, key),
		ContentLength: r.ContentLength,
		Body:          x.body,
	}
	if r.ContentLength == 0 {
		out.Body = http.NoBody
		x.body.Read(nil)
	}
	answer, err := x.p.transport.RoundTrip(out.WithContext(x.ctx))
	if err != nil {
		return x.failed(err)
	}
	defer answer.Body.Close()
	if x.ctx.Err() != nil || x.body.tooLarge.Load() || x.body.broken.Load() {
		// The answer is to a request that was cut off at the same moment.
		return x.failed(nil)
	}
	if answer.StatusCode < 200 || answer.StatusCode >= 300 && answer.StatusCode < 400 && answer.StatusCode != http.StatusNotModified {
		return x.refuse(refuseRedirect)
	}
	return x.relay(answer, key)
}

// read reads the request's header and judges it. The proxy's header time still
// bounds the read.
func (x *exchange) read() (*http.Request, *refusal) {
	limited := &io.LimitedReader{R: x.c, N: providerMaxHeader}
	x.br = bufio.NewReader(limited)
	r, err := http.ReadRequest(x.br)
	if err != nil {
		var late net.Error
		switch {
		case limited.N <= 0:
			return nil, &refuseOversized
		case errors.As(err, &late) && late.Timeout():
			return nil, &refuseHeaderTime
		}
		return nil, &refuseMalformed
	}
	limited.N = math.MaxInt64
	x.c.SetReadDeadline(time.Time{})
	x.body = &clientBody{x: x, r: r.Body, left: x.p.maxBody}

	allowed := r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodPost
	if allowed {
		x.method = r.Method
	}
	expect := r.Header.Values("Expect")
	switch _, _, clean := providerPath(r.RequestURI); {
	case !r.ProtoAtLeast(1, 1):
		return nil, &refuseVersion
	case !clean:
		return nil, &refusePath
	case !allowed:
		return nil, &refuseMethod
	case !validHeader(r.Header):
		return nil, &refuseMalformed
	case r.Method != http.MethodPost && r.ContentLength != 0:
		return nil, &refuseBody
	case r.ContentLength > x.p.maxBody:
		return nil, &refuseTooLarge
	case len(expect) > 1 || len(expect) == 1 && !strings.EqualFold(expect[0], "100-continue"):
		return nil, &refuseExpect
	}
	return r, nil
}

// providerPath splits a request target into the provider's path and query. It
// judges the text as it was sent, since a parsed path hides its escapes. It
// takes no escape, no empty segment and none of dots alone, so that no server
// can read the path as another one.
func providerPath(target string) (path, query string, ok bool) {
	rest, ok := strings.CutPrefix(target, ProviderPrefix)
	if !ok {
		return "", "", false
	}
	path, query, _ = strings.Cut(rest, "?")
	below, ok := strings.CutPrefix(path, "/v1/")
	if !ok {
		return "", "", false
	}
	for segment := range strings.SplitSeq(below, "/") {
		if strings.Trim(segment, ".") == "" {
			return "", "", false
		}
		for _, c := range []byte(segment) {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
				return "", "", false
			}
		}
	}
	for _, c := range []byte(query) {
		if c <= ' ' || c > '~' || c == '#' {
			return "", "", false
		}
	}
	return path, query, true
}

// validHeader tells whether every name is an HTTP token, which the parser does
// not ask, and no value has a control character.
func validHeader(h http.Header) bool {
	for name, values := range h {
		for _, c := range []byte(name) {
			if c <= ' ' || c > '~' || strings.IndexByte(`"(),/:;<=>?@[\]{}`, c) >= 0 {
				return false
			}
		}
		for _, v := range values {
			for _, c := range []byte(v) {
				if c < ' ' && c != '\t' || c == 0x7f {
					return false
				}
			}
		}
	}
	return true
}

// readKey asks for the key. What the function says about a failure is dropped,
// a panic included: its text could hold the key.
func (p *provider) readKey() (key string, ok bool) {
	defer func() {
		if recover() != nil {
			key, ok = "", false
		}
	}()
	key, err := p.key()
	if err != nil || key == "" {
		return "", false
	}
	for _, c := range []byte(key) {
		if c <= ' ' || c > '~' {
			return "", false
		}
	}
	return key, true
}

// hopHeaders belong to one connection, or are made new for the next one.
var hopHeaders = []string{"connection", "content-length", "keep-alive", "te", "trailer", "transfer-encoding", "upgrade"}

var (
	// A client's own sign-in would send the agent's data to another account. The
	// last ones ask a server to take another method or path than the checked one.
	requestDrops = headerSet("accept-encoding", "authorization", "cookie", "cookie2", "expect", "host", "x-api-key",
		"x-http-method", "x-http-method-override", "x-method-override", "x-original-url", "x-rewrite-url")
	answerDrops = headerSet("alt-svc", "ataniq-egress", "set-cookie", "set-cookie2")
)

func headerSet(names ...string) map[string]bool {
	set := map[string]bool{}
	for _, name := range append(names, hopHeaders...) {
		set[name] = true
	}
	return set
}

// dropHeaders removes from h the headers that Connection names, the proxy-
// headers and those in drops. The transport already took the Connection header
// out of an answer that has close in it, and the names beside it stay. Some servers read an underscore in a name as a
// hyphen, so it does too.
func dropHeaders(h http.Header, drops map[string]bool) {
	for _, v := range h.Values("Connection") {
		for name := range strings.SplitSeq(v, ",") {
			h.Del(strings.TrimSpace(name))
		}
	}
	for name := range h {
		plain := strings.ReplaceAll(strings.ToLower(name), "_", "-")
		if drops[plain] || strings.HasPrefix(plain, "proxy-") {
			delete(h, name)
		}
	}
}

// requestHeader is the client's header h as the provider gets it.
func requestHeader(h http.Header, key string) http.Header {
	h = h.Clone()
	dropHeaders(h, requestDrops)
	h.Set("X-Api-Key", key)
	// The key can be found in an answer only when that is not compressed.
	h.Set("Accept-Encoding", "identity")
	if h.Get("User-Agent") == "" {
		h["User-Agent"] = nil // keeps the transport from adding its own
	}
	return h
}

// answerHeader makes the provider's header h the one that the client gets.
func answerHeader(h http.Header, key string) {
	dropHeaders(h, answerDrops)
	key = strings.ToLower(key)
	for name, values := range h {
		if strings.Contains(strings.ToLower(name+"\n"+strings.Join(values, "\n")), key) {
			delete(h, name)
		}
	}
}

// relay passes the provider's answer on, each piece as it comes.
func (x *exchange) relay(answer *http.Response, key string) string {
	x.answered.Store(true)
	x.status = answer.StatusCode
	answerHeader(answer.Header, key)
	length := answer.ContentLength
	empty := x.method == http.MethodHead || x.status == http.StatusNoContent || x.status == http.StatusNotModified
	if length >= 0 && x.status != http.StatusNoContent {
		answer.Header.Set("Content-Length", fmt.Sprint(length))
	}
	chunked := length < 0 && !empty
	if chunked {
		answer.Header.Set("Transfer-Encoding", "chunked")
	}
	answer.Header.Set("Connection", "close")

	w := bufio.NewWriterSize(x.c, 32<<10)
	// The provider's own status text could hold anything.
	fmt.Fprintf(w, "HTTP/1.1 %03d %s\r\n", x.status, http.StatusText(x.status))
	answer.Header.Write(w)
	w.WriteString("\r\n")
	if w.Flush() != nil {
		return x.endOr("client-closed")
	}
	if empty {
		return "answered"
	}
	hide := masker{key: []byte(key)}
	buf := make([]byte, 32<<10)
	for {
		n, err := answer.Body.Read(buf)
		x.idle.Reset(x.p.idle)
		if err != nil && err != io.EOF {
			// The client sees from the missing end that the answer is not whole.
			return x.endOr("upstream-closed")
		}
		piece := hide.next(buf[:n], err == io.EOF)
		switch {
		case !chunked:
			w.Write(piece)
		case len(piece) > 0:
			fmt.Fprintf(w, "%x\r\n%s\r\n", len(piece), piece)
		}
		if chunked && err == io.EOF {
			w.WriteString("0\r\n\r\n")
		}
		if w.Flush() != nil {
			return x.endOr("client-closed")
		}
		x.idle.Reset(x.p.idle)
		if err == io.EOF {
			return "answered"
		}
	}
}

// masker writes stars over the key in a stream and keeps its length. It holds
// back only an end of a piece that the key begins with.
type masker struct{ key, held []byte }

func (m *masker) next(piece []byte, last bool) []byte {
	all := append(m.held, piece...)
	all = bytes.ReplaceAll(all, m.key, bytes.Repeat([]byte("*"), len(m.key)))
	keep := 0
	if !last {
		keep = min(len(m.key)-1, len(all))
		for !bytes.HasSuffix(all, m.key[:keep]) {
			keep--
		}
	}
	m.held = bytes.Clone(all[len(all)-keep:])
	return all[:len(all)-keep]
}

// failed answers a request that got no answer of use. Nothing of err
// goes further than the choice of a fixed text.
func (x *exchange) failed(err error) string {
	var late net.Error
	var certificate *tls.CertificateVerificationError
	switch end := x.endOr(""); {
	case end == "idle":
		return x.refuse(refuseIdle)
	case end != "":
		return end
	case x.body.tooLarge.Load():
		return x.refuse(refuseTooLarge)
	case x.body.broken.Load():
		return x.refuse(refuseBody)
	case errors.As(err, &certificate):
		return x.refuse(refuseCertificate)
	case errors.As(err, &late) && late.Timeout():
		return x.refuse(refuseWait)
	}
	return x.refuse(refuseUnreached)
}

// endOr answers why the exchange was ended early, or other when it was not.
func (x *exchange) endOr(other string) string {
	switch context.Cause(x.ctx) {
	case nil:
		return other
	case errIdle:
		return "idle"
	case errClientGone:
		return "client-closed"
	}
	return "shutdown"
}

// refuse answers with no and the signature.
func (x *exchange) refuse(no refusal) string {
	x.idle.Stop()
	x.status = no.status
	body := fmt.Sprintf(`{"type":"error","error":{"type":"ataniq_egress","message":"%s"}}`+"\n", no.text)
	allow := ""
	if no.status == http.StatusMethodNotAllowed {
		allow = "Allow: GET, HEAD, POST\r\n"
	}
	head := fmt.Sprintf("HTTP/1.1 %d %s\r\nAtaniq-Egress: %s\r\n%sContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n",
		no.status, http.StatusText(no.status), x.p.signature, allow, len(body))
	if x.method == http.MethodHead {
		body = ""
	}
	x.c.SetWriteDeadline(time.Now().Add(providerAnswerTime))
	io.WriteString(x.c, head+body)
	return no.word
}

// finish closes the connection. It first takes in what the client still sends
// within providerLinger.
func (x *exchange) finish() {
	halved := x.c.CloseWrite() == nil
	x.c.SetReadDeadline(time.Now().Add(providerLinger))
	if x.body.stop() && halved {
		io.Copy(io.Discard, x.c)
	}
	x.idle.Stop()
	x.cancel(nil)
	x.c.Close()
	x.after.Wait()
}

// clientBody is the request's body as the transport reads it. The transport can
// still read it after it answered.
type clientBody struct {
	x    *exchange
	r    io.Reader
	left int64

	tooLarge, broken atomic.Bool

	mu             sync.Mutex // held while reading the connection
	ended, stopped bool
}

var errBodyStopped = errors.New("agentegress: the body is no longer read")

func (b *clientBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stopped || b.tooLarge.Load() {
		return 0, errBodyStopped
	}
	n, err := b.r.Read(p)
	b.x.idle.Reset(b.x.p.idle)
	if b.left -= int64(n); b.left < 0 {
		b.tooLarge.Store(true)
		return 0, errBodyStopped
	}
	switch {
	case err == nil || b.ended:
	case err == io.EOF:
		b.ended = true
		// The connection carries no other request, so what comes now is the
		// client's end, and nobody waits for the answer any more.
		b.x.after.Go(func() {
			io.Copy(io.Discard, b.x.br)
			b.x.cancel(errClientGone)
		})
	default:
		b.broken.Store(true)
	}
	return n, err
}

// Close does nothing, since it must not wait for a Read: stop ends the body.
func (b *clientBody) Close() error { return nil }

// stop ends the body and tells whether the client may still be sending it. A
// nil b is the body of a request that was not read.
func (b *clientBody) stop() bool {
	if b == nil {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stopped = true
	return !b.ended
}
