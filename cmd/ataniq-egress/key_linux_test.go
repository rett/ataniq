package main

import (
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/localagent"
)

// These only have the form of a key. No test sends one: the command would look up
// the provider. What the route does with a key is tested in internal/agentegress.
const (
	testKey  = "made-up-key-number-one-0123456789"
	otherKey = "made-up-key-number-two-9876543210"
)

func (u *user) setKey(t *testing.T, name, key string) localagent.Agent {
	t.Helper()
	a, err := u.store(t).SetKey(name, key)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func (u *user) keyFile(name string) string { return u.home + "/.local/state/ataniq/local/keys/" + name }

// whole sends request to the socket and answers all that comes back.
func whole(t *testing.T, socket, request string) string {
	t.Helper()
	c, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(wait))
	if _, err := io.WriteString(c, request); err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(c)
	if err != nil && !errors.Is(err, syscall.ECONNRESET) {
		t.Fatal(err)
	}
	return string(b)
}

const (
	models   = "GET /provider/v1/models HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n"
	question = "POST /ask HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Type: application/json\r\nContent-Length: 2\r\n\r\n{}"
)

func TestRoute(t *testing.T) {
	u := newUser(t, "demo")
	s := u.store(t)
	for _, access := range []localagent.Access{{}, {Web: localagent.WebOn}} {
		if host, key := route(s, "demo", localagent.Helper{Access: access}); host != "" || key != nil {
			t.Errorf("%+v: an agent with a subscription has a route to %q", access, host)
		}
	}
	a := u.setKey(t, "demo", testKey)
	host, key := route(s, "demo", localagent.Helper{SignIn: a.SignIn})
	if host != s.APIHost() || host != socketPolicy(t).TunnelHosts()[0] {
		t.Errorf("the key goes to %q", host)
	}
	// Each call reads the file.
	for _, want := range []string{testKey, otherKey} {
		u.setKey(t, "demo", want)
		if got, err := key(); err != nil || got != want {
			t.Errorf("the key is %q (%v), want %q", got, err, want)
		}
	}
	if _, err := u.store(t).RemoveKey("demo"); err != nil {
		t.Fatal(err)
	}
	if got, err := key(); err == nil || got != "" {
		t.Errorf("the removed key is %q (%v)", got, err)
	}
}

// Without a key the helper has no route to the provider, and serves questions alone.
func TestNoRouteWithoutAKey(t *testing.T) {
	r := newUser(t, "demo").start(t, "demo", off)
	if strings.Contains(r.first, "key") {
		t.Errorf("the first line is %q", r.first)
	}
	for request, status := range map[string]string{models: "404", question: "200"} {
		if got := whole(t, r.socket, request); !strings.HasPrefix(got, "HTTP/1.1 "+status+" ") {
			t.Errorf("%q gets %q", request, got)
		}
	}
}

func TestServesWithAKey(t *testing.T) {
	u := newUser(t, "demo")
	u.setAccess(t, "demo", localagent.Access{Web: localagent.WebSearch})
	a := u.setKey(t, "demo", testKey)
	r := u.start(t, "demo", a.HelperDigest())
	if !strings.HasSuffix(r.first, "web search, websites by name: 0, with an API key\n") {
		t.Errorf("the first line is %q", r.first)
	}
	refuses(t, r.socket)
	answers := ""
	for request, status := range map[string]string{
		question: "200",
		"GET /provider/../keys/demo HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n":                              "404",
		"GET /provider/v1/%2e%2e/keys HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n":                            "404",
		"GET http://other.example.com/provider/v1/models HTTP/1.1\r\nHost: other.example.com\r\n\r\n": "404",
		"TRACE /provider/v1/models HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n":                               "405",
		"OPTIONS /provider/v1/models HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n":                             "405",
	} {
		got := whole(t, r.socket, request)
		if !strings.HasPrefix(got, "HTTP/1.1 "+status+" ") {
			t.Errorf("%q gets %q", request, got)
		}
		answers += got
	}
	// The running helper sees a key that goes and comes, and one that is no key.
	// Without a key it asks nobody.
	for _, bad := range []string{"", testKey + "\r\nX-Other: 1", testKey[:10]} {
		if err := os.WriteFile(u.keyFile("demo"), []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		got := whole(t, r.socket, models)
		if !strings.HasPrefix(got, "HTTP/1.1 503 ") {
			t.Errorf("with the key %q the request gets %q", bad, got)
		}
		answers += got
	}
	if err := os.Remove(u.keyFile("demo")); err != nil {
		t.Fatal(err)
	}
	got := whole(t, r.socket, models)
	if !strings.HasPrefix(got, "HTTP/1.1 503 ") {
		t.Errorf("without a key the request gets %q", got)
	}
	log, status := r.end(t, syscall.SIGTERM)
	if all := answers + got + r.first + log; strings.Contains(all, testKey[:10]) || status != 0 {
		t.Errorf("status %d, and the key is in %q", status, all)
	}
}

// The digest of one sign-in starts no helper for the other.
func TestSignInChangedBeforeARestart(t *testing.T) {
	u := newUser(t, "demo")
	refused := func(digest string) {
		t.Helper()
		status, _, errout := u.here(os.Geteuid(), "demo", digest)
		if status != exitFail || !strings.Contains(errout, "is not what it was started with: stop it with: ataniq stop demo, and open it again") || strings.Contains(errout, testKey) {
			t.Errorf("%d, %q", status, errout)
		}
	}
	a := u.setKey(t, "demo", testKey)
	with := a.HelperDigest()
	refused(off)
	u.setKey(t, "demo", otherKey)
	if status, _, errout := u.here(os.Geteuid(), "demo", with); status != exitOK {
		t.Errorf("after a new key: %d, %q", status, errout)
	}
	if _, err := u.store(t).RemoveKey("demo"); err != nil {
		t.Fatal(err)
	}
	refused(with)
	if status, _, errout := u.here(os.Geteuid(), "demo", off); status != exitOK {
		t.Errorf("with a subscription again: %d, %q", status, errout)
	}
}
