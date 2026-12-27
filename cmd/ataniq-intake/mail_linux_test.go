//go:build linux

package main

import (
	"bytes"
	"encoding/hex"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/exchange/mailboxconnect"
	"ataniq/internal/exchange/mailboxserve"
	"ataniq/internal/exchange/mailboxwire"
)

var mailNonce = strings.Repeat("0a", 16)

// markerList is a list for --markers with the one marker "sample-marker".
func markerList(t *testing.T) string {
	t.Helper()
	return mailFile(t, `{"markers_hex": ["`+hex.EncodeToString([]byte("sample-marker"))+`"]}`)
}

// mailListener serves each connection on a new socket with serve.
func mailListener(t *testing.T, serve func(f *os.File)) string {
	t.Helper()
	path := filepath.Join(socketDir(t, 60), "s")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := l.AcceptUnix()
			if err != nil {
				return
			}
			if f, err := c.File(); err == nil {
				serve(f)
				f.Close()
			}
			c.Close()
		}
	}()
	t.Cleanup(func() { l.Close(); <-done })
	return path
}

// deliverAsTestUser runs deliver with a reader that fails the test when it is
// read.
func deliverAsTestUser(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out bytes.Buffer
	code, errb := runStreams(append([]string{"deliver"}, args...), failOnRead{t}, &out, deps{
		DeliverTestFields: func(c *mailboxconnect.Config) { c.WantFolderOwner, c.WantListener = testUID, testUID },
	})
	return code, out.String(), errb
}

func mailFile(t *testing.T, text string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestDeliverUsage: a missing, doubled or malformed argument is a usage error,
// and nothing is dialed.
func TestDeliverUsage(t *testing.T) {
	dialed := make(chan struct{}, 100)
	sock := mailListener(t, func(*os.File) { dialed <- struct{}{} })
	path := mailFile(t, "x")
	full := []string{"--socket", sock, "--project", testProject, "--role", testRole, "--kind", "log", "--nonce", mailNonce, "--markers", markerList(t)}
	with := func(name, value string) []string {
		out := slices.Clone(full)
		out[slices.Index(out, "--"+name)+1] = value
		return append(out, path)
	}
	cases := map[string][]string{
		"no file":             full,
		"an empty file name":  append(slices.Clone(full), ""),
		"two files":           append(slices.Clone(full), path, path),
		"an unknown flag":     append(slices.Clone(full), "--nope", path),
		"a flag twice":        append(slices.Clone(full), "--kind", "log", path),
		"a relative socket":   with("socket", "rel/s"),
		"a socket not clean":  with("socket", filepath.Dir(sock)+"/./s"),
		"a long socket":       with("socket", "/"+strings.Repeat("x", maxSocketPath)),
		"a bad project":       with("project", "Bad"),
		"a bad role":          with("role", "../x"),
		"an unknown kind":     with("kind", "mail"),
		"a short nonce":       with("nonce", mailNonce[1:]),
		"a nonce in capitals": with("nonce", strings.ToUpper(mailNonce)),
		"no such option":      append([]string{"--escape-log"}, with("kind", "log")...),
		"a result, markers":   with("kind", "result"),
		"no list there":       with("markers", path+"-none"),
		"a list not in form":  with("markers", path),
		"a list without any":  with("markers", mailFile(t, `{"markers_hex": []}`)),
	}
	for i := 0; i < len(full); i += 2 {
		cases["no "+full[i]] = append(slices.Delete(slices.Clone(full), i, i+2), path)
	}
	for name, args := range cases {
		if code, out, errb := deliverAsTestUser(t, args...); code != exitUsage || out != "" || !strings.HasPrefix(errb, "ataniq-intake deliver: ") {
			t.Errorf("%s: exit %d, %q, %q", name, code, out, errb)
		}
	}
	if len(dialed) != 0 {
		t.Errorf("a usage error opened %d connections", len(dialed))
	}
}

// TestDeliver runs the command against the service and against one that loses
// the connection, and holds the output and the status.
func TestDeliver(t *testing.T) {
	if testUID == 0 {
		t.Skip("the service refuses root")
	}
	root := t.TempDir()
	box := filepath.Join(root, "ataniq", "mail-in", testProject)
	for _, d := range []string{"usr", "bin", "lib", "lib64", "dev", filepath.Join("ataniq", "mail-in", testProject)} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	sock := mailListener(t, func(f *os.File) {
		mailboxserve.Run(mailboxserve.Config{Project: testProject, Role: testRole, ViewRoot: root,
			Mount:      func(*os.File) (bool, bool, error) { return true, false, nil },
			Interfaces: func() ([]net.Interface, error) { return nil, nil },
		}, f, f, io.Discard)
	})
	want := func(sock, kind, path, line string, status int, more ...string) {
		t.Helper()
		args := append([]string{"--socket", sock, "--project", testProject, "--role", testRole, "--kind", kind, "--nonce", mailNonce}, more...)
		if code, out, errb := deliverAsTestUser(t, append(args, path)...); code != status || out != line+"\n" || errb != "" {
			t.Errorf("%s: exit %d, %q, %q; want %d, %q", kind, code, out, errb, status, line)
		}
	}
	raw := mailFile(t, "\x1b[1mbold\n")
	markers := []string{"--markers", markerList(t)}
	letter := mailFile(t, "a letter\n")
	want(sock, "letter", letter, "delivered 00000001", exitOK, markers...)
	want(sock, "letter", letter, "delivered 00000001", exitOK, markers...)
	want(sock, "log", raw, "delivered 00000002", exitOK, markers...)
	want(sock, "log", mailFile(t, "a sample-marker\n"), "refused secret", exitRefused, markers...)
	want(sock, "letter", mailFile(t, "a sample-marker\n"), "refused secret", exitRefused, markers...)
	want(sock, "result", letter, "refused result", exitRefused)
	want(sock, "letter", filepath.Join(box, "none"), "refused file", exitRefused, markers...)
	if b, err := os.ReadFile(filepath.Join(box, "00000002-log-"+mailNonce+".txt")); err != nil ||
		string(b) != mailboxserve.FirstLine(mailboxwire.KindLog)+"\n"+`| \x1b[1mbold`+"\n" {
		t.Errorf("the log is %q, %v", b, err)
	}
	lost := mailListener(t, func(f *os.File) { io.Copy(io.Discard, f) })
	want(lost, "letter", letter, "unclear", exitFailed, markers...)
}

// TestDeliverAtAClosedSocket: a socket that the account may not open is refused with
// connect, and /proc/self/comm is a file that deliver takes from every account. The
// step mail-check of qualification/devlaunch/agent-kit.sh rests on both.
func TestDeliverAtAClosedSocket(t *testing.T) {
	if testUID == 0 {
		t.Skip("root opens every socket")
	}
	sock := mailListener(t, func(*os.File) { t.Error("the closed socket was opened") })
	if err := os.Chmod(sock, 0); err != nil {
		t.Fatal(err)
	}
	code, out, errb := deliverAsTestUser(t, "--socket", sock, "--project", testProject, "--role", testRole, "--kind", "result", "--nonce", mailNonce, "/proc/self/comm")
	if code != exitRefused || out != "refused connect\n" || errb != "" {
		t.Errorf("exit %d, %q, %q", code, out, errb)
	}
}

// TestMailServe: the usage of mail-serve, and that it refuses streams that are
// no connection and an account without the mailbox folder of a view.
func TestMailServe(t *testing.T) {
	for name, args := range map[string][]string{
		"no project":     {"--role", testRole},
		"no role":        {"--project", testProject},
		"a bad project":  {"--project", "Bad", "--role", testRole},
		"a bad role":     {"--project", testProject, "--role", ""},
		"a role twice":   {"--project", testProject, "--role", testRole, "--role", testRole},
		"a word":         {"--project", testProject, "--role", testRole, "/elsewhere"},
		"another folder": {"--project", testProject, "--role", testRole, "--folder", "/elsewhere"},
	} {
		code, errb := runStreams(append([]string{"mail-serve"}, args...), failOnRead{t}, io.Discard, deps{})
		if code != exitUsage || errb == "" {
			t.Errorf("%s: exit %d, %q", name, code, errb)
		}
	}
	args := []string{"mail-serve", "--project", testProject, "--role", testRole}
	for name, streams := range map[string]struct {
		in  io.Reader
		out io.Writer
	}{
		"no files": {strings.NewReader(""), io.Discard},
		"nil":      {(*os.File)(nil), (*os.File)(nil)},
	} {
		if code, errb := runStreams(args, streams.in, streams.out, deps{}); code != exitRefused || errb != "refused listener\n" {
			t.Errorf("%s: exit %d, %q", name, code, errb)
		}
	}
	if _, err := os.Lstat("/ataniq/mail-in/" + testProject); err == nil {
		t.Skip("this machine has the view's mailbox folder")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if code, errb := runStreams(args, r, w, deps{}); code != exitRefused || errb != "refused account\n" {
		t.Errorf("outside a view: exit %d, %q", code, errb)
	}
}
