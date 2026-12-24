package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	good := [][]string{
		{"--origin", "https://seat.example", "--socket", "/run/seat/http.sock", "--client-addr-header", "X-Real-IP"},
		{"--origin", "https://seat.example", "--listen", "127.0.0.1:8080"},
		{"--origin", "https://seat.example", "--listen", "[::1]:8080", "--rpid", "seat.example"},
		{"--origin", "https://seat.example", "--listen", "127.9.9.9:1"},
	}
	for _, args := range good {
		var out bytes.Buffer
		if _, code, ok := parse(args, &out); !ok || code != 0 {
			t.Errorf("%v refused: %q", args, out.String())
		}
	}
	bad := map[string][]string{
		"no listener":                            {"--origin", "https://seat.example"},
		"both listeners":                         {"--origin", "https://seat.example", "--socket", "/x", "--listen", "127.0.0.1:1"},
		"no origin":                              {"--socket", "/x"},
		"wildcard":                               {"--origin", "https://seat.example", "--listen", "0.0.0.0:8080"},
		"all interfaces":                         {"--origin", "https://seat.example", "--listen", ":8080"},
		"a public address":                       {"--origin", "https://seat.example", "--listen", "192.0.2.1:8080"},
		"a name":                                 {"--origin", "https://seat.example", "--listen", "localhost:8080"},
		"v6 wildcard":                            {"--origin", "https://seat.example", "--listen", "[::]:8080"},
		"no port":                                {"--origin", "https://seat.example", "--listen", "127.0.0.1"},
		"port zero":                              {"--origin", "https://seat.example", "--listen", "127.0.0.1:0"},
		"socket without a client address header": {"--origin", "https://seat.example", "--socket", "/x"},
		"bad mode":                               {"--origin", "https://seat.example", "--socket", "/x", "--client-addr-header", "X-Real-IP", "--socket-mode", "rw"},
		"mode too wide":                          {"--origin", "https://seat.example", "--socket", "/x", "--client-addr-header", "X-Real-IP", "--socket-mode", "1777"},
		"stray argument":                         {"--origin", "https://seat.example", "--socket", "/x", "--client-addr-header", "X-Real-IP", "more"},
		"unknown flag":                           {"--origin", "https://seat.example", "--socket", "/x", "--client-addr-header", "X-Real-IP", "--token", "x"},
		"origin without host":                    {"--origin", "seat", "--socket", "/x", "--client-addr-header", "X-Real-IP"},
		"both origins":                           {"--origin", "https://seat.example", "--origin-file", "/x", "--socket", "/x"},
		"missing origin file":                    {"--origin-file", "/nonexistent/origin", "--socket", "/x"},
	}
	for name, args := range bad {
		var out bytes.Buffer
		if _, code, ok := parse(args, &out); ok || code != 2 {
			t.Errorf("%s: accepted (code %d)", name, code)
		}
		if !strings.Contains(out.String(), "Usage: ataniq-seat") {
			t.Errorf("%s: no usage in %q", name, out.String())
		}
	}
	o, _, _ := parse([]string{"--origin", "https://seat.example:8443", "--socket", "/x", "--client-addr-header", "X-Real-IP"}, io.Discard)
	if o.rpid != "seat.example" {
		t.Errorf("rpid defaults to %q", o.rpid)
	}
}

func TestOriginFileAndNoDefaultOrigin(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "origin")
	os.WriteFile(f, []byte("https://seat.example\n"), 0o600)
	o, _, ok := parse([]string{"--origin-file", f, "--socket", "/x", "--client-addr-header", "X-Real-IP"}, io.Discard)
	if !ok || o.origin != "https://seat.example" || o.rpid != "seat.example" {
		t.Errorf("origin file: %+v %v", o, ok)
	}
	big := filepath.Join(dir, "big")
	os.WriteFile(big, bytes.Repeat([]byte("a"), 1<<10+1), 0o600)
	if _, _, ok := parse([]string{"--origin-file", big, "--socket", "/x", "--client-addr-header", "X-Real-IP"}, io.Discard); ok {
		t.Error("a large origin file was accepted")
	}
	if _, _, ok := parse([]string{"--origin-file", dir, "--socket", "/x", "--client-addr-header", "X-Real-IP"}, io.Discard); ok {
		t.Error("a directory was accepted as the origin file")
	}
	// The origin has no default, and there is no flag to loosen its checks.
	if _, _, ok := parse([]string{"--socket", "/x", "--client-addr-header", "X-Real-IP"}, io.Discard); ok {
		t.Error("no origin was accepted")
	}
	if _, _, ok := parse([]string{"--origin", "https://seat.example", "--socket", "/x", "--insecure"}, io.Discard); ok {
		t.Error("an insecure flag exists")
	}
	// A bad origin is refused by the app before anything listens.
	for _, origin := range []string{"http://seat.example", "https://seat.example:8443", "https://seat.example/x", "https://127.0.0.1"} {
		var out bytes.Buffer
		ready := false
		code := run(context.Background(), []string{"--origin", origin, "--listen", "127.0.0.1:9"}, &out, func(net.Addr) { ready = true })
		if code != 2 || ready {
			t.Errorf("%s: code %d, ready %v", origin, code, ready)
		}
	}
}

func TestOriginFileRules(t *testing.T) {
	const origin = "https://private-origin.example"
	// Every path below has this folder's name in it.
	dir := filepath.Join(t.TempDir(), "private-folder")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	file := func(name, content string, mode os.FileMode) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
		// The process's umask may have cleared bits.
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	link := func(name, target string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
		return path
	}
	args := func(path string) []string {
		return []string{"--origin-file", path, "--socket", filepath.Join(dir, "sock"), "--client-addr-header", "X-Real-IP"}
	}
	good := file("good", origin+"\n", 0o644)
	for name, path := range map[string]string{
		"mode 0644":     good,
		"mode 0600":     file("private", origin+"\n", 0o600),
		"a second line": file("two", origin+"\nhttps://second.example\n", 0o600),
	} {
		var out bytes.Buffer
		if o, _, ok := parse(args(path), &out); !ok || o.origin != origin || o.rpid != "private-origin.example" {
			t.Errorf("%s: origin %q, rpid %q: %s", name, o.origin, o.rpid, out.String())
		}
	}
	for _, c := range []struct{ name, path, want string }{
		{"a link", link("link", good), "ownerlocal: the file is not a regular file"},
		{"a dangling link", link("dangling", filepath.Join(dir, "nowhere")), "ownerlocal: the file is not a regular file"},
		{"mode 0620", file("group", origin+"\n", 0o620), "ownerlocal: the file can be written by its group or by others"},
		{"mode 0602", file("others", origin+"\n", 0o602), "ownerlocal: the file can be written by its group or by others"},
		{"too big", file("big", origin+"\n"+strings.Repeat("x", 1<<10), 0o600), "ownerlocal: the file is larger than 1 KiB"},
		{"an empty first line", file("empty", "\n"+origin+"\n", 0o600), "the first line is empty"},
		{"a first line that is no origin", file("noorigin", "private-origin\n", 0o600), "the first line is not an origin"},
		{"a missing file", filepath.Join(dir, "missing"), "file does not exist"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var out bytes.Buffer
			ready := false
			// An accepted file would serve for ever, so the call ends there.
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			code := run(ctx, args(c.path), &out, func(net.Addr) { ready = true; cancel() })
			if code != 2 || ready {
				t.Errorf("code %d, ready %v", code, ready)
			}
			if want := "ataniq-seat: --origin-file: " + c.want + "\n" + usageLine + "\n"; out.String() != want {
				t.Errorf("got %q, want %q", out.String(), want)
			}
			for _, word := range []string{"private-folder", "private-origin"} {
				if strings.Contains(out.String(), word) {
					t.Errorf("%q is in the output %q", word, out.String())
				}
			}
		})
	}
	// The flag that was given is the one named: --origin keeps its own words.
	t.Run("the flag --origin", func(t *testing.T) {
		var out bytes.Buffer
		if _, code, ok := parse([]string{"--origin", "seat", "--socket", filepath.Join(dir, "sock"), "--client-addr-header", "X-Real-IP"}, &out); ok || code != 2 {
			t.Fatalf("code %d, ok %v", code, ok)
		}
		if want := "ataniq-seat: --origin is not an origin\n" + usageLine + "\n"; out.String() != want {
			t.Errorf("got %q, want %q", out.String(), want)
		}
	})
}

func TestRunRefusesNonLoopbackBeforeListening(t *testing.T) {
	var out bytes.Buffer
	ready := false
	code := run(context.Background(), []string{"--origin", "https://seat.example", "--listen", "0.0.0.0:0"}, &out, func(net.Addr) { ready = true })
	if code != 2 || ready {
		t.Errorf("code %d, ready %v", code, ready)
	}
}

// waitLong is how long a test waits for the command to listen or to shut
// down. It only matters on a real hang: a shutdown may take up to the
// command's own grace (shutdownGrace, 10 s) when a connection is still open,
// and a process under suite load may be slow to start, so the wait is a good
// deal longer than both.
const waitLong = 30 * time.Second

// getOnce makes one GET of url over a connection of its own, which closes
// with the response, and returns the response with its body read and closed.
//
// http.Get shares a transport that keeps connections and, when a request
// finds no idle connection (it just closed one whose body was not read), may
// dial a second one in parallel and keep whichever is free first. The
// spare, with no request ever sent on it, stays open on the server in the
// state of a new connection, which Shutdown does not count as idle for 5 s,
// so the command's shutdown waited that long: as long as a test's own wait.
func getOnce(t *testing.T, url string) *http.Response {
	t.Helper()
	tr := &http.Transport{DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	resp, err := (&http.Client{Transport: tr}).Get(url)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp
}

// serve runs the command with args until the test ends and returns its address.
func serve(t *testing.T, args []string) (addr net.Addr, stderr *bytes.Buffer, stop func() int) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	stderr = &bytes.Buffer{}
	got := make(chan net.Addr, 1)
	done := make(chan int, 1)
	go func() { done <- run(ctx, args, stderr, func(a net.Addr) { got <- a }) }()
	select {
	case addr = <-got:
	case c := <-done:
		cancel()
		t.Fatalf("run ended with %d: %s", c, stderr.String())
	case <-time.After(waitLong):
		cancel()
		t.Fatal("no listener")
	}
	stop = func() int {
		cancel()
		select {
		case c := <-done:
			return c
		case <-time.After(waitLong):
			t.Fatalf("no shutdown after %v", waitLong)
			return -1
		}
	}
	return addr, stderr, stop
}

func TestServeOnUnixSocket(t *testing.T) {
	dir, err := os.MkdirTemp("", "seat")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "http.sock")
	_, stderr, stop := serve(t, []string{"--origin", "https://seat.example", "--socket", sock, "--client-addr-header", "X-Real-IP", "--socket-mode", "0600"})
	fi, err := os.Stat(sock)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("socket mode %v", fi.Mode().Perm())
	}
	c := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", sock)
	}}}
	resp, err := c.Get("http://seat/healthz")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "ok\n" || resp.Header.Get("Content-Security-Policy") == "" {
		t.Errorf("healthz: %q %v", b, resp.Header)
	}
	// No request detail is printed.
	if code := stop(); code != 0 {
		t.Errorf("shutdown code %d", code)
	}
	if _, err := os.Stat(sock); err == nil {
		t.Error("the socket file is left")
	}
	if strings.Contains(stderr.String(), "healthz") {
		t.Errorf("a request is logged: %q", stderr.String())
	}
}

func TestServeOnLoopback(t *testing.T) {
	// Port 0 is refused by the flags, so a free port is found first.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	free := l.Addr().String()
	l.Close()
	addr, _, stop := serve(t, []string{"--origin", "https://seat.example", "--listen", free})
	resp := getOnce(t, "http://"+addr.String()+"/healthz")
	if resp.StatusCode != 200 {
		t.Errorf("healthz: %d", resp.StatusCode)
	}
	if code := stop(); code != 0 {
		t.Errorf("shutdown code %d", code)
	}
}

func TestStaleSocketIsReplacedAndOthersRefused(t *testing.T) {
	dir, err := os.MkdirTemp("", "seat")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "s.sock")
	// A socket file nothing answers on: made, then its listener closed
	// without unlinking.
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	l.Close()
	_, _, stop := serve(t, []string{"--origin", "https://seat.example", "--socket", sock, "--client-addr-header", "X-Real-IP"})
	// A second instance on the same path is refused while the first runs.
	var out bytes.Buffer
	if code := run(context.Background(), []string{"--origin", "https://seat.example", "--socket", sock, "--client-addr-header", "X-Real-IP"}, &out, nil); code != 1 {
		t.Errorf("second instance: code %d, %q", code, out.String())
	}
	stop()
	// A regular file at the path is never removed.
	f := filepath.Join(dir, "file")
	os.WriteFile(f, []byte("x"), 0o600)
	if code := run(context.Background(), []string{"--origin", "https://seat.example", "--socket", f, "--client-addr-header", "X-Real-IP"}, &out, nil); code != 1 {
		t.Errorf("regular file: code %d", code)
	}
	if _, err := os.Stat(f); err != nil {
		t.Error("the file was removed")
	}
}

// TestSocketNeedsAClientAddressHeader: a client of a Unix socket has no
// address, so without a header the proxy sets every client would share one
// rate-limit bucket, and one forged-Origin client could use it up for all.
func TestSocketNeedsAClientAddressHeader(t *testing.T) {
	var out bytes.Buffer
	if _, code, ok := parse([]string{"--origin", "https://seat.example", "--socket", "/x"}, &out); ok || code != 2 {
		t.Errorf("accepted (code %d)", code)
	}
	if !strings.Contains(out.String(), "--client-addr-header") {
		t.Errorf("the diagnostic does not name the flag: %q", out.String())
	}
	ready := false
	var out2 bytes.Buffer
	code := run(context.Background(), []string{"--origin", "https://seat.example", "--socket", filepath.Join(t.TempDir(), "s")}, &out2, func(net.Addr) { ready = true })
	if code != 2 || ready {
		t.Errorf("run: code %d, ready %v", code, ready)
	}
	// A loopback listener needs none: its peers have addresses.
	if _, _, ok := parse([]string{"--origin", "https://seat.example", "--listen", "127.0.0.1:8080"}, io.Discard); !ok {
		t.Error("--listen was refused without the header")
	}
	if _, _, ok := parse([]string{"--origin", "https://seat.example", "--socket", "/x", "--client-addr-header", "X-Real-IP"}, io.Discard); !ok {
		t.Error("--socket was refused with the header")
	}
}

func TestParseNotifySocket(t *testing.T) {
	base := []string{"--origin", "https://seat.example", "--listen", "127.0.0.1:8080"}
	gate := []string{"--gate", "gate.example:7443", "--gate-pin-file", pinFile(t, strings.Repeat("ab", 32)+"\n", 0o600), "--identity", "/x"}
	with := func(parts ...[]string) []string {
		var out []string
		for _, p := range parts {
			out = append(out, p...)
		}
		return out
	}
	var errout bytes.Buffer
	o, _, ok := parse(with(base, gate, []string{"--notify-socket", "/run/seat-notify/n.sock"}), &errout)
	if !ok || o.notifySocket != "/run/seat-notify/n.sock" {
		t.Fatalf("a good socket refused: %q", errout.String())
	}
	if o, _, ok := parse(with(base, gate), io.Discard); !ok || o.notifySocket != "" {
		t.Error("without the flag the socket is not empty")
	}
	for name, args := range map[string][]string{
		"relative":     with(base, gate, []string{"--notify-socket", "n.sock"}),
		"dot relative": with(base, gate, []string{"--notify-socket", "./n.sock"}),
		"no gate":      with(base, []string{"--notify-socket", "/run/seat-notify/n.sock"}),
	} {
		var out bytes.Buffer
		if _, code, ok := parse(args, &out); ok || code != 2 {
			t.Errorf("%s: accepted (code %d)", name, code)
		}
		if !strings.Contains(out.String(), "Usage: ataniq-seat") || !strings.Contains(out.String(), "--notify-socket") {
			t.Errorf("%s: no usage in %q", name, out.String())
		}
	}
}
