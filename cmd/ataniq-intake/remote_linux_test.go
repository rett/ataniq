//go:build linux

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/exchange/exchangeserve"
	"ataniq/internal/intake/policy"
	"ataniq/internal/mirror"
)

// connectWord, as the first argument, makes the test binary the launcher:
// the command's connect, started by git in place of git-upload-pack and by
// the fetch as its measure. It is chosen by a word of the argument vector
// and not by the environment: gitenv gives the upload-pack program an
// environment of its own, and the measure gets the template's environment
// alone.
//
// It runs through runCommand, as main does, so that it meets signals as the
// command does.
const connectWord = "intake-test-connect"

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == connectWord {
		os.Exit(runCommand(append([]string{"connect"}, os.Args[2:]...), deps{ConnectTestFields: asTestUser}))
	}
	os.Exit(m.Run())
}

// TestTerminateEndsAWaitingConnect: a terminate ends a connect that has sent
// its request and waits on a serving side that stays silent, for a measure
// and for git's stream. The process ends by the signal itself, well before
// the launcher's own limit for the answer.
func TestTerminateEndsAWaitingConnect(t *testing.T) {
	for name, extra := range map[string][]string{"measure": {"--measure"}, "git's stream": nil} {
		t.Run(name, func(t *testing.T) {
			dir, err := os.MkdirTemp("", "x")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(dir)
			sock := filepath.Join(dir, "s")
			l, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()

			cmd := exec.Command(self(t), append([]string{connectWord, "--socket", sock, "--project", testProject, "--role", testRole}, extra...)...)
			// Git's side of the stream stays open.
			in, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			defer in.Close()
			var out, errb lockedBuffer
			cmd.Stdout, cmd.Stderr = &out, &errb
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			ended := make(chan error, 1)
			go func() { ended <- cmd.Wait() }()
			defer cmd.Process.Kill()

			// The request has arrived: connect is past its checks and waits.
			if err := l.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
				t.Fatal(err)
			}
			c, err := l.AcceptUnix()
			if err != nil {
				t.Fatalf("no connection: %v\n%s", err, errb.String())
			}
			defer c.Close()
			if err := c.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
				t.Fatal(err)
			}
			if _, err := c.Read(make([]byte, 1)); err != nil {
				t.Fatalf("no request: %v\n%s", err, errb.String())
			}

			if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			select {
			case <-ended:
			case <-time.After(10 * time.Second):
				t.Fatal("connect still waits after a terminate")
			}
			ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus)
			if !ok || !ws.Signaled() || ws.Signal() != syscall.SIGTERM {
				t.Errorf("connect ended with %v, want an end by the terminate\n%s", cmd.ProcessState, errb.String())
			}
			if out.String() != "" {
				t.Errorf("connect wrote %q", out.String())
			}
		})
	}
}

// lockedBuffer is a buffer for writers of several goroutines.
type lockedBuffer struct {
	mu sync.Mutex
	b  strings.Builder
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

// servingSide is a test listener whose every connection is served by
// exchangeserve.Run, with the view, network and mount facts replaced and a
// final step that starts the real git-upload-pack as a child. Its clone, at
// ROOT/ataniq/clone/PROJECT, is the lead's clone, which the collecting side
// cannot name.
type servingSide struct {
	root, clone, sock string
	maxSource         int64
	served, gitErr    lockedBuffer
	l                 *net.UnixListener
	wg                sync.WaitGroup // the accept loop and every connection
}

func newServingSide(t *testing.T, w *world, maxSource int64) *servingSide {
	t.Helper()
	s := &servingSide{root: t.TempDir(), maxSource: maxSource}
	for _, d := range []string{"usr", "bin", "lib", "lib64", "dev"} {
		if err := os.Mkdir(filepath.Join(s.root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s.clone = filepath.Join(s.root, "ataniq", "clone", testProject)
	if err := os.MkdirAll(s.clone, 0o700); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, w.git, s.clone, gitEnv(), "init", "--quiet", "--initial-branch=main")

	dir, err := os.MkdirTemp("", "x")
	if err != nil {
		t.Fatal(err)
	}
	s.sock = filepath.Join(dir, "s")
	s.l, err = net.ListenUnix("unix", &net.UnixAddr{Name: s.sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			c, err := s.l.AcceptUnix()
			if err != nil {
				return
			}
			f, err := c.File()
			c.Close()
			if err != nil {
				continue
			}
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				defer f.Close()
				exchangeserve.Run(s.config(), f, f, &s.served)
			}()
		}
	}()
	t.Cleanup(func() { s.words(); os.RemoveAll(dir) })
	return s
}

// words ends the serving side and returns what it wrote to its error stream.
// The answer goes out on the socket before that line is written, so a caller
// that has the answer must wait for the connection's goroutine.
func (s *servingSide) words() string {
	s.l.Close()
	s.wg.Wait()
	return s.served.String()
}

func (s *servingSide) config() exchangeserve.Config {
	return exchangeserve.Config{
		Project: testProject, Role: testRole, Clone: s.clone, MaxSource: s.maxSource,
		ViewRoot: s.root,
		ReadOnly: func(string) (bool, error) { return true, nil },
		Interfaces: func() ([]net.Interface, error) {
			return []net.Interface{{Index: 1, Name: "lo", Flags: net.FlagUp | net.FlagLoopback}}, nil
		},
		Exec: s.start,
	}
}

// start is the final step: the real git-upload-pack as a child with exactly
// the argument vector and environment it was given, the socket as its input
// and output.
func (s *servingSide) start(argv, env []string, socket *os.File) error {
	cmd := &exec.Cmd{Path: argv[0], Args: argv, Env: env, Stdin: socket, Stdout: socket, Stderr: &s.gitErr}
	return cmd.Run()
}

// commit writes files in the lead's clone, commits everything and returns
// the commit.
func (s *servingSide) commit(t *testing.T, w *world, msg string, files map[string]string) string {
	t.Helper()
	for name, content := range files {
		p := filepath.Join(s.clone, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fixtureGit(t, w.git, s.clone, gitEnv(), "add", "-A")
	fixtureGit(t, w.git, s.clone, gitEnv(), "commit", "--quiet", "--no-gpg-sign", "--allow-empty", "-m", msg)
	return fixtureGit(t, w.git, s.clone, gitEnv(), "rev-parse", "HEAD")
}

// base makes the commit the lead's clone starts from and gives it to the
// mirror as the upstream branch main, as the owner does before the first
// fetch.
func (s *servingSide) base(t *testing.T, w *world) string {
	t.Helper()
	id := s.commit(t, w, "base", map[string]string{"base.txt": "base\n"})
	fixtureGit(t, w.git, s.clone, gitEnv(), "push", "--quiet", w.mirrorPath(), id+":refs/heads/main")
	return id
}

func self(t *testing.T) string {
	t.Helper()
	p, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// remoteWorld is a world with the real template loader, a policy loader
// without the owner check, and the mirror.
func remoteWorld(t *testing.T) *world {
	t.Helper()
	w := newWorld(t)
	w.withRealLoader()
	w.withPolicyOfAnyOwner()
	w.initMirror()
	return w
}

// withPolicyOfAnyOwner makes the world read a policy without the owner check.
func (w *world) withPolicyOfAnyOwner() {
	w.loadPolicy = func(path string) (*policy.Policy, error) {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		return policy.Parse(data)
	}
}

// writeJSON writes v as a file of the world's other folder and returns its
// path and its bytes.
func (w *world) writeJSON(name string, v any) (string, []byte) {
	w.t.Helper()
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		w.t.Fatal(err)
	}
	p := filepath.Join(w.other, name)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		w.t.Fatal(err)
	}
	return p, data
}

// remoteTemplate writes the template of a remote fetch through the serving
// side's socket: the launcher is this test binary started again as connect.
// It names no {tree}.
func (w *world) remoteTemplate(sock string) (string, []byte) {
	w.t.Helper()
	launcher := []string{self(w.t), connectWord, "--socket", sock, "--project", "{project}", "--role", "{role}"}
	return w.writeJSON("remote.json", map[string]any{
		"version": 1,
		"serve": map[string]any{
			"upload_pack": launcher,
			"repository":  "/ataniq/clone/{project}",
			"measure":     append(append([]string(nil), launcher...), "--measure"),
			"measure_env": []string{"PATH=/usr/bin:/bin"},
		},
	})
}

// samplePolicy is a policy of the test's project and role for the template
// whose bytes are given. Its marker and login name are neutral words.
func samplePolicy(template []byte) map[string]any {
	sum := sha256.Sum256(template)
	return map[string]any{
		"version": 1, "project": testProject, "role": testRole,
		"template_sha256": hex.EncodeToString(sum[:]),
		"fetch":           map[string]any{"max_source": 1 << 30, "max_staged": 1 << 29, "max_mirror": 8 << 30, "timeout_seconds": 600},
		"screen": map[string]any{"max_commits": 5000, "max_blob_bytes": 1 << 20,
			"login_names": []string{"sample-login"},
			"markers_hex": []string{hex.EncodeToString([]byte("exchange-sample-marker"))}},
		"ordinary":    []string{"/docs/*.md"},
		"owner_first": []string{"/tools/owner-only/"},
		"targets":     []string{"feature/*"},
		"small":       map[string]any{"max_commits": 50, "max_paths": 40, "max_patch_bytes": 1 << 20, "max_file_bytes": 1 << 20},
		"gates":       []map[string]string{{"name": "test", "command": "make test"}},
	}
}

// writePolicy writes a policy and returns its path and its digest.
func (w *world) writePolicy(p map[string]any) (string, string) {
	w.t.Helper()
	path, data := w.writeJSON("policy.json", p)
	sum := sha256.Sum256(data)
	return path, hex.EncodeToString(sum[:])
}

// remoteFetch runs fetch --remote with the template and the policy.
func (w *world) remoteFetch(template, policyPath string, extra ...string) (int, string, string) {
	w.t.Helper()
	args := append([]string{"--role", testRole, "--sandbox", template, "--remote", "--policy", policyPath}, extra...)
	return w.sub("fetch", args...)
}

func TestFetchRemoteNeedsAPolicy(t *testing.T) {
	w := remoteWorld(t)
	w.lead(testRole)
	before := w.refs()
	for name, extra := range map[string][]string{
		"--remote alone":          {"--remote"},
		"--policy alone":          {"--policy", filepath.Join(w.other, "policy.json")},
		"--remote=false --policy": {"--remote=false", "--policy", filepath.Join(w.other, "policy.json")},
		"--remote, empty policy":  {"--remote", "--policy", ""},
	} {
		args := append([]string{"--role", testRole, "--sandbox", w.template()}, extra...)
		code, out, errb := w.sub("fetch", args...)
		if code != exitUsage || out != "" || !strings.Contains(errb, "Run 'ataniq-intake fetch -h' for the usage.") {
			t.Errorf("%s: exit %d\n%s\n%s", name, code, out, errb)
		}
	}
	if len(w.loads) != 0 {
		t.Errorf("a template was loaded: %v", w.loads)
	}
	if w.refs() != before {
		t.Error("refs changed")
	}
}

// TestFetchRemoteNeedsARemoteTemplate: the canary's local template, whose
// serve section names {tree}, with the two flags is refused before anything
// starts.
func TestFetchRemoteNeedsARemoteTemplate(t *testing.T) {
	w := remoteWorld(t)
	w.lead(testRole)
	data, err := os.ReadFile(filepath.Join("..", "..", "qualification", "canary", "templates", "canary-intake.json"))
	if err != nil {
		t.Fatal(err)
	}
	template := filepath.Join(w.other, "canary-intake.json")
	if err := os.WriteFile(template, data, 0o600); err != nil {
		t.Fatal(err)
	}
	pol, _ := w.writePolicy(samplePolicy(data))
	before := w.refs()
	code, out, errb := w.remoteFetch(template, pol)
	if code != exitRefused || out != "" {
		t.Fatalf("exit %d\n%s\n%s", code, out, errb)
	}
	for _, want := range []string{"names the lead's clone on this host", "The sandbox template serves a local tree", "Nothing was run"} {
		if !strings.Contains(errb, want) {
			t.Errorf("the refusal lacks %q:\n%s", want, errb)
		}
	}
	if w.refs() != before {
		t.Error("refs changed")
	}
	es, _ := os.ReadDir(filepath.Join(w.state, "mirrors"))
	for _, e := range es {
		if strings.Contains(e.Name(), "staging") {
			t.Errorf("a staging repository was made: %s", e.Name())
		}
	}
}

// TestFetchRemoteCollectsThroughTheSocket is the collection end to end with
// real git: the measure and the pack run through the command's connect (this
// test binary started again) and a test listener that serves each connection
// with exchangeserve.Run, and one commit arrives under the lead's namespace.
func TestFetchRemoteCollectsThroughTheSocket(t *testing.T) {
	w := remoteWorld(t)
	s := newServingSide(t, w, 1<<30)
	s.base(t, w)
	tip := s.commit(t, w, "the lead's work", map[string]string{"work.txt": "work\n"})
	template, data := w.remoteTemplate(s.sock)
	pol, digest := w.writePolicy(samplePolicy(data))

	code, out, errb := w.remoteFetch(template, pol)
	if code != exitOK {
		t.Fatalf("exit %d\n%s\n%s\nserving side: %s\ngit-upload-pack: %s", code, out, errb, s.words(), s.gitErr.String())
	}
	for _, want := range []string{
		"Fetched the branches of the lead \"lead\" into the mirror.",
		"created refs/leads/lead/heads/main " + tip,
		"Policy digest: " + digest + "\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %q:\n%s", want, out)
		}
	}
	if got := refLines(w.refs())["refs/leads/lead/heads/main"]; got != tip {
		t.Errorf("the lead's main in the mirror is %q, want %s", got, tip)
	}
	if got := w.mirrorGit("rev-list", "--count", "refs/heads/main..refs/leads/lead/heads/main"); got != "1" {
		t.Errorf("%s commits arrived, want 1", got)
	}
	if served := s.words(); !strings.Contains(served, "served pack project=proj role=lead source=") || strings.Contains(served, "refused") {
		t.Errorf("the serving side wrote %q", served)
	}
	if _, err := os.Stat(w.tree(testRole)); err == nil {
		t.Error("the state root holds a lead tree")
	}
}

// TestFetchRemoteScreenRefusal: a symbolic link that one commit adds and the
// next removes refuses the fetch. The refusal names the kind and its count,
// link 1 (the screen counts the record that adds the link; the record that
// removes it is a deleted entry, which only the marker search reads), and no
// path; the mirror is unchanged.
func TestFetchRemoteScreenRefusal(t *testing.T) {
	w := remoteWorld(t)
	s := newServingSide(t, w, 1<<30)
	s.base(t, w)
	if err := os.Symlink("../base.txt", filepath.Join(s.clone, "hidden-shortcut")); err != nil {
		t.Fatal(err)
	}
	s.commit(t, w, "add a link", nil)
	if err := os.Remove(filepath.Join(s.clone, "hidden-shortcut")); err != nil {
		t.Fatal(err)
	}
	s.commit(t, w, "remove the link", nil)
	template, data := w.remoteTemplate(s.sock)
	pol, _ := w.writePolicy(samplePolicy(data))
	before := w.refs()

	code, out, errb := w.remoteFetch(template, pol)
	if code != exitRefused || out != "" {
		t.Fatalf("exit %d\n%s\n%s", code, out, errb)
	}
	if !strings.Contains(errb, "refused by the screen: link 1\n") {
		t.Errorf("the refusal does not say link 1:\n%s", errb)
	}
	if strings.Contains(errb, "hidden-shortcut") || strings.Contains(errb, "base.txt") {
		t.Errorf("the refusal names a path:\n%s", errb)
	}
	if w.refs() != before {
		t.Error("refs changed")
	}
}

// TestFetchRemoteScreensByThePolicy: each setting of the policy's screen
// reaches the screen. One lead's work breaks one setting alone and would pass
// the screen's defaults, which name no login name and no marker and allow a
// file of 4 MiB and 2000 commits. The refusal is the kind and its count, and
// neither the path nor the content.
func TestFetchRemoteScreensByThePolicy(t *testing.T) {
	const blob = 1000
	for name, c := range map[string]struct {
		screen  map[string]any // over the sample policy's screen
		commits []map[string]string
		want    string
	}{
		"a login name": {nil,
			[]map[string]string{{"notes/sample-login/hidden-file": "words\n"}}, "login-name 1"},
		"a marker": {nil,
			[]map[string]string{{"hidden-file": "a line\nwith exchange-sample-marker in it\n"}}, "login-marker 1"},
		"a file over max_blob_bytes": {map[string]any{"max_blob_bytes": blob},
			[]map[string]string{{"hidden-file": strings.Repeat("x", blob+1), "at-the-limit": strings.Repeat("y", blob)}}, "large-file 1"},
		"commits over max_commits": {map[string]any{"max_commits": 2},
			[]map[string]string{{"hidden-file": "1\n"}, {"hidden-file": "2\n"}, {"hidden-file": "3\n"}}, "limit 1"},
	} {
		t.Run(name, func(t *testing.T) {
			w := remoteWorld(t)
			s := newServingSide(t, w, 1<<30)
			s.base(t, w)
			for _, files := range c.commits {
				s.commit(t, w, "the lead's work", files)
			}
			template, data := w.remoteTemplate(s.sock)
			p := samplePolicy(data)
			for k, v := range c.screen {
				p["screen"].(map[string]any)[k] = v
			}
			pol, _ := w.writePolicy(p)
			before := w.refs()

			code, out, errb := w.remoteFetch(template, pol)
			if code != exitRefused || out != "" {
				t.Fatalf("exit %d\n%s\n%s\nserving side: %s", code, out, errb, s.words())
			}
			if !strings.Contains(errb, "refused by the screen: "+c.want+"\n") {
				t.Errorf("the refusal does not say %s alone:\n%s", c.want, errb)
			}
			for _, word := range []string{"hidden-file", "sample-login", "exchange-sample-marker"} {
				if strings.Contains(errb, word) {
					t.Errorf("the refusal holds %q:\n%s", word, errb)
				}
			}
			if w.refs() != before {
				t.Error("refs changed")
			}
		})
	}
}

// TestPolicyLimits: without a flag each limit is the policy's; a lower flag
// gives its own value and leaves the other three; a flag at the policy's
// number is no error and one above it is a usage error.
func TestPolicyLimits(t *testing.T) {
	pf := policy.Fetch{MaxSource: 4000, MaxStaged: 3000, MaxMirror: 9000, Timeout: 10 * time.Minute}
	all := mirror.FetchLimits{MaxSource: 4000, MaxStaged: 3000, MaxMirror: 9000, Timeout: 10 * time.Minute}
	for name, c := range map[string]struct {
		flags, want mirror.FetchLimits
	}{
		"no flag":          {mirror.FetchLimits{}, all},
		"lower max-source": {mirror.FetchLimits{MaxSource: 11}, mirror.FetchLimits{MaxSource: 11, MaxStaged: 3000, MaxMirror: 9000, Timeout: 10 * time.Minute}},
		"lower max-staged": {mirror.FetchLimits{MaxStaged: 12}, mirror.FetchLimits{MaxSource: 4000, MaxStaged: 12, MaxMirror: 9000, Timeout: 10 * time.Minute}},
		"lower max-mirror": {mirror.FetchLimits{MaxMirror: 13}, mirror.FetchLimits{MaxSource: 4000, MaxStaged: 3000, MaxMirror: 13, Timeout: 10 * time.Minute}},
		"lower timeout":    {mirror.FetchLimits{Timeout: time.Minute}, mirror.FetchLimits{MaxSource: 4000, MaxStaged: 3000, MaxMirror: 9000, Timeout: time.Minute}},
		"at the policy's":  {all, all},
	} {
		got, err := policyLimits(pf, c.flags)
		if err != nil || got != c.want {
			t.Errorf("%s: %+v, %v, want %+v", name, got, err, c.want)
		}
	}
	for name, flags := range map[string]mirror.FetchLimits{
		"max-source": {MaxSource: 4001},
		"max-staged": {MaxStaged: 3001},
		"max-mirror": {MaxMirror: 9001},
		"timeout":    {Timeout: 10*time.Minute + 1},
	} {
		var ue *usageError
		if got, err := policyLimits(pf, flags); !errors.As(err, &ue) || got != (mirror.FetchLimits{}) {
			t.Errorf("%s above the policy's: %+v, %v, want a usage error", name, got, err)
		}
	}
}

// TestFetchRemoteMeasureRefusalShowsTheCode: a measure that the serving side
// refuses shows the code; a measure that fails otherwise stays a failure,
// with its text escaped.
func TestFetchRemoteMeasureRefusalShowsTheCode(t *testing.T) {
	t.Run("the serving side refuses source-size", func(t *testing.T) {
		w := remoteWorld(t)
		s := newServingSide(t, w, 1)
		s.base(t, w)
		s.commit(t, w, "the lead's work", map[string]string{"work.txt": "work\n"})
		template, data := w.remoteTemplate(s.sock)
		pol, _ := w.writePolicy(samplePolicy(data))
		before := w.refs()
		code, out, errb := w.remoteFetch(template, pol)
		if code != exitRefused || out != "" || errb != "ataniq-intake fetch: refused by the serving side: source-size\n" {
			t.Fatalf("exit %d\nstdout %q\nstderr %q", code, out, errb)
		}
		if w.refs() != before {
			t.Error("refs changed")
		}
		if !strings.Contains(s.words(), "refused source-size") {
			t.Errorf("the serving side wrote %q", s.words())
		}
	})

	// A measure script that writes the words given to its error stream and
	// ends with the status given.
	measured := func(t *testing.T, words string, status int) (int, string) {
		t.Helper()
		w := remoteWorld(t)
		script := filepath.Join(w.other, "measure.sh")
		body := "#!/bin/sh\nprintf '" + words + "' >&2\nexit " + strconv.Itoa(status) + "\n"
		if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
		template, data := w.writeJSON("measured.json", map[string]any{
			"version": 1,
			"serve": map[string]any{
				"upload_pack": []string{script},
				"repository":  "/ataniq/clone/{project}",
				"measure":     []string{script},
				"measure_env": []string{"PATH=/usr/bin:/bin"},
			},
		})
		pol, _ := w.writePolicy(samplePolicy(data))
		code, out, errb := w.remoteFetch(template, pol)
		if out != "" {
			t.Fatalf("stdout %q", out)
		}
		noControl(t, words, errb)
		return code, errb
	}
	t.Run("the launcher's line with a serving code", func(t *testing.T) {
		code, errb := measured(t, `ataniq-intake connect: refused: hostile-tree\n`, 1)
		if code != exitRefused || errb != "ataniq-intake fetch: refused by the serving side: hostile-tree\n" {
			t.Fatalf("exit %d\nstderr %q", code, errb)
		}
	})
	for name, c := range map[string]struct {
		words  string
		status int
	}{
		"free text":               {`odd \033[2J words\n`, 1},
		"a code outside the list": {`ataniq-intake connect: refused: nonsense\n`, 1},
		"a launcher code":         {`ataniq-intake connect: refused: socket\n`, 1},
		"another status":          {`ataniq-intake connect: refused: source-size\n`, 2},
		"more words":              {`ataniq-intake connect: refused: source-size and more\n`, 1},
	} {
		t.Run(name, func(t *testing.T) {
			code, errb := measured(t, c.words, c.status)
			if code != exitFailed || strings.Contains(errb, "serving side") || !strings.Contains(errb, "mirror: the measure command: boundedexec: command exited with status") {
				t.Fatalf("exit %d\nstderr %q", code, errb)
			}
			if name == "free text" && !strings.Contains(errb, `odd \x1b[2J words`) {
				t.Fatalf("the text is not escaped as before:\n%s", errb)
			}
		})
	}
}

// TestFetchPolicyBindsTemplateAndLimits: the template must be the one whose
// digest the policy names, the policy must be for the command's project and
// role, and a limit flag may lower the policy's number and never raise it.
func TestFetchPolicyBindsTemplateAndLimits(t *testing.T) {
	w := remoteWorld(t)
	marker := filepath.Join(w.other, "measure-ran")
	script := filepath.Join(w.other, "measure.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n: > '"+marker+"'\necho '1000 /objects'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	template, data := w.writeJSON("measured.json", map[string]any{
		"version": 1,
		"serve": map[string]any{
			"upload_pack": []string{script},
			"repository":  "/ataniq/clone/{project}",
			"measure":     []string{script},
			"measure_env": []string{"PATH=/usr/bin:/bin"},
		},
	})
	ran := func() bool {
		_, err := os.Stat(marker)
		os.Remove(marker)
		return err == nil
	}
	before := w.refs()
	edit := func(f func(p map[string]any)) string {
		p := samplePolicy(data)
		f(p)
		path, _ := w.writePolicy(p)
		return path
	}
	limits := func(source int64) func(p map[string]any) {
		return func(p map[string]any) {
			p["fetch"] = map[string]any{"max_source": source, "max_staged": 1 << 29, "max_mirror": 8 << 30, "timeout_seconds": 600}
		}
	}

	refusals := map[string]struct {
		policy func(p map[string]any)
		want   string
	}{
		"another template": {func(p map[string]any) { p["template_sha256"] = strings.Repeat("ab", 32) },
			"refused: template: the SHA-256 of the sandbox template is not the policy's template_sha256"},
		"another project": {func(p map[string]any) { p["project"] = "other" }, "refused: policy: it is for the project \"other\""},
		"another role":    {func(p map[string]any) { p["role"] = "other" }, "refused: policy: it is for the project \"proj\" and the role \"other\""},
		"not a policy":    {func(p map[string]any) { p["version"] = 2 }, "refused: policy: "},
	}
	for name, c := range refusals {
		code, out, errb := w.remoteFetch(template, edit(c.policy))
		if code != exitRefused || out != "" || !strings.Contains(errb, c.want) || ran() {
			t.Errorf("%s: exit %d, measure ran %v\n%s\n%s", name, code, ran(), out, errb)
		}
	}
	// Without the test's loader the policy is read by policy.Load, which
	// wants it owned by root.
	{
		path := edit(func(map[string]any) {})
		saved := w.loadPolicy
		w.loadPolicy = nil
		code, _, errb := w.remoteFetch(template, path)
		if code != exitRefused || !strings.Contains(errb, "refused: policy: the folder is owned by uid") || ran() {
			t.Errorf("policy.Load: exit %d\n%s", code, errb)
		}
		w.loadPolicy = saved
	}

	// A flag above the policy's number is a usage error.
	for name, extra := range map[string][]string{
		"max-source": {"--max-source", "6000"},
		"max-staged": {"--max-staged", "1000000000"},
		"max-mirror": {"--max-mirror", "100000000000"},
		"timeout":    {"--timeout", "11m"},
	} {
		code, _, errb := w.remoteFetch(template, edit(limits(5000)), extra...)
		if code != exitUsage || !strings.Contains(errb, "a flag may only lower it") || ran() {
			t.Errorf("%s above the policy: exit %d\n%s", name, code, errb)
		}
	}
	// The policy's number holds without a flag, and a lower flag is used.
	code, _, errb := w.remoteFetch(template, edit(limits(500)))
	if code != exitRefused || !strings.Contains(errb, "the limit for source is passed: 1000 against 500") || !ran() {
		t.Errorf("the policy's limit: exit %d\n%s", code, errb)
	}
	code, _, errb = w.remoteFetch(template, edit(limits(5000)), "--max-source", "10", "--timeout", "1m")
	if code != exitRefused || !strings.Contains(errb, "the limit for source is passed: 1000 against 10") || !ran() {
		t.Errorf("a lower flag: exit %d\n%s", code, errb)
	}
	if w.refs() != before {
		t.Error("refs changed")
	}
}
