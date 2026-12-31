package main

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/agentegress"
	"ataniq/internal/leadsandbox/sandboxnet"
)

// No test asks for a listed host at its port: the command would look it up.
// That such a host is reached is tested in internal/agentegress.

const (
	asCommand = "ATANIQ_EGRESS_TEST_COMMAND"
	wait      = 20 * time.Second
)

// TestMain makes the test's program the command itself for the tests that
// need a process of its own.
func TestMain(m *testing.M) {
	if os.Getenv(asCommand) != "" {
		main()
	}
	os.Exit(m.Run())
}

func socketPolicy(t *testing.T) sandboxnet.Policy {
	t.Helper()
	p, err := sandboxnet.LookupPolicy("provider-socket/1")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// runtimeFolder is not t.TempDir: with the test's name in it a socket's path
// can be too long for an address.
func runtimeFolder(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "e")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func command(t *testing.T, runtime, name string) *exec.Cmd {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*wait)
	t.Cleanup(cancel)
	c := exec.CommandContext(ctx, os.Args[0], name)
	c.Env = []string{asCommand + "=1", "XDG_RUNTIME_DIR=" + runtime}
	return c
}

// running is a started command that serves.
type running struct {
	cmd    *exec.Cmd
	socket string
	stderr io.ReadCloser
	log    *bufio.Reader
}

func start(t *testing.T, runtime, name string) *running {
	t.Helper()
	r := &running{cmd: command(t, runtime, name), socket: filepath.Join(runtime, "ataniq", "egress", name, "egress.sock")}
	var err error
	if r.stderr, err = r.cmd.StderrPipe(); err != nil {
		t.Fatal(err)
	}
	if err := r.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		r.cmd.Process.Kill()
		r.cmd.Wait()
	})
	r.log = bufio.NewReader(r.stderr)
	if line, err := r.log.ReadString('\n'); err != nil || !strings.HasPrefix(line, "ataniq-egress: serving "+name+": ") {
		t.Fatalf("the first line is %q, %v", line, err)
	}
	return r
}

// end sends sig and answers the rest of the log and the exit status.
func (r *running) end(t *testing.T, sig os.Signal) (string, int) {
	t.Helper()
	if err := r.cmd.Process.Signal(sig); err != nil {
		t.Fatal(err)
	}
	rest, err := io.ReadAll(r.log)
	if err != nil {
		t.Fatal(err)
	}
	r.cmd.Wait()
	return string(rest), r.cmd.ProcessState.ExitCode()
}

// ask sends request to the socket and answers the head of the answer.
func ask(t *testing.T, socket, request string) []byte {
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
	head, err := sandboxnet.ReadProxyHead(c, 4096)
	if err != nil {
		t.Fatal(err)
	}
	return head
}

// refuses checks that the command at socket refuses another host with the
// policy's signature.
func refuses(t *testing.T, socket string) {
	t.Helper()
	head := ask(t, socket, string(sandboxnet.ProxyRequest("other.example.com:443")))
	if err := socketPolicy(t).CheckProxyAnswer(head, 403); err != nil {
		t.Errorf("another host: %v", err)
	}
}

func TestRefusesOtherHostsUntilASignal(t *testing.T) {
	p := socketPolicy(t)
	if p.ProxySocketName() != agentegress.SocketName {
		t.Fatalf("the policy's socket is %q", p.ProxySocketName())
	}
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT} {
		t.Run(sig.String(), func(t *testing.T) {
			runtime := runtimeFolder(t)
			r := start(t, runtime, "notes-2")
			for _, below := range []string{"ataniq", "ataniq/egress", "ataniq/egress/notes-2"} {
				if info, err := os.Lstat(filepath.Join(runtime, below)); err != nil || info.Mode() != os.ModeDir|0o700 {
					t.Errorf("%s: %v, %v", below, info, err)
				}
			}
			refuses(t, r.socket)
			for _, target := range p.RefusedTunnels() {
				if err := p.CheckProxyAnswer(ask(t, r.socket, string(sandboxnet.ProxyRequest(target))), 403); err != nil {
					t.Errorf("%s: %v", target, err)
				}
			}
			log, status := r.end(t, sig)
			if status != 0 || !strings.HasSuffix(log, "ataniq-egress: ended\n") {
				t.Errorf("status %d, log %q", status, log)
			}
			if !strings.Contains(log, "refused reason=not-listed ") || !strings.Contains(log, " host=other.example.com\n") {
				t.Errorf("the refused host is not in the log: %q", log)
			}
			if _, err := os.Lstat(r.socket); !os.IsNotExist(err) {
				t.Errorf("the socket after the end: %v", err)
			}
		})
	}
}

func TestLogHasNoPathHeaderOrContent(t *testing.T) {
	r := start(t, runtimeFolder(t), "demo")
	for _, request := range []string{
		"GET http://other.example.com/secret-path?q=secret-query HTTP/1.1\r\nX-Key: secret-header\r\n\r\nsecret-body",
		"CONNECT other.example.com:443 HTTP/1.1\r\nX-Key: secret-header\r\n\r\nsecret-body",
		"CONNECT other.example.com/secret-path:443 HTTP/1.1\r\n\r\n",
		"CONNECT other.example.com?secret=query:443 HTTP/1.1\r\n\r\n",
		"CONNECT secret-user@other.example.com:443 HTTP/1.1\r\n\r\n",
	} {
		ask(t, r.socket, request)
	}
	log, _ := r.end(t, syscall.SIGTERM)
	if strings.Contains(log, "secret") || strings.Count(log, "refused reason=") != 5 || strings.Count(log, "host=(not a host name)") != 3 {
		t.Errorf("the log: %q", log)
	}
}

func TestHostOnly(t *testing.T) {
	for line, want := range map[string]string{
		"tunnel host=a.example.com port=443 up=1 down=2 seconds=3 uid=1000 end=idle": "tunnel host=a.example.com port=443 up=1 down=2 seconds=3 uid=1000 end=idle",
		"refused reason=not-listed uid=1000 host=A_b.example.com":                    "refused reason=not-listed uid=1000 host=A_b.example.com",
		"refused reason=literal uid=1000 host=[2001:db8::1]":                         "refused reason=literal uid=1000 host=[2001:db8::1]",
		"refused reason=not-listed uid=1000 host=a/b":                                "refused reason=not-listed uid=1000 host=(not a host name)",
		`refused reason=not-listed uid=1000 host=a\x3db`:                             "refused reason=not-listed uid=1000 host=(not a host name)",
		"refused-held count=4 uid=1000":                                              "refused-held count=4 uid=1000",
	} {
		if got := hostOnly(line); got != want {
			t.Errorf("%q: %q", line, got)
		}
	}
}

func TestStartsAfterACrash(t *testing.T) {
	runtime := runtimeFolder(t)
	r := start(t, runtime, "demo")
	r.end(t, syscall.SIGKILL)
	if _, err := os.Lstat(r.socket); err != nil {
		t.Fatalf("the killed command left no socket: %v", err)
	}
	r = start(t, runtime, "demo")
	refuses(t, r.socket)
}

func TestTwoAtOnce(t *testing.T) {
	runtime := runtimeFolder(t)
	first := start(t, runtime, "demo")
	second := command(t, runtime, "demo")
	out, _ := second.CombinedOutput()
	if second.ProcessState.ExitCode() != exitFail || string(out) != "ataniq-egress: refused: another ataniq-egress already serves demo\n" {
		t.Errorf("the second: %v, %q", second.ProcessState, out)
	}
	other := start(t, runtime, "demo-2")
	refuses(t, first.socket)
	refuses(t, other.socket)
}

// TestServesWithoutAReaderOfTheLog: a write to a closed standard error raises
// SIGPIPE, which ends a Go program that does not ignore it.
func TestServesWithoutAReaderOfTheLog(t *testing.T) {
	r := start(t, runtimeFolder(t), "demo")
	r.stderr.Close()
	refuses(t, r.socket)
	refuses(t, r.socket)
	r.cmd.Process.Signal(syscall.SIGTERM)
	r.cmd.Wait()
	if status := r.cmd.ProcessState.ExitCode(); status != 0 {
		t.Errorf("status %d", status)
	}
}

// here runs the command in the test's process. Its context has ended, so a
// command that got as far as serving answers 0 at once.
func here(runtime string, uid int, args ...string) (status int, out, errout string) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var o, e bytes.Buffer
	getenv := func(name string) string {
		if name == "XDG_RUNTIME_DIR" {
			return runtime
		}
		return ""
	}
	status = run(ctx, args, process{getenv: getenv, uid: uid, out: &o, errout: &e})
	return status, o.String(), e.String()
}

func TestArguments(t *testing.T) {
	runtime := runtimeFolder(t)
	if status, out, errout := here(runtime, 0, "--help"); status != exitOK || out != usageText || errout != "" {
		t.Errorf("--help: %d, %q, %q", status, out, errout)
	}
	if status, out, errout := here(runtime, 0, "--version"); status != exitOK || out != "ataniq-egress 0.0.0-dev\n" || errout != "" {
		t.Errorf("--version: %d, %q, %q", status, out, errout)
	}
	for _, args := range [][]string{
		{}, {""}, {"demo", "other.example.com"}, {"--host=other.example.com"}, {"--host", "other.example.com"},
		{"--help", "demo"}, {"-h"}, {"other.example.com"}, {"2demo"}, {"-demo"}, {"Demo"}, {"de_mo"}, {"demo\n"},
		{"."}, {".."}, {"../demo"}, {"a/b"}, {"d\u00e9mo"}, {strings.Repeat("a", 32)},
	} {
		status, out, errout := here(runtime, os.Geteuid(), args...)
		if status != exitUsage || out != "" || !strings.HasSuffix(errout, usageText) || strings.Contains(errout, "other.example.com") {
			t.Errorf("%q: %d, %q, %q", args, status, out, errout)
		}
	}
	if left, err := os.ReadDir(runtime); err != nil || len(left) != 0 {
		t.Errorf("a refusal left %v, %v", left, err)
	}
	for _, name := range []string{"a", "demo-", strings.Repeat("a", 31)} {
		if status, _, errout := here(runtime, os.Geteuid(), name); status != exitOK {
			t.Errorf("%q: %d, %q", name, status, errout)
		}
	}
}

func TestRefusesRoot(t *testing.T) {
	runtime := runtimeFolder(t)
	if status, _, errout := here(runtime, 0, "demo"); status != exitFail || !strings.Contains(errout, "does not run as root") {
		t.Errorf("%d, %q", status, errout)
	}
	if left, err := os.ReadDir(runtime); err != nil || len(left) != 0 {
		t.Errorf("the refusal left %v, %v", left, err)
	}
}

func TestRefusedFolders(t *testing.T) {
	self := os.Geteuid()
	mkdir := func(t *testing.T, path string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	link := func(t *testing.T, path string) {
		t.Helper()
		if err := os.Symlink(t.TempDir(), path); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		// make prepares dir and answers the runtime folder to use.
		make func(t *testing.T, dir string) string
		uid  int
		want string
	}{
		"unset":        {func(*testing.T, string) string { return "" }, self, "XDG_RUNTIME_DIR does not name"},
		"relative":     {func(*testing.T, string) string { return "run" }, self, "XDG_RUNTIME_DIR does not name"},
		"missing":      {func(_ *testing.T, dir string) string { return dir + "/none" }, self, "does not exist"},
		"another user": {func(_ *testing.T, dir string) string { return dir }, self + 1, "belongs to another user"},
		"a file": {func(t *testing.T, dir string) string {
			if err := os.WriteFile(dir+"/f", nil, 0o600); err != nil {
				t.Fatal(err)
			}
			return dir + "/f"
		}, self, "is not a folder"},
		"open runtime folder": {func(t *testing.T, dir string) string { mkdir(t, dir, 0o770); return dir }, self, "other users can write"},
		"link to it":          {func(t *testing.T, dir string) string { link(t, dir+"/l"); return dir + "/l" }, self, "has a link in it"},
		"link above it": {func(t *testing.T, dir string) string {
			mkdir(t, dir+"/real/run", 0o700)
			if err := os.Symlink("real", dir+"/l"); err != nil {
				t.Fatal(err)
			}
			return dir + "/l/run"
		}, self, "has a link in it"},
		"link ataniq": {func(t *testing.T, dir string) string { link(t, dir+"/ataniq"); return dir }, self, "has a link in it"},
		"link egress": {func(t *testing.T, dir string) string {
			mkdir(t, dir+"/ataniq", 0o700)
			link(t, dir+"/ataniq/egress")
			return dir
		}, self, "has a link in it"},
		"link name": {func(t *testing.T, dir string) string {
			mkdir(t, dir+"/ataniq/egress", 0o700)
			link(t, dir+"/ataniq/egress/demo")
			return dir
		}, self, "has a link in it"},
		"open egress": {func(t *testing.T, dir string) string { mkdir(t, dir+"/ataniq/egress", 0o777); return dir }, self, "other users can write"},
		"readable name": {func(t *testing.T, dir string) string {
			mkdir(t, dir+"/ataniq/egress/demo", 0o755)
			return dir
		}, self, "with mode 0700"},
	} {
		t.Run(name, func(t *testing.T) {
			status, _, errout := here(c.make(t, runtimeFolder(t)), c.uid, "demo")
			if status != exitFail || !strings.HasPrefix(errout, "ataniq-egress: refused: ") || !strings.Contains(errout, c.want) {
				t.Errorf("%d, %q", status, errout)
			}
		})
	}
}
