package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	_ "unsafe" // for go:linkname

	"ataniq/internal/agentegress"
	"ataniq/internal/leadsandbox/sandboxnet"
	"ataniq/internal/localagent"
)

// No test asks for a listed host at its port: the command would look it up.
// That such a host is reached is tested in internal/agentegress.

const (
	asCommand = "ATANIQ_EGRESS_TEST_COMMAND"
	wait      = 20 * time.Second
)

// revision is that of the files that Ataniq writes for an agent.
//
//go:linkname revision ataniq/internal/localagent.revision
var revision int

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

// user is a made-up user with agents of the real store. The client is a few bytes
// that no kernel would run.
type user struct {
	home, runtime string
}

func newUser(t *testing.T, agents ...string) *user {
	t.Helper()
	// Not t.TempDir: with the test's name in it a socket's path can be too long
	// for an address.
	base, err := os.MkdirTemp("", "e")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				os.Chmod(p, 0o700) // the copy of the client has no write permission
			}
			return nil
		})
		if err := os.RemoveAll(base); err != nil {
			t.Error(err)
		}
	})
	if base, err = filepath.EvalSymlinks(base); err != nil {
		t.Fatal(err)
	}
	u := &user{home: base + "/h", runtime: base + "/r"}
	for _, d := range []string{u.home + "/bin", u.runtime, base + "/versions"} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile("../../internal/localagent/client.json")
	if err != nil {
		t.Fatal(err)
	}
	var client struct{ Program string }
	if err := json.Unmarshal(b, &client); err != nil || client.Program == "" {
		t.Fatal("the client's program is not known: ", err)
	}
	// The name of the file is the client's version, so nothing runs it.
	if err := os.WriteFile(base+"/versions/9.9.9", []byte("\x7fELF a stand-in for the client\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(base+"/versions/9.9.9", u.home+"/bin/"+client.Program); err != nil {
		t.Fatal(err)
	}
	for _, name := range agents {
		if _, err := u.store(t).New(name, "", localagent.Tools{Bwrap: "/nonexistent/bwrap", Probe: "/nonexistent/probe"}); err != nil {
			t.Fatal(err)
		}
	}
	return u
}

func (u *user) getenv(name string) string {
	return map[string]string{"HOME": u.home, "XDG_RUNTIME_DIR": u.runtime, "PATH": u.home + "/bin"}[name]
}

// store has a short runtime folder of its own, which is not there: the paths of the
// holder's sockets would be too long in some folders for temporary files. The
// helper's socket has a shorter one, and the record names neither.
func (u *user) store(t *testing.T) *localagent.Store {
	t.Helper()
	s, err := localagent.Open(func(name string) string {
		if name == "XDG_RUNTIME_DIR" {
			return "/nonexistent"
		}
		return u.getenv(name)
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (u *user) setAccess(t *testing.T, name string, access localagent.Access) {
	t.Helper()
	if _, err := u.store(t).SetAccess(name, access); err != nil {
		t.Fatal(err)
	}
}

// off is the digest of the access of every new agent.
var off = localagent.Access{}.Digest()

func (u *user) command(t *testing.T, args ...string) *exec.Cmd {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*wait)
	t.Cleanup(cancel)
	c := exec.CommandContext(ctx, os.Args[0], args...)
	c.Env = []string{asCommand + "=1", "XDG_RUNTIME_DIR=" + u.runtime, "HOME=" + u.home}
	return c
}

// running is a started command that serves.
type running struct {
	cmd    *exec.Cmd
	socket string
	stderr io.ReadCloser
	log    *bufio.Reader
	first  string // the log's first line
}

func (u *user) start(t *testing.T, name, digest string) *running {
	t.Helper()
	r := &running{cmd: u.command(t, name, digest), socket: filepath.Join(u.runtime, "ataniq", "egress", name, "egress.sock")}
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
	if r.first, err = r.log.ReadString('\n'); err != nil || !strings.HasPrefix(r.first, "ataniq-egress: serving "+name+": ") {
		t.Fatalf("the first line is %q, %v", r.first, err)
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
			u := newUser(t, "notes-2")
			r := u.start(t, "notes-2", off)
			for _, below := range []string{"ataniq", "ataniq/egress", "ataniq/egress/notes-2"} {
				if info, err := os.Lstat(filepath.Join(u.runtime, below)); err != nil || info.Mode() != os.ModeDir|0o700 {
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
	r := newUser(t, "demo").start(t, "demo", off)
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

func TestStartsAfterACrash(t *testing.T) {
	u := newUser(t, "demo")
	r := u.start(t, "demo", off)
	r.end(t, syscall.SIGKILL)
	if _, err := os.Lstat(r.socket); err != nil {
		t.Fatalf("the killed command left no socket: %v", err)
	}
	r = u.start(t, "demo", off)
	refuses(t, r.socket)
}

func TestTwoAtOnce(t *testing.T) {
	u := newUser(t, "demo", "demo-2")
	first := u.start(t, "demo", off)
	second := u.command(t, "demo", off)
	out, _ := second.CombinedOutput()
	if second.ProcessState.ExitCode() != exitFail || string(out) != "ataniq-egress: refused: another ataniq-egress already serves demo\n" {
		t.Errorf("the second: %v, %q", second.ProcessState, out)
	}
	other := u.start(t, "demo-2", off)
	refuses(t, first.socket)
	refuses(t, other.socket)
}

// TestServesWithoutAReaderOfTheLog: a write to a closed standard error raises
// SIGPIPE, which ends a Go program that does not ignore it.
func TestServesWithoutAReaderOfTheLog(t *testing.T) {
	r := newUser(t, "demo").start(t, "demo", off)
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
func (u *user) here(uid int, args ...string) (status int, out, errout string) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var o, e bytes.Buffer
	status = run(ctx, args, process{getenv: u.getenv, uid: uid, out: &o, errout: &e})
	return status, o.String(), e.String()
}

func TestArguments(t *testing.T) {
	longest := strings.Repeat("a", 31)
	u := newUser(t, "a", "demo", longest)
	if status, out, errout := u.here(0, "--help"); status != exitOK || out != usageText || errout != "" {
		t.Errorf("--help: %d, %q, %q", status, out, errout)
	}
	if status, out, errout := u.here(0, "--version"); status != exitOK || out != "ataniq-egress 0.0.0-dev\n" || errout != "" {
		t.Errorf("--version: %d, %q, %q", status, out, errout)
	}
	for _, args := range [][]string{
		{}, {""}, {"demo"}, {off}, {"demo", "other.example.com"}, {"--host=other.example.com"}, {"--host", "other.example.com"},
		{"--help", "demo"}, {"-h"}, {"other.example.com"}, {"2demo"}, {"-demo"}, {"Demo"}, {"de_mo"}, {"demo\n"},
		{"."}, {".."}, {"../demo"}, {"a/b"}, {"d\u00e9mo"}, {strings.Repeat("a", 32)},
		{"", off}, {"2demo", off}, {"demo-", off}, {"Demo", off}, {"demo\n", off}, {"../demo", off}, {"a/b", off}, {"other.example.com", off},
		{strings.Repeat("a", 32), off}, {"demo", ""}, {"demo", off[1:]}, {"demo", off + "0"}, {"demo", strings.ToUpper(off)}, {"demo", off + "\n"},
		{"demo", off, "other.example.com"}, {"demo", "other.example.com", off}, {"--help", off}, {"--version", off},
	} {
		status, out, errout := u.here(os.Geteuid(), args...)
		if status != exitUsage || out != "" || !strings.HasSuffix(errout, usageText) || strings.Contains(errout, "other.example.com") {
			t.Errorf("%q: %d, %q, %q", args, status, out, errout)
		}
	}
	if left, err := os.ReadDir(u.runtime); err != nil || len(left) != 0 {
		t.Errorf("a refusal left %v, %v", left, err)
	}
	for _, name := range []string{"a", "demo", longest} {
		if status, _, errout := u.here(os.Geteuid(), name, off); status != exitOK {
			t.Errorf("%q: %d, %q", name, status, errout)
		}
	}
}

func TestRefusesRoot(t *testing.T) {
	u := newUser(t, "demo")
	if status, _, errout := u.here(0, "demo", off); status != exitFail || !strings.Contains(errout, "does not run as root") {
		t.Errorf("%d, %q", status, errout)
	}
	if left, err := os.ReadDir(u.runtime); err != nil || len(left) != 0 {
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
			u := newUser(t, "demo")
			u.runtime = c.make(t, u.runtime)
			status, _, errout := u.here(c.uid, "demo", off)
			if status != exitFail || !strings.HasPrefix(errout, "ataniq-egress: refused: ") || !strings.Contains(errout, c.want) {
				t.Errorf("%d, %q", status, errout)
			}
		})
	}
}

func TestReach(t *testing.T) {
	p := socketPolicy(t)
	provider := p.TunnelHosts()
	sites := []string{"docs.example.org", "example.org"}
	for name, c := range map[string]struct {
		access  localagent.Access
		hosts   []string
		anyName bool
	}{
		"off":              {localagent.Access{}, provider, false},
		"search":           {localagent.Access{Web: localagent.WebSearch}, provider, false},
		"on":               {localagent.Access{Web: localagent.WebOn}, provider, true},
		"sites":            {localagent.Access{Sites: sites}, slices.Concat(provider, sites), false},
		"search and sites": {localagent.Access{Web: localagent.WebSearch, Sites: sites}, slices.Concat(provider, sites), false},
		"on and sites":     {localagent.Access{Web: localagent.WebOn, Sites: sites}, slices.Concat(provider, sites), true},
		"a provider's host": {localagent.Access{Sites: slices.Sorted(slices.Values([]string{provider[0], "example.org"}))},
			slices.Concat(provider, sites[1:]), false},
	} {
		if err := c.access.Check(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		hosts, anyName := reach(p, c.access)
		if !slices.Equal(hosts, c.hosts) || anyName != c.anyName {
			t.Errorf("%s: %q and %t, want %q and %t", name, hosts, anyName, c.hosts, c.anyName)
		}
	}
	if !slices.Equal(p.TunnelHosts(), provider) {
		t.Error("the policy has other hosts now")
	}
}

// The reason of a refusal tells without a lookup whether every public name passes.
func TestServesTheAccessOfTheRecord(t *testing.T) {
	p := socketPolicy(t)
	u := newUser(t, "demo")
	for _, c := range []struct {
		access localagent.Access
		says   string
		open   bool
	}{
		{localagent.Access{Web: localagent.WebSearch}, "web search, websites by name: 0", false},
		{localagent.Access{Sites: []string{p.TunnelHosts()[0], "zz.example.org"}}, "web off, websites by name: 2", false},
		{localagent.Access{Web: localagent.WebOn, Sites: []string{"example.org"}}, "web on, websites by name: 1", true},
	} {
		u.setAccess(t, "demo", c.access)
		r := u.start(t, "demo", c.access.Digest())
		if !strings.HasSuffix(r.first, c.says+"\n") {
			t.Errorf("%+v: the first line is %q", c.access, r.first)
		}
		for _, target := range append(p.RefusedTunnels(), "10.0.0.1:443", "localhost:443") {
			if err := p.CheckProxyAnswer(ask(t, r.socket, string(sandboxnet.ProxyRequest(target))), 403); err != nil {
				t.Errorf("%+v: %s: %v", c.access, target, err)
			}
		}
		if !c.open {
			refuses(t, r.socket)
		}
		log, _ := r.end(t, syscall.SIGTERM)
		if strings.Contains(log, "reason=not-public ") != c.open || strings.Contains(log, "reason=not-listed ") == c.open {
			t.Errorf("%+v: the log: %q", c.access, log)
		}
	}
}

// A helper that is started again with the access of another start does not serve.
func TestAccessChangedBeforeARestart(t *testing.T) {
	u := newUser(t, "demo")
	on := localagent.Access{Web: localagent.WebOn}
	r := u.start(t, "demo", off)
	u.setAccess(t, "demo", on)
	refuses(t, r.socket) // it goes on with what it has
	r.end(t, syscall.SIGKILL)
	again := u.command(t, "demo", off)
	out, _ := again.CombinedOutput()
	if again.ProcessState.ExitCode() != exitFail || !strings.HasPrefix(string(out), "ataniq-egress: refused: ") ||
		!strings.Contains(string(out), "is not what it was started with: stop it with: ataniq stop demo, and open it again") {
		t.Errorf("started again: %v, %q", again.ProcessState, out)
	}
	if c, err := net.Dial("unix", r.socket); err == nil {
		c.Close()
		t.Error("something listens")
	}
	u.start(t, "demo", on.Digest()).end(t, syscall.SIGTERM)
	u.setAccess(t, "demo", localagent.Access{})
	refuses(t, u.start(t, "demo", off).socket)
}

func TestRefusedRecords(t *testing.T) {
	site := localagent.Access{Sites: []string{"example.org"}}
	record := func(u *user) string { return u.home + "/.local/state/ataniq/local/agents/demo.json" }
	for name, c := range map[string]struct {
		change func(t *testing.T, u *user)
		want   string
	}{
		"missing": {func(t *testing.T, u *user) {
			if err := os.Remove(record(u)); err != nil {
				t.Fatal(err)
			}
		}, `there is no agent "demo"`},
		"another access": {func(t *testing.T, u *user) { u.setAccess(t, "demo", localagent.Access{}) }, "is not what it was started with"},
		"damaged": {func(t *testing.T, u *user) {
			b, err := os.ReadFile(record(u))
			if err != nil {
				t.Fatal(err)
			}
			b = bytes.Replace(b, []byte(`"git": false`), []byte(`"git": true`), 1)
			if err := os.WriteFile(record(u), b, 0o600); err != nil {
				t.Fatal(err)
			}
		}, "demo.json of the agent \"demo\" cannot be used"},
		"another home": {func(t *testing.T, u *user) { u.home = t.TempDir() }, `there is no agent "demo"`},
		"no home":      {func(t *testing.T, u *user) { u.home = "" }, "HOME does not name"},
	} {
		t.Run(name, func(t *testing.T) {
			u := newUser(t, "demo")
			u.setAccess(t, "demo", site)
			c.change(t, u)
			status, _, errout := u.here(os.Geteuid(), "demo", site.Digest())
			if status != exitFail || !strings.HasPrefix(errout, "ataniq-egress: refused: ") || !strings.Contains(errout, c.want) {
				t.Errorf("%d, %q", status, errout)
			}
			if left, err := os.ReadDir(u.runtime); err != nil || len(left) != 0 {
				t.Errorf("the refusal left %v, %v", left, err)
			}
		})
	}
}

// An agent goes on running while Ataniq is updated, and so must its helper.
func TestServesAfterAnUpdate(t *testing.T) {
	u := newUser(t, "demo")
	site := localagent.Access{Sites: []string{"example.org"}}
	u.setAccess(t, "demo", site)
	revision++
	defer func() { revision-- }()
	if _, err := u.store(t).Load("demo"); err == nil {
		t.Fatal("the agent is not one of an older Ataniq")
	}
	if status, _, errout := u.here(os.Geteuid(), "demo", site.Digest()); status != exitOK {
		t.Errorf("%d, %q", status, errout)
	}
	if status, _, _ := u.here(os.Geteuid(), "demo", off); status != exitFail {
		t.Errorf("with another access: %d", status)
	}
}
