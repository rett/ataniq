package agentegress

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/asklink"
	"ataniq/internal/egressproxy"
	"ataniq/internal/localask"
)

const (
	yes = `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow"}}}`
	no  = `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny","message":"The user said no."}}}`

	// question is a client's JSON that gives the agent another name.
	question = `{"hook_event_name":"PermissionRequest","agent_name":"marked","tool_name":"Shell","tool_input":{"command":"rm marked"}}`

	askHead = "POST /ask HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\n"

	patience = 20 * time.Second
)

// post is a whole question request with body.
func post(body string) string {
	return askHead + fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body), body)
}

// given is the whole answer of the route with body.
func given(body string) string {
	return fmt.Sprintf("HTTP/1.1 200 OK\r\nAtaniq-Egress: %s\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
		testSignature, len(body), body)
}

var askLine = regexp.MustCompile(`^(ask end=(allowed|refused|no-decision|gone) seconds=[0-9]+ uid=[0-9]+|refused reason=[a-z-]+ uid=[0-9]+( host=[a-z.]+)?|refused-held count=[0-9]+ uid=[0-9]+|provider method=.*|tunnel host=.*)$`)

// newAskRoute serves an agent with the question route in front of ask.
func newAskRoute(t *testing.T, ask func(context.Context, []byte) ([]byte, error), tune ...func(*Config)) *route {
	t.Helper()
	r := &route{t: t, log: &journal{}}
	c := Config{Folder: privateFolder(t), Hosts: []string{hostA}, Signature: testSignature, Log: r.log.add, Ask: ask}
	for _, f := range tune {
		f(&c)
	}
	a, err := listen(c, newUpstream(t).dialer, peerUID)
	if err != nil {
		t.Fatal(err)
	}
	r.a, r.stop = a, serve(t, a)
	t.Cleanup(func() {
		r.stop()
		for _, line := range strings.Split(r.log.text(), "\n") {
			if line != "" && !askLine.MatchString(line) || strings.Contains(line, "marked") {
				t.Errorf("the journal has the line %q", line)
			}
		}
	})
	return r
}

// answerer is the service of the user, with a queue behind it.
type answerer struct {
	*localask.Queue
	t    *testing.T
	stop func()
}

func startAnswerer(t *testing.T, folder string) *answerer {
	t.Helper()
	q := localask.NewQueue(localask.Clock{Now: time.Now, After: time.After})
	s, err := asklink.Listen(folder, q.Ask)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- s.Serve(ctx) }()
	stop := sync.OnceFunc(func() {
		cancel()
		if err := <-served; err != nil {
			t.Errorf("the service: %v", err)
		}
	})
	t.Cleanup(stop)
	return &answerer{q, t, stop}
}

// open waits until n questions are open.
func (s *answerer) open(n int) []localask.Pending {
	s.t.Helper()
	late := time.After(patience)
	for {
		changed := s.Changed()
		list := s.List()
		if len(list) == n {
			return list
		}
		select {
		case <-changed:
		case <-late:
			s.t.Fatalf("%d questions are open, want %d", len(list), n)
		}
	}
}

func (s *answerer) decide(p localask.Pending, allow bool) {
	s.t.Helper()
	if err := s.Answer(p.ID, p.Digest, allow, "phone"); err != nil {
		s.t.Error(err)
	}
}

// through is the Ask of the agent notes over the service's socket in folder.
func through(folder string) func(context.Context, []byte) ([]byte, error) {
	return func(ctx context.Context, body []byte) ([]byte, error) { return asklink.Ask(ctx, folder, "notes", body) }
}

// rest reads the rest of c.
func rest(t *testing.T, c net.Conn) string {
	t.Helper()
	b, err := io.ReadAll(c)
	if err != nil {
		t.Errorf("reading the answer: %v after %q", err, b)
	}
	return string(b)
}

// TestAskWholeWay: a question goes from the client over both sockets to the
// queue, under the name that the helper knows, and the answer comes back.
func TestAskWholeWay(t *testing.T) {
	folder := privateFolder(t)
	s := startAnswerer(t, folder)
	r := newAskRoute(t, through(folder))
	for _, allow := range []bool{true, false} {
		c := r.open(post(question))
		p := s.open(1)[0]
		if p.Agent != "notes" || p.Tool != "Shell" || p.Fields[0].Lines[0] != "rm marked" {
			t.Errorf("the user sees %+v", p)
		}
		s.decide(p, allow)
		want := given(no)
		if allow {
			want = given(yes)
		}
		if got := rest(t, c); got != want {
			t.Errorf("allow %v: %q", allow, got)
		}
	}
	r.waitLine("ask end=allowed seconds=N uid=")
	r.waitLine("ask end=refused seconds=N uid=")

	// An ordinary HTTP client, and the largest question there is.
	got := make(chan string, 1)
	go func() {
		largest := question + strings.Repeat(" ", localask.MaxInput-len(question))
		answer, err := r.client().Post("http://x/ask", "application/json; charset=utf-8", strings.NewReader(largest))
		if err != nil {
			got <- err.Error()
			return
		}
		defer answer.Body.Close()
		b, _ := io.ReadAll(answer.Body)
		got <- string(b)
	}()
	s.decide(s.open(1)[0], true)
	if got := <-got; got != yes {
		t.Errorf("an HTTP client: %q", got)
	}
}

// TestAskClientGone: the question is withdrawn at once, also by a half-close
// and behind a second request, and a late answer does not count.
func TestAskClientGone(t *testing.T) {
	folder := privateFolder(t)
	s := startAnswerer(t, folder)
	r := newAskRoute(t, through(folder))
	for name, leave := range map[string]func(c *net.UnixConn){
		"close":          func(c *net.UnixConn) { c.Close() },
		"half close":     func(c *net.UnixConn) { c.CloseWrite() },
		"second request": func(c *net.UnixConn) { io.WriteString(c, post(question)); c.Close() },
	} {
		c := r.open(post(question))
		p := s.open(1)[0]
		leave(c)
		s.open(0)
		if err := s.Answer(p.ID, p.Digest, true, "phone"); !errors.Is(err, localask.ErrEnded) {
			t.Errorf("%s: a late answer: %v", name, err)
		}
	}
	r.stop()
	if got := strings.Count(r.lines(), "ask end=gone seconds=N uid="); got != 3 {
		t.Errorf("the journal: %q", r.log.text())
	}
}

// TestAskMoreAfterTheBody: what comes after the body is dropped, and the question
// stays open until its answer.
func TestAskMoreAfterTheBody(t *testing.T) {
	folder := privateFolder(t)
	s := startAnswerer(t, folder)
	r := newAskRoute(t, through(folder))
	c := r.open(post(question))
	p := s.open(1)[0]
	if _, err := io.WriteString(c, post(question)); err != nil {
		t.Fatal(err)
	}
	raw, err := c.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	// Until the route has read all of it: a close before that would be a reset.
	for end, left := time.Now().Add(patience), 1; left > 0; time.Sleep(time.Millisecond) {
		if cerr := raw.Control(func(fd uintptr) { left, err = unix.IoctlGetInt(int(fd), unix.SIOCOUTQ) }); cerr != nil || err != nil {
			t.Fatal(cerr, err)
		}
		if time.Now().After(end) {
			t.Fatalf("the route leaves %d bytes unread", left)
		}
	}
	s.decide(p, true)
	if got := rest(t, c); got != given(yes) {
		t.Errorf("the answer is %q", got)
	}
}

// TestAskServiceGone: without the service, and when it ends in the middle, the
// client decides itself. After a restart the next question is answered.
func TestAskServiceGone(t *testing.T) {
	folder := privateFolder(t)
	r := newAskRoute(t, through(folder))
	begin := time.Now()
	if got := r.raw(post(question)); got != given("{}") || time.Since(begin) > 3*time.Second {
		t.Errorf("no service: %q after %v", got, time.Since(begin))
	}
	s := startAnswerer(t, folder)
	c := r.open(post(question))
	s.open(1)
	s.stop()
	if got := rest(t, c); got != given("{}") {
		t.Errorf("the service ended: %q", got)
	}
	s = startAnswerer(t, folder)
	c = r.open(post(question))
	s.decide(s.open(1)[0], true)
	if got := rest(t, c); got != given(yes) {
		t.Errorf("after the restart: %q", got)
	}
	r.waitLine("ask end=no-decision seconds=N uid=")
}

// tunnel opens a tunnel to hostA with its TLS session, or answers the status.
func (r *route) tunnel() (*tls.Conn, string) {
	r.t.Helper()
	c := r.open("CONNECT " + hostA + ":443 HTTP/1.1\r\n\r\n")
	answer, err := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: "CONNECT"})
	if err != nil {
		r.t.Fatal(err)
	}
	if answer.StatusCode != 200 {
		return nil, answer.Status
	}
	secured := tls.Client(c, &tls.Config{ServerName: hostA, InsecureSkipVerify: true})
	if err := secured.Handshake(); err != nil {
		r.t.Fatal(err)
	}
	return secured, answer.Status
}

// TestAskAndTunnelsHaveTheirOwnPlaces: all places of the one leave all of the
// other, in both orders, and a place comes back when its user ends.
func TestAskAndTunnelsHaveTheirOwnPlaces(t *testing.T) {
	folder := privateFolder(t)
	s := startAnswerer(t, folder)
	r := newAskRoute(t, through(folder))
	var asking []net.Conn
	askAll := func() {
		t.Helper()
		for range askMaxOpen {
			asking = append(asking, r.open(post(question)))
		}
		s.open(askMaxOpen)
		if got := r.raw(post(question)); got != given("{}") {
			t.Errorf("one question more: %q", got)
		}
	}
	var held []*tls.Conn
	tunnelAll := func() {
		t.Helper()
		for end := time.Now().Add(patience); len(held) < maxTunnels; {
			c, status := r.tunnel()
			if c != nil {
				held = append(held, c)
			} else if time.Now().After(end) {
				t.Fatalf("%d tunnels beside %d questions: %s", len(held), len(asking), status)
			} else {
				time.Sleep(50 * time.Millisecond) // the last ones may still be closing
			}
		}
		if c, status := r.tunnel(); c != nil || status != "502 Bad Gateway" {
			t.Errorf("one tunnel more: %s", status)
		}
	}
	free := func() {
		t.Helper()
		for _, c := range held {
			c.NetConn().Close()
		}
		for _, c := range asking {
			c.Close()
		}
		held, asking = nil, nil
		s.open(0)
	}
	askAll()
	tunnelAll()
	s.decide(s.open(askMaxOpen)[0], true)
	s.open(askMaxOpen - 1)
	r.waitLine("ask end=allowed") // before the clients leave
	free()

	tunnelAll()
	askAll()
	free()
}

// TestAskRefuses: none of these is a question, so nobody is asked.
func TestAskRefuses(t *testing.T) {
	r := newAskRoute(t, func(context.Context, []byte) ([]byte, error) {
		t.Error("asked")
		return nil, nil
	})
	body := fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(question), question)
	bare := "POST /ask HTTP/1.1\r\nHost: x\r\n"
	for _, c := range []struct {
		name, text string
		no         refusal
	}{
		{"GET", "GET /ask HTTP/1.1\r\nHost: x\r\n\r\n", refuseAskMethod},
		{"PUT", strings.Replace(post(question), "POST", "PUT", 1), refuseAskMethod},
		{"OPTIONS", "OPTIONS /ask HTTP/1.1\r\nHost: x\r\nOrigin: http://marked\r\n\r\n", refuseAskMethod},
		{"a path below", "POST /ask/ HTTP/1.1\r\nHost: x\r\n\r\n", refuseRoute},
		{"a query", "POST /ask?a HTTP/1.1\r\nHost: x\r\n\r\n", refuseRoute},
		{"an escape", "POST /%61sk HTTP/1.1\r\nHost: x\r\n\r\n", refuseRoute},
		{"dots", "POST /x/../ask HTTP/1.1\r\nHost: x\r\n\r\n", refuseRoute},
		{"two slashes", "POST //ask HTTP/1.1\r\nHost: x\r\n\r\n", refuseRoute},
		{"a whole address", "POST http://marked/ask HTTP/1.1\r\nHost: x\r\n\r\n", refuseRoute},
		{"the provider route", getModels + "\r\n", refuseRoute},
		{"HTTP/1.0", strings.Replace(post(question), "1.1", "1.0", 1), refuseVersion},
		{"no type", bare + body, refuseType},
		{"a form", bare + "Content-Type: text/plain\r\n" + body, refuseType},
		{"another charset", bare + "Content-Type: application/json; charset=utf-16\r\n" + body, refuseType},
		{"another parameter", bare + "Content-Type: application/json; marked=1\r\n" + body, refuseType},
		{"two types", askHead + "Content-Type: application/json\r\n" + body, refuseType},
		{"no body", askHead + "\r\n", refuseBody},
		{"no chunk", askHead + "Transfer-Encoding: chunked\r\n\r\n0\r\n\r\n", refuseBody},
		{"a broken chunk", askHead + "Transfer-Encoding: chunked\r\n\r\nzz\r\nmarked", refuseBody},
		{"two lengths", askHead + "Content-Length: 1\r\nContent-Length: 2\r\n\r\nab", refuseMalformed},
		{"another encoding", askHead + "Transfer-Encoding: gzip, chunked\r\n\r\n0\r\n\r\n", refuseMalformed},
		{"a control character", askHead + "X-Marked: a\x01b\r\n" + body, refuseMalformed},
		{"two hosts", askHead + "Host: marked\r\n" + body, refuseMalformed},
		{"another expectation", askHead + "Expect: marked\r\n" + body, refuseExpect},
		{"a long header", askHead + "X-Marked: " + strings.Repeat("a", providerMaxHeader) + "\r\n\r\n", refuseOversized},
		{"a body over the limit", post(strings.Repeat("b", askMaxBody+1)), refuseTooLarge},
		{"a huge length", askHead + "Content-Length: 9000000000\r\n\r\n", refuseTooLarge},
		{"chunks over the limit", askHead + "Transfer-Encoding: chunked\r\n\r\n" + fmt.Sprintf("%x\r\n%s\r\n0\r\n\r\n", askMaxBody+1, strings.Repeat("b", askMaxBody+1)), refuseTooLarge},
	} {
		answer := r.raw(c.text)
		r.own(c.name, answer, c.no.status, c.no.text)
		if c.no.status == 405 && !strings.Contains(answer, "\r\nAllow: POST\r\n") {
			t.Errorf("%s: %q", c.name, answer)
		}
	}
	// A client that leaves in the middle of its question.
	c := r.open(askHead + "Content-Length: 100\r\n\r\npart")
	c.Close()
	if status, _ := connect(t, r.a.Path(), hostB+":443"); status != "403 Forbidden" {
		t.Errorf("another host: %q", status)
	}
}

// TestAskGarbage: a body that is no question goes to the service, which shows
// nothing of it.
func TestAskGarbage(t *testing.T) {
	folder := privateFolder(t)
	s := startAnswerer(t, folder)
	r := newAskRoute(t, through(folder))
	for _, body := range []string{"{", "marked", "\x00\xff", "{}", strings.Repeat("[", askMaxBody), `{"hook_event_name":"Stop"}`} {
		if got := r.raw(post(body)); got != given("{}") {
			t.Errorf("%.20q: %q", body, got)
		}
	}
	if open, past := s.List(), s.History(); len(open)+len(past) != 0 {
		t.Errorf("the user saw %v, %v", open, past)
	}
}

// TestAskBadAnswers: whatever Ask does wrong is no decision.
func TestAskBadAnswers(t *testing.T) {
	for name, ask := range map[string]func(context.Context, []byte) ([]byte, error){
		"an error": func(context.Context, []byte) ([]byte, error) { return []byte(yes), errors.New("marked") },
		"nothing":  func(context.Context, []byte) ([]byte, error) { return nil, nil },
		"no JSON":  func(context.Context, []byte) ([]byte, error) { return []byte(yes + "x"), nil },
		"another word": func(context.Context, []byte) ([]byte, error) {
			return []byte(strings.Replace(yes, "allow", "marked", 1)), nil
		},
		"another object":   func(context.Context, []byte) ([]byte, error) { return []byte(`{"marked":1}`), nil },
		"a panic":          func(context.Context, []byte) ([]byte, error) { panic("marked") },
		"the empty object": func(context.Context, []byte) ([]byte, error) { return []byte("{}"), nil },
	} {
		r := newAskRoute(t, ask)
		if got := r.raw(post(question)); got != given("{}") {
			t.Errorf("%s: %q", name, got)
		}
		r.stop()
		if got := r.lines(); !strings.HasPrefix(got, "ask end=no-decision seconds=N uid=") || strings.Contains(got, "\n") {
			t.Errorf("%s: the journal %q", name, got)
		}
	}
}

func TestAskTimeLimits(t *testing.T) {
	r := newAskRoute(t, func(ctx context.Context, _ []byte) ([]byte, error) {
		<-ctx.Done()
		return []byte(yes), nil // too late
	}, func(c *Config) {
		c.tuneAsker = func(a *asker) {
			if a.wait != 12*time.Hour+5*time.Minute || a.wait <= localask.Wait || a.bodyTime != 10*time.Second || cap(a.open) != localask.MaxPerAgent || askMaxBody != localask.MaxInput {
				t.Errorf("the limits are %v, %v, %d", a.wait, a.bodyTime, cap(a.open))
			}
			a.wait, a.bodyTime = 100*time.Millisecond, time.Second
		}
	})
	if got := r.raw(post(question)); got != given("{}") {
		t.Errorf("no answer in time: %q", got)
	}
	// Each byte alone is in time, all of them are not.
	c := r.open(askHead + "Content-Length: 1000\r\n\r\n")
	go func() {
		for range 1000 {
			if _, err := c.Write([]byte("m")); err != nil {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	head := make([]byte, len("HTTP/1.1 408 "))
	if _, err := io.ReadFull(c, head); err != nil || string(head) != "HTTP/1.1 408 " {
		t.Errorf("a slow sender: %q, %v", head, err)
	}
	r.waitLine("refused reason=body-time uid=")
}

// TestAskWaitHasNoOtherLimit: neither the proxy's times nor the one for the
// body end the wait for the user.
func TestAskWaitHasNoOtherLimit(t *testing.T) {
	a := newAsker(Config{Signature: testSignature, Ask: func(ctx context.Context, _ []byte) ([]byte, error) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2500 * time.Millisecond):
			return []byte(no), nil
		}
	}})
	a.bodyTime = time.Second
	log := &journal{}
	s, err := egressproxy.New(egressproxy.Config{Hosts: []string{hostA}, Port: port, Signature: testSignature, Dialer: fakeDialer(nil, nil), Log: log.add,
		DialTime: time.Second, HeaderTime: time.Second, HelloTime: time.Second, Idle: time.Second,
		Caller: func(net.Conn) (uint32, error) { return 1, nil }, Plain: (&routes{ask: a, signature: testSignature}).serve})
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
	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	io.WriteString(c, post(question))
	if got := rest(t, c); got != given(no) {
		t.Errorf("%q", got)
	}
	cancel()
	<-served
	if got := log.text(); got != "ask end=refused seconds=2 uid=1" && got != "ask end=refused seconds=3 uid=1" {
		t.Errorf("the journal: %q", got)
	}
}

// TestAskEndsWithTheHelper: the end of the helper withdraws the question.
func TestAskEndsWithTheHelper(t *testing.T) {
	asked := make(chan struct{})
	r := newAskRoute(t, func(ctx context.Context, _ []byte) ([]byte, error) {
		close(asked)
		<-ctx.Done()
		return []byte(yes), nil
	})
	c := r.open(post(question))
	<-asked
	r.stop()
	if got, _ := io.ReadAll(c); len(got) != 0 {
		t.Errorf("%q", got)
	}
	if got := r.lines(); !strings.HasPrefix(got, "ask end=no-decision seconds=N uid=") {
		t.Errorf("the journal: %q", got)
	}
}

// TestAskLines: what an agent can cause at will shares the budget of the
// refusal lines, and a yes is always logged.
func TestAskLines(t *testing.T) {
	answer := "{}"
	r := newAskRoute(t, func(context.Context, []byte) ([]byte, error) { return []byte(answer), nil })
	for _, answer = range []string{"{}", no, yes} {
		for range 12 {
			r.raw(post(question))
		}
	}
	r.stop()
	count := map[string]int{}
	for _, line := range strings.Split(r.lines(), "\n") {
		count[strings.Split(line, " uid=")[0]]++
	}
	// A slow machine can take more than a second for a no.
	if count["ask end=no-decision seconds=N"] != 10 || count["ask end=allowed seconds=N"] != 12 || count["ask end=refused seconds=N"] > 2 {
		t.Errorf("the journal: %q", r.log.text())
	}
}

func TestAskExpect(t *testing.T) {
	r := newAskRoute(t, func(_ context.Context, body []byte) ([]byte, error) {
		if string(body) != question {
			t.Errorf("the body: %q", body)
		}
		return []byte(yes), nil
	})
	c := r.open(askHead + fmt.Sprintf("Expect: 100-continue\r\nContent-Length: %d\r\n\r\n", len(question)))
	in := bufio.NewReader(c)
	first, err := http.ReadResponse(in, nil)
	if err != nil || first.StatusCode != 100 {
		t.Fatalf("%v, %v", first, err)
	}
	io.WriteString(c, question)
	if got, err := io.ReadAll(in); err != nil || string(got) != given(yes) {
		t.Errorf("%q, %v", got, err)
	}
}

// TestAskBesideTheProvider: each route takes its own requests, the provider's
// ones have the places of the tunnels, and without Config.Ask the path is
// unknown.
func TestAskBesideTheProvider(t *testing.T) {
	withKey := func(c *Config) {
		c.APIHost, c.APIKey = apiHost, func() (string, error) { return "", nil }
	}
	r := newAskRoute(t, func(context.Context, []byte) ([]byte, error) { return []byte(yes), nil }, withKey)
	if got := r.raw(post(question)); got != given(yes) {
		t.Errorf("a question: %q", got)
	}
	r.own("the provider", r.raw(getModels+"\r\n"), 503, refuseKey.text)
	r.own("another path", r.raw("POST /ask/ HTTP/1.1\r\nHost: x\r\n\r\n"), 404, refusePath.text)
	r.own("a broken request", r.raw("POST /ask HTTP/1.1\r\nHost : x\r\n\r\n"), 400, refuseMalformed.text)

	// A new helper, since the requests above keep their places for a moment.
	r = newAskRoute(t, func(context.Context, []byte) ([]byte, error) { return []byte(yes), nil }, withKey)
	for range maxTunnels {
		if c, status := r.tunnel(); c == nil {
			t.Fatal(status)
		}
	}
	r.own("no place", r.raw(getModels+"\r\n"), 503, refuseBusy.text)
	if got := r.raw(post(question)); got != given(yes) {
		t.Errorf("a question beside all tunnels: %q", got)
	}

	r = newAskRoute(t, nil, withKey)
	r.own("no question route", r.raw(post(question)), 404, refusePath.text)
	r = newAskRoute(t, nil)
	if got := r.raw("GET /ask HTTP/1.1\r\n\r\n"); got != "HTTP/1.1 405 Method Not Allowed\r\nAtaniq-Egress: "+testSignature+"\r\nContent-Length: 0\r\nConnection: close\r\n\r\n" {
		t.Errorf("no route at all: %q", got)
	}
}
