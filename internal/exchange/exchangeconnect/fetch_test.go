//go:build linux

package exchangeconnect

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/exchange/boundedexec"
	"ataniq/internal/exchange/exchangeserve"
	"ataniq/internal/exchange/gitenv"
	"ataniq/internal/exchange/safefs"
	"ataniq/internal/exchange/sandboxplan"
)

// launcherWord, as the first argument, makes the test binary the launcher:
// git starts it in place of git-upload-pack, with this package's Run. It is
// chosen by a word of the argument vector and not by the environment, since
// git gives the program an environment of its own and a measure gets the
// template's environment alone.
const launcherWord = "exchangeconnect-launcher"

// source is the path the test hands git as the source; git appends it to the
// launcher's arguments, and the launcher checks that it came.
const source = "/ataniq/clone/p"

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == launcherWord {
		os.Exit(launcherMain(os.Args[2:]))
	}
	os.Exit(m.Run())
}

// launcherMain is the launcher of the tests. Its arguments are the socket,
// the project, the role and the mode, and in pack mode the source that git
// appended. Peer is left nil: the system's reader judges the listener.
func launcherMain(args []string) int {
	if len(args) < 4 {
		return 3
	}
	measure := args[3] == "measure"
	if measure && len(args) != 4 || !measure && (len(args) != 5 || args[3] != "pack" || args[4] != source) {
		fmt.Fprintf(os.Stderr, "launcher: unexpected arguments %q\n", args)
		return 3
	}
	u := uint32(os.Getuid())
	return Run(Config{Socket: args[0], Project: args[1], Role: args[2], Measure: measure, WantFolderOwner: u, WantListener: u},
		os.Stdin, os.Stdout, os.Stderr)
}

// lockedBuffer is a buffer for writers of several goroutines.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func findGit(t *testing.T) gitenv.Git {
	t.Helper()
	g, err := gitenv.Find()
	if err != nil {
		t.Skipf("no git: %v", err)
	}
	return g
}

// fixture runs a git command of the test's own in dir. Git starts no
// maintenance of its own after the command: that goes on in the background and
// changes the object folder while a test measures it.
func fixture(t *testing.T, g gitenv.Git, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(g.Path, append([]string{"-c", "gc.auto=0", "-c", "maintenance.auto=false"}, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{
		"HOME=" + dir, "PATH=/usr/bin:/bin", "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid",
		"GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid",
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %q: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// exchange is a test listener whose every connection is served by
// exchangeserve.Run, with the view, network and mount facts replaced and a
// final step that starts the real git-upload-pack as a child.
type exchange struct {
	sock, root, clone string
	head              string // the commit on main
	served            lockedBuffer
	gitErr            lockedBuffer
	// moreSettings are settings added to the final step's own
	// GIT_CONFIG_COUNT list, for a control.
	moreSettings [][2]string
}

func newExchange(t *testing.T, g gitenv.Git) *exchange {
	t.Helper()
	x := &exchange{root: t.TempDir()}
	for _, d := range []string{"usr", "bin", "lib", "lib64", "dev"} {
		if err := os.Mkdir(filepath.Join(x.root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	x.clone = filepath.Join(x.root, "ataniq", "clone", "p")
	if err := os.MkdirAll(x.clone, 0o700); err != nil {
		t.Fatal(err)
	}
	fixture(t, g, x.clone, "init", "--quiet", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(x.clone, "file.txt"), []byte("served through both halves\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fixture(t, g, x.clone, "add", "file.txt")
	fixture(t, g, x.clone, "commit", "--quiet", "--no-gpg-sign", "-m", "one")
	x.head = fixture(t, g, x.clone, "rev-parse", "HEAD")

	dir, err := os.MkdirTemp("", "x")
	if err != nil {
		t.Fatal(err)
	}
	x.sock = filepath.Join(dir, "s")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: x.sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	// The accept loop counts itself, so that Wait cannot return while a
	// connection it accepted has not been counted yet.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := l.AcceptUnix()
			if err != nil {
				return
			}
			f, err := c.File()
			c.Close()
			if err != nil {
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer f.Close()
				exchangeserve.Run(x.config(), f, f, &x.served)
			}()
		}
	}()
	t.Cleanup(func() { l.Close(); wg.Wait(); os.RemoveAll(dir) })
	return x
}

func (x *exchange) config() exchangeserve.Config {
	return exchangeserve.Config{
		Project: "p", Role: "r", Clone: x.clone, MaxSource: 1 << 30,
		ViewRoot: x.root,
		ReadOnly: func(string) (bool, error) { return true, nil },
		Interfaces: func() ([]net.Interface, error) {
			return []net.Interface{{Index: 1, Name: "lo", Flags: net.FlagUp | net.FlagLoopback}}, nil
		},
		Exec: x.start,
	}
}

// start is the final step of the tests: the real git-upload-pack as a child
// with exactly the argument vector and environment it was given (and the
// control's settings, when set), the socket as its input and output.
func (x *exchange) start(argv, env []string, socket *os.File) error {
	env = addSettings(env, x.moreSettings)
	cmd := &exec.Cmd{Path: argv[0], Args: argv, Env: env, Stdin: socket, Stdout: socket, Stderr: &x.gitErr}
	return cmd.Run()
}

// addSettings appends settings to the GIT_CONFIG_COUNT list of env.
func addSettings(env []string, more [][2]string) []string {
	if len(more) == 0 {
		return env
	}
	out := make([]string, 0, len(env)+2*len(more))
	count := 0
	for _, kv := range env {
		if n, ok := strings.CutPrefix(kv, "GIT_CONFIG_COUNT="); ok {
			fmt.Sscan(n, &count)
			continue
		}
		out = append(out, kv)
	}
	for i, s := range more {
		out = append(out, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", count+i, s[0]), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", count+i, s[1]))
	}
	return append(out, fmt.Sprintf("GIT_CONFIG_COUNT=%d", count+len(more)))
}

func self(t *testing.T) string {
	t.Helper()
	p, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// measure runs the launcher in measure mode as the fetch does: started
// directly, with no environment.
func (x *exchange) measure(t *testing.T) (boundedexec.Result, error) {
	t.Helper()
	return boundedexec.Run(context.Background(), boundedexec.Cmd{
		Argv:    []string{self(t), launcherWord, x.sock, "p", "r", "measure"},
		Timeout: 30 * time.Second, MaxStdout: 64, MaxStderr: 4096,
	})
}

// fetch fetches main from the exchange into a new bare repository through
// gitenv, with the launcher as the upload-pack program, and returns the
// repository, git's output and the error.
func (x *exchange) fetch(t *testing.T, g gitenv.Git) (string, string, error) {
	t.Helper()
	bare := filepath.Join(t.TempDir(), "mirror.git")
	fixture(t, g, filepath.Dir(bare), "init", "--quiet", "--bare", bare)
	c := gitenv.Cmd{
		GitDir:        bare,
		Protocols:     []string{"file"},
		UploadPack:    []string{self(t), launcherWord, x.sock, "p", "r", "pack"},
		SourceFileURL: true,
		Args: []string{"fetch", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head",
			"--end-of-options", source, "+refs/heads/main:refs/heads/main"},
	}
	argv, err := g.Argv(c)
	if err != nil {
		t.Fatal(err)
	}
	res, err := boundedexec.Run(context.Background(), boundedexec.Cmd{
		Argv: argv, Env: g.Env(c), Timeout: 60 * time.Second, MaxStdout: 1 << 20, MaxStderr: 1 << 20,
	})
	return bare, string(res.Stdout) + string(res.Stderr), err
}

// objectsSize is what the test itself counts of the clone's object folder.
func objectsSize(t *testing.T, clone string) int64 {
	t.Helper()
	r, err := safefs.OpenRoot(clone)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	size, err := r.TreeSize(".git/objects", safefs.SizeLimits{MaxBytes: 1 << 40, MaxEntries: exchangeserve.MaxSourceEntries})
	if err != nil {
		t.Fatal(err)
	}
	return size.Bytes
}

// arrived holds that the commit, its tree and its file arrived in bare.
func arrived(t *testing.T, g gitenv.Git, bare, head string) {
	t.Helper()
	if got := fixture(t, g, bare, "rev-parse", "--verify", "refs/heads/main"); got != head {
		t.Fatalf("main in the bare repository is %q, want %q", got, head)
	}
	if got := fixture(t, g, bare, "cat-file", "-p", head+":file.txt"); got != "served through both halves" {
		t.Errorf("the file of the commit reads %q", got)
	}
}

// TestFetchThroughServeAndConnect is the proof that the design works at all:
// a measure and then a fetch of one branch, by the real git through gitenv,
// through the launcher (this test binary started again) and the serving side
// (exchangeserve.Run on each connection of a test listener) to the real
// git-upload-pack on a real clone.
func TestFetchThroughServeAndConnect(t *testing.T) {
	g := findGit(t)
	x := newExchange(t, g)

	res, err := x.measure(t)
	if err != nil {
		t.Fatalf("the measure: %v\nstdout %q\nstderr %q", err, res.Stdout, res.Stderr)
	}
	n, err := sandboxplan.ParseMeasure(res.Stdout)
	if err != nil || n != objectsSize(t, x.clone) || n <= 0 {
		t.Errorf("the measure printed %q (%d, %v), want the size %d", res.Stdout, n, err, objectsSize(t, x.clone))
	}

	bare, out, err := x.fetch(t, g)
	if err != nil {
		t.Fatalf("the fetch: %v\n%s\nserving side: %s\ngit-upload-pack: %s", err, out, x.served.String(), x.gitErr.String())
	}
	arrived(t, g, bare, x.head)
	if s := x.served.String(); !strings.Contains(s, "served pack project=p role=r source=") || strings.Contains(s, "refused") {
		t.Errorf("the serving side wrote %q", s)
	}
	v, _ := exec.Command(g.Path, "version").Output()
	t.Logf("fetched through both halves with %s", strings.TrimSpace(string(v)))
}

// script writes a program that leaves the file marks/NAME when it runs and
// then, when it was given a git command (as a pack-objects hook is), runs it.
func script(t *testing.T, dir, name string) string {
	t.Helper()
	marks := filepath.Join(dir, "marks")
	if err := os.MkdirAll(marks, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name+".sh")
	body := "#!/bin/sh\n: > '" + filepath.Join(marks, name) + "'\ncase \"$1\" in git|*/git) exec \"$@\" ;; esac\nexit 0\n"
	if err := os.WriteFile(p, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

// marks lists the marks that the scripts of dir left.
func marks(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dir, "marks"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func clearMarks(t *testing.T, dir string) {
	t.Helper()
	for _, n := range marks(t, dir) {
		if err := os.Remove(filepath.Join(dir, "marks", n)); err != nil {
			t.Fatal(err)
		}
	}
}

// TestHostileCloneConfigRunsNothing plants, in the clone's own config and in
// a second file it includes, every setting that would make git start a
// program, each a script that leaves a mark. A plain git command in the
// clone shows the config is read and the scripts run (a control). A fetch
// through both halves then succeeds, the commit arrives, and no mark exists.
// A second control gives the same script as uploadpack.packObjectsHook
// through the final step's own settings, and it leaves its mark. A partial
// clone whose promisor remote is an ext:: command, with an object missing,
// starts nothing either.
//
// Of the planted settings, only uploadpack.packObjectsHook names a program
// that git-upload-pack could start here, and git reads it from protected
// configuration only. core.fsmonitor, core.alternateRefsCommand and
// core.sshCommand cannot be reached in this setup at all: upload-pack reads
// no index, the clone may have no alternate (clonecheck), and upload-pack
// opens no ssh connection. They are planted so that a later git that reads
// them is caught; the overrides of the final step that stop them anyway are
// held by TestServePackStartIsFixed.
func TestHostileCloneConfigRunsNothing(t *testing.T) {
	g := findGit(t)
	x := newExchange(t, g)
	dir := t.TempDir()
	settings := []string{"core.fsmonitor", "core.alternateRefsCommand", "uploadpack.packObjectsHook", "core.sshCommand"}
	slug := func(key string) string { return strings.ToLower(strings.ReplaceAll(key, ".", "-")) }
	for _, key := range settings {
		fixture(t, g, x.clone, "config", key, script(t, dir, "planted-"+slug(key)))
	}
	second := filepath.Join(x.clone, ".git", "second.config")
	var text strings.Builder
	for _, key := range settings {
		section, name, _ := strings.Cut(key, ".")
		fmt.Fprintf(&text, "[%s]\n\t%s = %s\n", section, name, script(t, dir, "included-"+slug(key)))
	}
	if err := os.WriteFile(second, []byte(text.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	fixture(t, g, x.clone, "config", "include.path", second)

	// Control: plain git reads the clone's config and the include, and
	// starts the included fsmonitor.
	fixture(t, g, x.clone, "status", "--porcelain")
	if got := marks(t, dir); !contains(got, "included-core-fsmonitor") {
		t.Fatalf("control: plain git status left the marks %q, want the included fsmonitor's", got)
	}
	clearMarks(t, dir)

	bare, out, err := x.fetch(t, g)
	if err != nil {
		t.Fatalf("the fetch of the hostile clone: %v\n%s\nserving side: %s", err, out, x.served.String())
	}
	arrived(t, g, bare, x.head)
	if got := marks(t, dir); len(got) != 0 {
		t.Errorf("STOP: a planted setting ran through the fetch: %q; the serving view then rests on bubblewrap alone", got)
	}
	for _, key := range settings {
		t.Logf("%s, planted in the config and in an include: no mark after a fetch that brought the commit", key)
	}

	t.Run("control: the hook through the final step's own settings", func(t *testing.T) {
		clearMarks(t, dir)
		x.moreSettings = [][2]string{{"uploadpack.packObjectsHook", script(t, dir, "control-pack-objects-hook")}}
		defer func() { x.moreSettings = nil }()
		bare, out, err := x.fetch(t, g)
		if err != nil {
			t.Fatalf("the fetch with the control hook: %v\n%s", err, out)
		}
		arrived(t, g, bare, x.head)
		if got := marks(t, dir); len(got) != 1 || got[0] != "control-pack-objects-hook" {
			t.Errorf("the control hook left the marks %q, want its own alone", got)
		}
	})

	t.Run("a partial clone with an ext promisor", func(t *testing.T) {
		g := findGit(t)
		y := newExchange(t, g)
		ydir := t.TempDir()
		for _, kv := range [][2]string{
			{"core.repositoryformatversion", "1"},
			{"extensions.partialClone", "origin"},
			{"remote.origin.url", "ext::" + script(t, ydir, "ext-remote")},
			{"remote.origin.promisor", "true"},
			{"remote.origin.partialclonefilter", "blob:none"},
			{"protocol.ext.allow", "always"},
		} {
			fixture(t, g, y.clone, "config", kv[0], kv[1])
		}
		blob := fixture(t, g, y.clone, "rev-parse", y.head+":file.txt")
		if err := os.Remove(filepath.Join(y.clone, ".git", "objects", blob[:2], blob[2:])); err != nil {
			t.Fatal(err)
		}
		_, out, err := y.fetch(t, g)
		if got := marks(t, ydir); len(got) != 0 {
			t.Errorf("STOP: the ext promisor ran: %q", got)
		}
		if err == nil {
			t.Logf("the fetch of a clone with a missing object succeeded")
		} else {
			t.Logf("the fetch of a clone with a missing object ended %v; git said:\n%s", err, lastLines(out, 6))
		}
	})
}

func contains(list []string, s string) bool {
	for _, e := range list {
		if e == s {
			return true
		}
	}
	return false
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
