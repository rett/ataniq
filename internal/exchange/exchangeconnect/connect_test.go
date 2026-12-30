//go:build linux

package exchangeconnect

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"ataniq/internal/exchange/exchangewire"
	"ataniq/internal/peercred"
)

// TestConnectSocketChecks holds the checks of the socket's path, folder and
// last name, and the connect.
func TestConnectSocketChecks(t *testing.T) {
	if uid == 0 {
		t.Skip("the folder checks need an owner that is not root")
	}
	s := listen(t, answer("ataniq-exchange 1 size 7\n"))
	if got := launch(testConfig(s.path, true), nil); got.status != 0 || got.stdout != "7\n" {
		t.Fatalf("the control does not pass: %+v", got)
	}
	dir := shortDir(t)
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(s.path, link); err != nil {
		t.Fatal(err)
	}
	linkedDir := filepath.Join(dir, "dir")
	if err := os.Symlink(filepath.Dir(s.path), linkedDir); err != nil {
		t.Fatal(err)
	}
	group := shortDir(t)
	others := shortDir(t)
	for d, mode := range map[string]os.FileMode{group: 0o730, others: 0o702} {
		l, err := net.Listen("unix", filepath.Join(d, "s"))
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		if err := os.Chmod(d, mode); err != nil {
			t.Fatal(err)
		}
	}
	for name, tc := range map[string]struct {
		path  string
		owner uint32
	}{
		"a relative path":              {"x/s", uid},
		"an empty path":                {"", uid},
		"a path not clean":             {filepath.Dir(s.path) + "//s", uid},
		"a path with dot dot":          {filepath.Dir(s.path) + "/../" + filepath.Base(filepath.Dir(s.path)) + "/s", uid},
		"a path of 108 bytes":          {"/" + strings.Repeat("x", 107), uid},
		"another owner of the folder":  {s.path, uid + 1},
		"a folder writable by group":   {filepath.Join(group, "s"), uid},
		"a folder writable by others":  {filepath.Join(others, "s"), uid},
		"a regular file":               {file, uid},
		"a symlink to the socket":      {link, uid},
		"the socket through a symlink": {filepath.Join(linkedDir, "s"), uid},
		"nothing there":                {filepath.Join(dir, "none"), uid},
		"the folder missing":           {filepath.Join(dir, "none", "s"), uid},
		"a file where the folder is":   {filepath.Join(file, "s"), uid},
	} {
		cfg := testConfig(tc.path, true)
		cfg.WantFolderOwner = tc.owner
		if got := launch(cfg, nil); got.status != 1 || got.stderr != refusal(exchangewire.CodeSocket) || got.stdout != "" {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if n := len(s.hellos()); n != 1 {
		t.Errorf("the listener saw %d connections, want only the control's", n)
	}

	t.Run("a relative path to the real socket", func(t *testing.T) {
		t.Chdir(filepath.Dir(s.path))
		if fi, err := os.Lstat("s"); err != nil || fi.Mode().Type() != os.ModeSocket {
			t.Fatalf("the relative path does not reach the socket: %v", err)
		}
		if got := launch(testConfig("s", true), nil); got.status != 1 || got.stderr != refusal(exchangewire.CodeSocket) {
			t.Errorf("%+v", got)
		}
	})
	t.Run("a path over 107 bytes to a real socket in a private folder", func(t *testing.T) {
		deep := filepath.Join(shortDir(t), strings.Repeat("d", 110))
		if err := os.Mkdir(deep, 0o700); err != nil {
			t.Fatal(err)
		}
		// Bound by a relative name: the absolute path does not fit an address.
		t.Chdir(deep)
		l, err := net.Listen("unix", "s")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		path := filepath.Join(deep, "s")
		if fi, err := os.Lstat(path); err != nil || fi.Mode().Type() != os.ModeSocket || len(path) <= 107 {
			t.Fatalf("the long path (%d bytes) is not a socket: %v", len(path), err)
		}
		if got := launch(testConfig(path, true), nil); got.status != 1 || got.stderr != refusal(exchangewire.CodeSocket) {
			t.Errorf("%+v", got)
		}
	})
	t.Run("a socket nobody listens on", func(t *testing.T) {
		path := filepath.Join(shortDir(t), "s")
		l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		l.SetUnlinkOnClose(false)
		l.Close()
		if got := launch(testConfig(path, true), nil); got.status != 1 || got.stderr != refusal(exchangewire.CodeConnect) {
			t.Errorf("%+v", got)
		}
	})
}

// TestConnectPeerCheck holds the check of the listener's account: the
// system's reader accepts a listener of the wanted account, and a listener
// of another account, a fake of another and a reader that fails are refused
// before the hello.
func TestConnectPeerCheck(t *testing.T) {
	s := listen(t, answer("ataniq-exchange 1 size 42\n"))
	if got := launch(testConfig(s.path, true), nil); got.status != 0 || got.stdout != "42\n" || got.stderr != "" {
		t.Errorf("the system's reader, the test's own listener: %+v", got)
	}
	before := len(s.hellos())
	for name, tc := range map[string]struct {
		reader peercred.Reader
		want   uint32
	}{
		"the system's reader, another account": {nil, uid + 1},
		"a fake of another account":            {&peercred.Fake{Cred: peercred.Cred{UID: uid + 1}}, uid},
		"a reader that fails":                  {&peercred.Fake{Err: peercred.ErrNoPidfd}, uid},
	} {
		cfg := testConfig(s.path, true)
		cfg.Peer, cfg.WantListener = tc.reader, tc.want
		if got := launch(cfg, nil); got.status != 1 || got.stderr != refusal(exchangewire.CodePeer) || got.stdout != "" {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// A refused listener gets no hello: its connection ends empty.
	deadline := time.Now().Add(5 * time.Second)
	for len(s.hellos()) < before+3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	for _, h := range s.hellos()[before:] {
		if h != "" {
			t.Errorf("a refused listener got the hello %q", h)
		}
	}
	cfg := testConfig(s.path, true)
	cfg.Peer = &peercred.Fake{Cred: peercred.Cred{UID: uid}}
	if got := launch(cfg, nil); got.status != 0 || got.stdout != "42\n" {
		t.Errorf("a fake of the wanted account: %+v", got)
	}
}

// TestConnectMeasurePrintsTheNumber holds the measure.
func TestConnectMeasurePrintsTheNumber(t *testing.T) {
	for name, tc := range map[string]struct {
		answer  string
		measure bool
		want    result
	}{
		"a size":                 {"ataniq-exchange 1 size 123456789\n", true, result{0, "123456789\n", ""}},
		"the size 0":             {"ataniq-exchange 1 size 0\n", true, result{0, "0\n", ""}},
		"bytes after the size":   {"ataniq-exchange 1 size 5\nmore", true, result{0, "5\n", ""}},
		"an ok line to measure":  {"ataniq-exchange 1 ok\n", true, result{1, "", refusal(exchangewire.CodeReply)}},
		"a size line to a pack":  {"ataniq-exchange 1 size 5\n", false, result{1, "", refusal(exchangewire.CodeReply)}},
		"a refusal of the serve": {"ataniq-exchange 1 refused source-size\n", true, result{1, "", refusal(exchangewire.CodeSourceSize)}},
	} {
		s := listen(t, answer(tc.answer))
		if got := launch(testConfig(s.path, tc.measure), nil); got != tc.want {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
		wantHello := "ataniq-exchange 1 pack p r\n"
		if tc.measure {
			wantHello = "ataniq-exchange 1 measure p r\n"
		}
		if h := s.hellos(); len(h) != 1 || h[0] != wantHello {
			t.Errorf("%s: the serving side got %q", name, h)
		}
	}
}

// TestConnectAnswersFromTheClosedListOnly holds that whatever the serving
// side sends, standard error holds only the refusal form with a word of the
// closed lists.
func TestConnectAnswersFromTheClosedListOnly(t *testing.T) {
	const marker = "exchange-sample-marker"
	form := regexp.MustCompile(`^ataniq-intake connect: refused: ([a-z-]+)\n$`)
	for name, tc := range map[string]struct {
		handle func(*net.UnixConn, string)
		code   exchangewire.Code
	}{
		"free text":              {answer("fatal: " + marker + "\n"), exchangewire.CodeReply},
		"a long line":            {answer(strings.Repeat(marker, 30)), exchangewire.CodeReply},
		"a long line, newline":   {answer(strings.Repeat(marker, 30) + "\n"), exchangewire.CodeReply},
		"nothing":                {func(*net.UnixConn, string) {}, exchangewire.CodeNoAnswer},
		"a part and the end":     {answer("ataniq-exchange 1 si"), exchangewire.CodeReply},
		"a code of the launcher": {answer("ataniq-exchange 1 refused idle\n"), exchangewire.CodeReply},
		"an unknown code":        {answer("ataniq-exchange 1 refused " + marker + "\n"), exchangewire.CodeReply},
		"another version":        {answer("ataniq-exchange 2 refused " + marker + "\n"), exchangewire.CodeReply},
		"a NUL byte":             {answer("ataniq-exchange 1 ok\x00\n"), exchangewire.CodeReply},
		"a refusal":              {answer("ataniq-exchange 1 refused hostile-tree\n"), exchangewire.CodeHostileTree},
		"silence": {func(*net.UnixConn, string) {
			time.Sleep(600 * time.Millisecond)
		}, exchangewire.CodeNoAnswer},
	} {
		s := listen(t, tc.handle)
		cfg := testConfig(s.path, false)
		cfg.Limits.Answer = 300 * time.Millisecond
		got := launch(cfg, nil)
		m := form.FindStringSubmatch(got.stderr)
		if got.status != 1 || m == nil || exchangewire.Code(m[1]) != tc.code || got.stdout != "" {
			t.Errorf("%s: %+v, want the code %s", name, got, tc.code)
			continue
		}
		if c := exchangewire.Code(m[1]); !exchangewire.IsServeCode(c) && !exchangewire.IsLauncherCode(c) {
			t.Errorf("%s: printed %q", name, c)
		}
		if strings.Contains(got.stderr, marker) {
			t.Errorf("%s: the other side's bytes reached standard error", name)
		}
	}
}

// TestConnectRelayHalfClose holds the relay: no byte of the stream is taken
// with the answer, the end of standard input closes only the write side of
// the socket, and the end of the socket's stream ends Run at once, with
// standard output closed, whether standard input has ended or not.
func TestConnectRelayHalfClose(t *testing.T) {
	t.Run("standard input ends first", func(t *testing.T) {
		got := make(chan string, 1)
		s := listen(t, func(c *net.UnixConn, _ string) {
			c.Write([]byte("ataniq-exchange 1 ok\nfirst-from-the-serving-side;"))
			data, _ := io.ReadAll(c) // until the launcher closes its write side
			got <- string(data)
			c.Write([]byte("after-the-end-of-input"))
		})
		var out, errw sink
		status := Run(testConfig(s.path, false), strings.NewReader("from-git"), &out, &errw)
		if status != 0 || errw.String() != "" {
			t.Errorf("status %d, standard error %q", status, errw.String())
		}
		if want := "first-from-the-serving-side;after-the-end-of-input"; out.String() != want {
			t.Errorf("standard output %q, want %q", out.String(), want)
		}
		if g := <-got; g != "from-git" {
			t.Errorf("the serving side got %q after the hello", g)
		}
		if !out.isClosed() {
			t.Error("standard output was not closed")
		}
	})
	t.Run("the serving side closes right after ok", func(t *testing.T) {
		s := listen(t, answer("ataniq-exchange 1 ok\n"))
		var out, errw sink
		start := time.Now()
		status := Run(testConfig(s.path, false), blockingReader(t), &out, &errw)
		if took := time.Since(start); took > 5*time.Second {
			t.Errorf("Run returned after %v, want at once", took)
		}
		if status != 0 || out.String() != "" || errw.String() != "" || !out.isClosed() {
			t.Errorf("status %d, output %q, error %q, closed %v", status, out.String(), errw.String(), out.isClosed())
		}
	})
	t.Run("the serving side closes in the stream", func(t *testing.T) {
		s := listen(t, answer("ataniq-exchange 1 ok\npart of a stream"))
		var out, errw sink
		status := Run(testConfig(s.path, false), blockingReader(t), &out, &errw)
		if status != 0 || out.String() != "part of a stream" || !out.isClosed() {
			t.Errorf("status %d, output %q", status, out.String())
		}
	})
}

// TestConnectIdleLimit holds that a relay without a byte for the idle limit
// is refused, and that bytes keep it alive.
func TestConnectIdleLimit(t *testing.T) {
	t.Run("silence", func(t *testing.T) {
		release := make(chan struct{})
		s := listen(t, func(c *net.UnixConn, _ string) {
			c.Write([]byte("ataniq-exchange 1 ok\n"))
			<-release
		})
		defer close(release)
		cfg := testConfig(s.path, false)
		cfg.Limits.Idle = 300 * time.Millisecond
		var out, errw sink
		start := time.Now()
		status := Run(cfg, blockingReader(t), &out, &errw)
		took := time.Since(start)
		if status != 1 || errw.String() != refusal(exchangewire.CodeIdle) {
			t.Errorf("status %d, standard error %q", status, errw.String())
		}
		if took < 300*time.Millisecond || took > 5*time.Second {
			t.Errorf("the idle refusal came after %v", took)
		}
	})
	t.Run("bytes keep it alive", func(t *testing.T) {
		s := listen(t, func(c *net.UnixConn, _ string) {
			c.Write([]byte("ataniq-exchange 1 ok\n"))
			for range 10 {
				time.Sleep(100 * time.Millisecond)
				c.Write([]byte("."))
			}
		})
		cfg := testConfig(s.path, false)
		cfg.Limits.Idle = 300 * time.Millisecond
		var out, errw sink
		status := Run(cfg, blockingReader(t), &out, &errw)
		if status != 0 || out.String() != ".........." || errw.String() != "" {
			t.Errorf("status %d, output %q, error %q", status, out.String(), errw.String())
		}
	})
}

// TestConnectZeroConfigDemandsRoot holds that the zero test fields are the
// production values: root owns the folder and root listens.
func TestConnectZeroConfigDemandsRoot(t *testing.T) {
	if uid == 0 {
		t.Skip("the test user is root")
	}
	s := listen(t, answer("ataniq-exchange 1 size 1\n"))
	got := launch(Config{Socket: s.path, Project: "p", Role: "r", Measure: true}, nil)
	if got.status != 1 || got.stderr != refusal(exchangewire.CodeSocket) {
		t.Errorf("no test field: %+v", got)
	}
	got = launch(Config{Socket: s.path, Project: "p", Role: "r", Measure: true, WantFolderOwner: uid}, nil)
	if got.status != 1 || got.stderr != refusal(exchangewire.CodePeer) {
		t.Errorf("with the folder check passed: %+v", got)
	}
	if l := (Limits{}).withDefaults(); l != (Limits{Dial: 5 * time.Second, Answer: 15 * time.Second, Idle: 120 * time.Second}) {
		t.Errorf("the default limits are %+v", l)
	}
	if got := launch(Config{Socket: s.path, Project: "P", Role: "r"}, nil); got.status != 2 {
		t.Errorf("a project that is not a name: %+v", got)
	}
	if got := Run(Config{Socket: s.path, Project: "p", Role: "r"}, nil, io.Discard, io.Discard); got != 2 {
		t.Errorf("a pack without standard input: %d", got)
	}
}
