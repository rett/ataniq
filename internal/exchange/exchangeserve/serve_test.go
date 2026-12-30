//go:build linux

package exchangeserve

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/exchange/safefs"
	"ataniq/internal/exchange/servecheck"
)

// steps are the names the trace gives, in order.
var steps = []string{"account", "listener", "hello", "view", "network", "hostile-tree", "source-size", "git", "answer", "exec"}

// upTo returns the steps up to and including last.
func upTo(last string) []string { return steps[:slices.Index(steps, last)+1] }

// refusalRow fails one check of a passing setup.
type refusalRow struct {
	name  string
	code  string // the refusal's code, which is also the last step that ran
	last  string // the last step that ran, when it is not the code
	hello string // the caller's line; empty means a valid pack hello
	root  bool   // the row cannot hold when the tests run as root
	spoil func(t *testing.T, cfg *Config, clone string)
}

func refusalRows() []refusalRow {
	return []refusalRow{
		{name: "account: the user id 0", code: "account", spoil: func(t *testing.T, cfg *Config, _ string) {
			cfg.Geteuid = func() int { return 0 }
		}},
		{name: "account: not the clone's owner", code: "account", spoil: func(t *testing.T, cfg *Config, _ string) {
			cfg.Geteuid = func() int { return os.Geteuid() + 1 }
		}},
		{name: "listener", code: "listener", spoil: func(t *testing.T, cfg *Config, _ string) {
			cfg.CheckSocket = func(in, out *os.File) error { return errors.New("no") }
		}},
		{name: "version", code: "version", last: "hello", hello: "ataniq-exchange 2 pack p r\n"},
		{name: "hello: not a line of the protocol", code: "hello", hello: "GET / HTTP/1.0\n"},
		{name: "hello: an answer", code: "hello", hello: "ataniq-exchange 1 ok\n"},
		{name: "project: another project", code: "project", last: "hello", hello: "ataniq-exchange 1 pack q r\n"},
		{name: "project: another role", code: "project", last: "hello", hello: "ataniq-exchange 1 pack p s\n"},
		{name: "view: a writable mount", code: "view", spoil: func(t *testing.T, cfg *Config, _ string) {
			cfg.ReadOnly = func(string) (bool, error) { return false, nil }
		}},
		{name: "view: proc", code: "view", spoil: func(t *testing.T, cfg *Config, _ string) {
			if err := os.Mkdir(filepath.Join(cfg.ViewRoot, "proc"), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "network", code: "network", spoil: func(t *testing.T, cfg *Config, _ string) {
			cfg.Interfaces = func() ([]net.Interface, error) {
				lo, _ := loopbackOnly()
				return append(lo, net.Interface{Index: 2, Name: "eth0", Flags: net.FlagUp}), nil
			}
		}},
		{name: "hostile-tree: alternates", code: "hostile-tree", spoil: func(t *testing.T, cfg *Config, clone string) {
			writeFile(t, filepath.Join(clone, ".git", "objects", "info", "alternates"), "/elsewhere\n")
		}},
		{name: "hostile-tree: a walk that keeps failing", code: "hostile-tree", last: "source-size", root: true, spoil: func(t *testing.T, cfg *Config, clone string) {
			dir := filepath.Join(clone, ".git", "objects", "unreadable")
			if err := os.Mkdir(dir, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(dir, 0o700) })
		}},
		{name: "hostile-tree: a link to a file below the objects", code: "hostile-tree", last: "source-size", spoil: func(t *testing.T, cfg *Config, clone string) {
			outside := filepath.Join(t.TempDir(), "outside")
			writeFile(t, outside, "a file the walk never saw\n")
			fanout := filepath.Join(clone, ".git", "objects", "ab")
			mkdir(t, fanout, "")
			if err := os.Symlink(outside, filepath.Join(fanout, strings.Repeat("0", 38))); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "hostile-tree: objects/pack a link", code: "hostile-tree", last: "source-size", spoil: func(t *testing.T, cfg *Config, clone string) {
			swapForLink(t, filepath.Join(clone, ".git", "objects", "pack"))
		}},
		{name: "hostile-tree: a fan-out folder a link", code: "hostile-tree", last: "source-size", spoil: func(t *testing.T, cfg *Config, clone string) {
			entries, err := os.ReadDir(filepath.Join(clone, ".git", "objects"))
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				if len(e.Name()) == 2 {
					swapForLink(t, filepath.Join(clone, ".git", "objects", e.Name()))
					return
				}
			}
			t.Fatal("the clone has no fan-out folder")
		}},
		{name: "hostile-tree: objects/info a link", code: "hostile-tree", spoil: func(t *testing.T, cfg *Config, clone string) {
			// clonecheck refuses a link on the way to alternates first.
			swapForLink(t, filepath.Join(clone, ".git", "objects", "info"))
		}},
		{name: "hostile-tree: a FIFO below the objects", code: "hostile-tree", last: "source-size", spoil: func(t *testing.T, cfg *Config, clone string) {
			if err := unix.Mkfifo(filepath.Join(clone, ".git", "objects", "pack", "fifo"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "source-size: bytes", code: "source-size", spoil: func(t *testing.T, cfg *Config, _ string) {
			cfg.MaxSource = 1
		}},
		{name: "git: no program", code: "git", spoil: func(t *testing.T, cfg *Config, _ string) {
			cfg.CanExec = func(string) error { return unix.ENOENT }
		}},
	}
}

func writeFile(t *testing.T, p, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestServeRefusalOrder fails one check at a time. The earlier checks ran,
// the later did not, the socket got exactly the refused line and the error
// stream exactly "refused CODE".
func TestServeRefusalOrder(t *testing.T) {
	for _, row := range refusalRows() {
		t.Run(row.name, func(t *testing.T) {
			if row.root && os.Geteuid() == 0 {
				t.Skip("root reads a folder of mode 0")
			}
			root, clone := makeView(t, "p")
			cfg, rec := passing(t, root, "p", "r")
			if row.spoil != nil {
				row.spoil(t, &cfg, clone)
			}
			hello := row.hello
			if hello == "" {
				hello = "ataniq-exchange 1 pack p r\n"
			}
			got := serve(t, cfg, hello)
			last := row.last
			if last == "" {
				last = row.code
			}
			if got.status != 1 {
				t.Errorf("status %d, want 1", got.status)
			}
			if want := upTo(last); !slices.Equal(got.trace, want) {
				t.Errorf("the steps that ran: %q, want %q", got.trace, want)
			}
			if want := "ataniq-exchange 1 refused " + row.code + "\n"; got.socket != want {
				t.Errorf("the socket got %q, want %q", got.socket, want)
			}
			if want := "refused " + row.code + "\n"; got.errw != want {
				t.Errorf("the error stream got %q, want %q", got.errw, want)
			}
			if rec.calls != 0 {
				t.Error("the final step ran")
			}
		})
	}

	t.Run("git: a start that fails after the ok line", func(t *testing.T) {
		root, _ := makeView(t, "p")
		cfg, rec := passing(t, root, "p", "r")
		rec.err = unix.ENOEXEC
		got := serve(t, cfg, "ataniq-exchange 1 pack p r\n")
		if got.status != 1 || !slices.Equal(got.trace, steps) {
			t.Errorf("status %d, steps %q", got.status, got.trace)
		}
		// After the ok line only git writes to the socket.
		if got.socket != "ataniq-exchange 1 ok\n" {
			t.Errorf("the socket got %q", got.socket)
		}
		if !strings.HasPrefix(got.errw, "served pack project=p role=r source=") || !strings.HasSuffix(got.errw, "\nrefused git\n") || strings.Count(got.errw, "\n") != 2 {
			t.Errorf("the error stream got %q", got.errw)
		}
	})

	t.Run("a usage fault", func(t *testing.T) {
		root, _ := makeView(t, "p")
		for name, change := range map[string]func(*Config){
			"a clone elsewhere":     func(c *Config) { c.Clone = filepath.Join(root, "ataniq", "clone", "q") },
			"a clone not clean":     func(c *Config) { c.Clone += "/" },
			"no limit":              func(c *Config) { c.MaxSource = 0 },
			"a project not a name":  func(c *Config) { c.Project = "P" },
			"a relative view root":  func(c *Config) { c.ViewRoot = "view" },
			"a negative hello time": func(c *Config) { c.HelloTimeout = -1 },
		} {
			cfg, rec := passing(t, root, "p", "r")
			change(&cfg)
			got := serve(t, cfg, "ataniq-exchange 1 pack p r\n")
			if got.status != 2 || len(got.trace) != 0 || got.socket != "ataniq-exchange 1 refused internal\n" || got.errw != "refused internal\n" || rec.calls != 0 {
				t.Errorf("%s: %+v", name, got)
			}
		}
	})
}

// unread returns how many bytes wait unread on the server's end.
func unread(t *testing.T, srv *os.File) int {
	t.Helper()
	n := 0
	rc, err := srv.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	rc.Control(func(fd uintptr) {
		buf := make([]byte, 4096)
		if m, _, err := unix.Recvfrom(int(fd), buf, unix.MSG_DONTWAIT); err == nil {
			n = m
		}
	})
	return n
}

// TestServeHelloLimits holds the limits of the hello.
func TestServeHelloLimits(t *testing.T) {
	root, _ := makeView(t, "p")
	run := func(t *testing.T, cfg Config, send string, closeAfter bool) (int, string, string, int, time.Duration) {
		srv, cli := socketpair(t)
		if send != "" {
			cli.Write([]byte(send))
		}
		if closeAfter {
			unix.Shutdown(int(cli.Fd()), unix.SHUT_WR)
		}
		var errw strings.Builder
		start := time.Now()
		status := Run(cfg, srv, srv, &errw)
		took := time.Since(start)
		left := unread(t, srv)
		srv.Close()
		buf := make([]byte, 256)
		n, _ := cli.Read(buf)
		return status, string(buf[:n]), errw.String(), left, took
	}

	t.Run("161 bytes without a newline", func(t *testing.T) {
		cfg, _ := passing(t, root, "p", "r")
		status, sock, errw, left, _ := run(t, cfg, strings.Repeat("x", 161), false)
		if status != 1 || sock != "ataniq-exchange 1 refused hello\n" || errw != "refused hello\n" {
			t.Errorf("status %d, socket %q, error stream %q", status, sock, errw)
		}
		if left != 1 {
			t.Errorf("%d bytes left unread, want 1: the hello read more than 160 bytes", left)
		}
	})
	t.Run("160 bytes with the newline", func(t *testing.T) {
		cfg, _ := passing(t, root, "p", "r")
		line := strings.Repeat("x", 159) + "\n"
		status, sock, _, left, _ := run(t, cfg, line+"rest", false)
		if status != 1 || sock != "ataniq-exchange 1 refused hello\n" || left != 4 {
			t.Errorf("status %d, socket %q, %d left", status, sock, left)
		}
	})
	t.Run("a silent caller", func(t *testing.T) {
		cfg, _ := passing(t, root, "p", "r")
		cfg.HelloTimeout = 300 * time.Millisecond
		status, sock, errw, _, took := run(t, cfg, "", false)
		if status != 1 || sock != "ataniq-exchange 1 refused hello\n" || errw != "refused hello\n" {
			t.Errorf("status %d, socket %q, error stream %q", status, sock, errw)
		}
		if took < 300*time.Millisecond || took > 4*time.Second {
			t.Errorf("the refusal came after %v", took)
		}
	})
	t.Run("a caller that stops in the line", func(t *testing.T) {
		cfg, _ := passing(t, root, "p", "r")
		cfg.HelloTimeout = 300 * time.Millisecond
		status, sock, _, _, _ := run(t, cfg, "ataniq-exchange 1 pack", false)
		if status != 1 || sock != "ataniq-exchange 1 refused hello\n" {
			t.Errorf("status %d, socket %q", status, sock)
		}
	})
	t.Run("a caller that closes in the line", func(t *testing.T) {
		cfg, _ := passing(t, root, "p", "r")
		status, sock, _, _, took := run(t, cfg, "ataniq-exchange 1 pack p r", true)
		if status != 1 || sock != "ataniq-exchange 1 refused hello\n" || took > 4*time.Second {
			t.Errorf("status %d, socket %q, after %v", status, sock, took)
		}
	})
	t.Run("a wrong number", func(t *testing.T) {
		cfg, _ := passing(t, root, "p", "r")
		status, sock, errw, _, _ := run(t, cfg, "ataniq-exchange 7 pack p r\n", false)
		if status != 1 || sock != "ataniq-exchange 1 refused version\n" || errw != "refused version\n" {
			t.Errorf("status %d, socket %q, error stream %q", status, sock, errw)
		}
	})
	t.Run("a wrong project", func(t *testing.T) {
		cfg, _ := passing(t, root, "p", "r")
		status, sock, errw, _, _ := run(t, cfg, "ataniq-exchange 1 measure other r\n", false)
		if status != 1 || sock != "ataniq-exchange 1 refused project\n" || errw != "refused project\n" {
			t.Errorf("status %d, socket %q, error stream %q", status, sock, errw)
		}
	})
}

// TestServeViewCheck holds the view check on temporary roots.
func TestServeViewCheck(t *testing.T) {
	yes := func(string) (bool, error) { return true, nil }
	for name, tc := range map[string]struct {
		change func(t *testing.T, root, clone string)
		ro     func(string) (bool, error)
		ok     bool
	}{
		"exactly the entries":    {func(*testing.T, string, string) {}, yes, true},
		"one more entry, proc":   {func(t *testing.T, root, _ string) { mkdir(t, root, "proc") }, yes, false},
		"one more entry, tmp":    {func(t *testing.T, root, _ string) { mkdir(t, root, "tmp") }, yes, false},
		"a file entry, etc":      {func(t *testing.T, root, _ string) { writeFile(t, filepath.Join(root, "etc"), "") }, yes, false},
		"a missing entry, lib64": {func(t *testing.T, root, _ string) { os.Remove(filepath.Join(root, "lib64")) }, yes, false},
		"a missing entry, dev":   {func(t *testing.T, root, _ string) { os.Remove(filepath.Join(root, "dev")) }, yes, false},
		"ataniq holds more":      {func(t *testing.T, root, _ string) { mkdir(t, root, "ataniq/home") }, yes, false},
		"clone holds another":    {func(t *testing.T, root, _ string) { mkdir(t, root, "ataniq/clone/q") }, yes, false},
		"the project a symlink": {func(t *testing.T, root, clone string) {
			other := filepath.Join(t.TempDir(), "elsewhere")
			if err := os.Rename(clone, other); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(other, clone); err != nil {
				t.Fatal(err)
			}
		}, yes, false},
		"ataniq a symlink": {func(t *testing.T, root, _ string) {
			other := filepath.Join(t.TempDir(), "elsewhere")
			if err := os.Rename(filepath.Join(root, "ataniq"), other); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(other, filepath.Join(root, "ataniq")); err != nil {
				t.Fatal(err)
			}
		}, yes, false},
		"a writable mount":         {func(*testing.T, string, string) {}, func(string) (bool, error) { return false, nil }, false},
		"a mount that cannot read": {func(*testing.T, string, string) {}, func(string) (bool, error) { return true, unix.EACCES }, false},
	} {
		t.Run(name, func(t *testing.T) {
			root, clone := makeView(t, "p")
			tc.change(t, root, clone)
			var asked []string
			ro := func(p string) (bool, error) { asked = append(asked, p); return tc.ro(p) }
			err := checkView(root, "p", ro)
			if (err == nil) != tc.ok {
				t.Errorf("checkView = %v, want ok %v", err, tc.ok)
			}
			if tc.ok && !slices.Equal(asked, []string{clone}) {
				t.Errorf("the mount was asked of %q, want the clone", asked)
			}
		})
	}
	t.Run("the real mount test refuses a clone on a writable mount", func(t *testing.T) {
		root, _ := makeView(t, "p")
		cfg, rec := passing(t, root, "p", "r")
		cfg.ReadOnly = nil
		got := serve(t, cfg, "ataniq-exchange 1 measure p r\n")
		if got.status != 1 || got.socket != "ataniq-exchange 1 refused view\n" || rec.calls != 0 {
			t.Errorf("%+v", got)
		}
	})
}

func mkdir(t *testing.T, root, rel string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, rel), 0o755); err != nil {
		t.Fatal(err)
	}
}

// TestServeNetworkCheck holds the network check, on lists that the test makes
// and, with no list set, on the machine's own. Which answer the last case can
// show depends on the machine: the size line where every interface is a
// loopback device, a refusal elsewhere.
func TestServeNetworkCheck(t *testing.T) {
	lo := net.Interface{Index: 1, Name: "lo", Flags: net.FlagUp | net.FlagLoopback}
	for name, tc := range map[string]struct {
		list func() ([]net.Interface, error)
		ok   bool
	}{
		"loopback only": {func() ([]net.Interface, error) { return []net.Interface{lo}, nil }, true},
		"two loopbacks": {func() ([]net.Interface, error) {
			return []net.Interface{lo, {Index: 2, Name: "lo2", Flags: net.FlagLoopback}}, nil
		}, true},
		"no device": {func() ([]net.Interface, error) { return nil, nil }, true},
		"one more": {func() ([]net.Interface, error) {
			return []net.Interface{lo, {Index: 2, Name: "eth0", Flags: net.FlagUp}}, nil
		}, false},
		"one more, down": {func() ([]net.Interface, error) { return []net.Interface{lo, {Index: 2, Name: "tap0"}}, nil }, false},
		"unreadable":     {func() ([]net.Interface, error) { return nil, errors.New("netlink: refused") }, false},
		"unreadable with a list": {func() ([]net.Interface, error) {
			return []net.Interface{lo}, errors.New("netlink: cut")
		}, false},
	} {
		if err := servecheck.LoopbackOnly(tc.list); (err == nil) != tc.ok {
			t.Errorf("%s: LoopbackOnly = %v, want ok %v", name, err, tc.ok)
		}
	}

	t.Run("the machine's own list", func(t *testing.T) {
		root, clone := makeView(t, "p")
		cfg, rec := passing(t, root, "p", "r")
		cfg.Interfaces = nil
		ifs, err := net.Interfaces()
		status, want, last := 0, fmt.Sprintf("ataniq-exchange 1 size %d\n", objectsSize(t, clone)), "answer"
		if err != nil || slices.ContainsFunc(ifs, func(i net.Interface) bool { return i.Flags&net.FlagLoopback == 0 }) {
			status, want, last = 1, "ataniq-exchange 1 refused network\n", "network"
		}
		t.Logf("this machine lists %d interfaces (error %v): the case shows the step %q", len(ifs), err, last)
		got := serve(t, cfg, "ataniq-exchange 1 measure p r\n")
		if got.status != status || got.socket != want || !slices.Equal(got.trace, upTo(last)) || rec.calls != 0 {
			t.Errorf("%+v, want status %d and %q", got, status, want)
		}
	})
}

// objectsSize is what the test itself counts of the clone's object folder.
func objectsSize(t *testing.T, clone string) int64 {
	t.Helper()
	r, err := safefs.OpenRoot(clone)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	size, err := r.TreeSize(".git/objects", safefs.SizeLimits{MaxBytes: 1 << 40, MaxEntries: MaxSourceEntries})
	if err != nil {
		t.Fatal(err)
	}
	return size.Bytes
}

// TestServeMeasureAnswersTheSize holds that a measure gets the size line of
// the object folder and that git is not started.
func TestServeMeasureAnswersTheSize(t *testing.T) {
	root, clone := makeView(t, "p")
	cfg, rec := passing(t, root, "p", "r")
	got := serve(t, cfg, "ataniq-exchange 1 measure p r\n")
	want := objectsSize(t, clone)
	if want <= 0 {
		t.Fatalf("the object folder counts %d bytes", want)
	}
	if got.status != 0 || got.socket != fmt.Sprintf("ataniq-exchange 1 size %d\n", want) || got.errw != "" {
		t.Errorf("%+v, want the size %d", got, want)
	}
	if !slices.Equal(got.trace, upTo("answer")) || rec.calls != 0 {
		t.Errorf("steps %q, %d final steps", got.trace, rec.calls)
	}
	// The limit is the size itself: exactly at it passes, one byte below
	// is refused.
	cfg.MaxSource = want
	if got := serve(t, cfg, "ataniq-exchange 1 measure p r\n"); got.status != 0 {
		t.Errorf("at the limit: %+v", got)
	}
	cfg.MaxSource = want - 1
	if got := serve(t, cfg, "ataniq-exchange 1 measure p r\n"); got.socket != "ataniq-exchange 1 refused source-size\n" {
		t.Errorf("below the limit: %+v", got)
	}
}

// TestServeTriesTheWalkAgain holds that a walk of the object folder that fails
// is tried again, that the answer is that of the walk that passed, that three
// failed walks are a refusal, and that a refusal by a rule is not tried again.
// A walk is made to fail by moving the object folder aside before it, after
// clonecheck has seen it.
func TestServeTriesTheWalkAgain(t *testing.T) {
	const never = 0
	for _, tc := range []struct {
		name   string
		aside  bool // the object folder is moved aside before walk 1
		back   int  // the walk before which it is put back, or never
		spoil  func(t *testing.T, cfg *Config, clone string)
		refuse string // the code of the refusal; empty means the size line
		walks  []int
	}{
		{name: "the first walk passes", walks: []int{1}},
		{name: "one walk fails", aside: true, back: 2, walks: []int{1, 2}},
		{name: "two walks fail", aside: true, back: 3, walks: []int{1, 2, 3}},
		{name: "every walk fails", aside: true, back: never, refuse: "hostile-tree", walks: []int{1, 2, 3}},
		{name: "a FIFO below the objects", refuse: "hostile-tree", walks: []int{1}, spoil: func(t *testing.T, _ *Config, clone string) {
			if err := unix.Mkfifo(filepath.Join(clone, ".git", "objects", "pack", "fifo"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "over the limit", refuse: "source-size", walks: []int{1}, spoil: func(_ *testing.T, cfg *Config, _ string) {
			cfg.MaxSource = 1
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, clone := makeView(t, "p")
			cfg, rec := passing(t, root, "p", "r")
			if tc.spoil != nil {
				tc.spoil(t, &cfg, clone)
			}
			want := "ataniq-exchange 1 refused " + tc.refuse + "\n"
			if tc.refuse == "" {
				want = fmt.Sprintf("ataniq-exchange 1 size %d\n", objectsSize(t, clone))
			}
			objects := filepath.Join(clone, ".git", "objects")
			move := func(from, to string) {
				if err := os.Rename(from, to); err != nil {
					t.Error(err)
				}
			}
			var walks []int
			cfg.beforeWalk = func(n int) {
				walks = append(walks, n)
				if tc.aside && n == 1 {
					move(objects, objects+"-aside")
				}
				if tc.aside && n == tc.back {
					move(objects+"-aside", objects)
				}
			}
			got := serve(t, cfg, "ataniq-exchange 1 measure p r\n")
			if got.socket != want || (got.status == 0) != (tc.refuse == "") {
				t.Errorf("%+v, want the line %q", got, want)
			}
			if !slices.Equal(walks, tc.walks) {
				t.Errorf("the walks %v, want %v", walks, tc.walks)
			}
			last := "answer"
			if tc.refuse != "" {
				last = "source-size"
			}
			if !slices.Equal(got.trace, upTo(last)) || rec.calls != 0 {
				t.Errorf("steps %q, %d final steps", got.trace, rec.calls)
			}
		})
	}
}

// TestServePackStartIsFixed holds that the final step gets exactly the fixed
// argument vector and environment, whatever the process environment holds,
// and the socket with the caller's bytes after the hello unread.
func TestServePackStartIsFixed(t *testing.T) {
	for _, kv := range [][2]string{
		{"GIT_DIR", "/elsewhere"}, {"GIT_CONFIG_PARAMETERS", "'core.fsmonitor=/bin/true'"},
		{"GIT_CONFIG_COUNT", "1"}, {"GIT_CONFIG_KEY_0", "core.fsmonitor"}, {"GIT_CONFIG_VALUE_0", "/bin/true"},
		{"GIT_EXEC_PATH", "/elsewhere"}, {"HOME", "/elsewhere"}, {"PATH", "/elsewhere"}, {"LD_PRELOAD", "/elsewhere.so"},
	} {
		t.Setenv(kv[0], kv[1])
	}
	root, clone := makeView(t, "p")
	cfg, rec := passing(t, root, "p", "r")
	got := serve(t, cfg, "ataniq-exchange 1 pack p r\n0014command=ls-refs\n")
	if got.status != 0 || got.socket != "ataniq-exchange 1 ok\n" || !slices.Equal(got.trace, steps) {
		t.Fatalf("%+v", got)
	}
	if want := fmt.Sprintf("served pack project=p role=r source=%d\n", objectsSize(t, clone)); got.errw != want {
		t.Errorf("the error stream got %q, want %q", got.errw, want)
	}
	if want := []string{"/usr/bin/git-upload-pack", "--strict", "--timeout=60", clone + "/.git"}; !slices.Equal(rec.argv, want) {
		t.Errorf("argv %q, want %q", rec.argv, want)
	}
	want := []string{
		"PATH=/usr/bin:/bin",
		"HOME=/nonexistent",
		"LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_PROTOCOL=version=2",
		"GIT_NO_LAZY_FETCH=1",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_CONFIG_COUNT=7",
		"GIT_CONFIG_KEY_0=uploadpack.allowFilter", "GIT_CONFIG_VALUE_0=false",
		"GIT_CONFIG_KEY_1=uploadpack.allowAnySHA1InWant", "GIT_CONFIG_VALUE_1=false",
		"GIT_CONFIG_KEY_2=uploadpack.allowRefInWant", "GIT_CONFIG_VALUE_2=false",
		"GIT_CONFIG_KEY_3=core.fsmonitor", "GIT_CONFIG_VALUE_3=false",
		"GIT_CONFIG_KEY_4=core.alternateRefsCommand", "GIT_CONFIG_VALUE_4=",
		"GIT_CONFIG_KEY_5=pack.threads", "GIT_CONFIG_VALUE_5=1",
		"GIT_CONFIG_KEY_6=pack.windowMemory", "GIT_CONFIG_VALUE_6=256m",
	}
	if !slices.Equal(rec.env, want) {
		t.Errorf("env\n %q\nwant\n %q", rec.env, want)
	}
	if string(rec.afterHello) != "0014command=ls-refs\n" {
		t.Errorf("git would find %q after the hello", rec.afterHello)
	}
}

// TestServeWritesNoTreeText holds that no line Run writes holds text of the
// clone: file names, ref names and config hold the marker, and neither the
// socket nor the error stream ever does, in every refusal and when served.
func TestServeWritesNoTreeText(t *testing.T) {
	const marker = "exchange-sample-marker"
	plant := func(t *testing.T, clone string) {
		writeFile(t, filepath.Join(clone, marker+".txt"), marker+"\n")
		gitIn(t, clone, "add", marker+".txt")
		gitIn(t, clone, "commit", "--quiet", "--no-gpg-sign", "-m", marker)
		gitIn(t, clone, "branch", marker)
		gitIn(t, clone, "tag", marker)
		gitIn(t, clone, "config", "user.name", marker)
		gitIn(t, clone, "config", "remote."+marker+".url", "/"+marker)
		if refs := gitIn(t, clone, "for-each-ref"); !strings.Contains(refs, marker) {
			t.Fatalf("the marker is not in the refs: %q", refs)
		}
	}
	check := func(t *testing.T, got served) {
		if strings.Contains(got.socket, marker) || strings.Contains(got.errw, marker) {
			t.Errorf("the marker reached a line: %+v", got)
		}
	}
	for _, row := range refusalRows() {
		t.Run(row.name, func(t *testing.T) {
			if row.root && os.Geteuid() == 0 {
				t.Skip("root reads a folder of mode 0")
			}
			root, clone := makeView(t, "p")
			plant(t, clone)
			cfg, _ := passing(t, root, "p", "r")
			if row.spoil != nil {
				row.spoil(t, &cfg, clone)
			}
			hello := row.hello
			if hello == "" {
				hello = "ataniq-exchange 1 pack p r\n"
			}
			got := serve(t, cfg, hello)
			if got.status != 1 {
				t.Errorf("status %d", got.status)
			}
			check(t, got)
		})
	}
	t.Run("hostile files named with the marker", func(t *testing.T) {
		root, clone := makeView(t, "p")
		plant(t, clone)
		writeFile(t, filepath.Join(clone, ".git", "objects", "info", "alternates"), "/"+marker+"\n")
		writeFile(t, filepath.Join(clone, ".git", "shallow"), marker+"\n")
		cfg, _ := passing(t, root, "p", "r")
		check(t, serve(t, cfg, "ataniq-exchange 1 pack p r\n"))
	})
	for _, mode := range []string{"measure", "pack"} {
		t.Run("served: "+mode, func(t *testing.T) {
			root, clone := makeView(t, "p")
			plant(t, clone)
			cfg, _ := passing(t, root, "p", "r")
			got := serve(t, cfg, "ataniq-exchange 1 "+mode+" p r\n")
			if got.status != 0 {
				t.Errorf("status %d", got.status)
			}
			check(t, got)
		})
	}
}

// TestServeZeroConfigUsesTheRealFacts holds that a zero test field means the
// real fact. The clone must lie at ROOT/ataniq/clone/PROJECT, so a Config
// with no test field at all names /ataniq/clone/PROJECT, which this machine
// does not have: the real account check refuses it. With only the view's root
// set, so that the clone is a folder the test owns, a pipe as both streams is
// refused by the real socket test. Asked directly, the real view check
// refuses the test's own root folder and the real mount test the test's
// temporary clone.
func TestServeZeroConfigUsesTheRealFacts(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the real account check refuses root")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	t.Run("no test field", func(t *testing.T) {
		if _, err := os.Lstat("/ataniq/clone/p"); err == nil {
			t.Skip("this machine has the view's clone folder")
		}
		var errw strings.Builder
		status := Run(Config{Project: "p", Role: "r", Clone: "/ataniq/clone/p", MaxSource: 1 << 30}, r, w, &errw)
		if status != 1 || errw.String() != "refused account\n" {
			t.Errorf("status %d, error stream %q", status, errw.String())
		}
		line, _ := bufio.NewReader(r).ReadString('\n')
		if line != "ataniq-exchange 1 refused account\n" {
			t.Errorf("the pipe got %q", line)
		}
	})

	t.Run("only the view's root", func(t *testing.T) {
		root, clone := makeView(t, "p")
		var errw strings.Builder
		var trace []string
		cfg := Config{Project: "p", Role: "r", Clone: clone, MaxSource: 1 << 30, ViewRoot: root}
		cfg.trace = func(s string) { trace = append(trace, s) }
		status := Run(cfg, r, w, &errw)
		if status != 1 || errw.String() != "refused listener\n" || !slices.Equal(trace, upTo("listener")) {
			t.Errorf("status %d, error stream %q, steps %q", status, errw.String(), trace)
		}
		line, _ := bufio.NewReader(r).ReadString('\n')
		if line != "ataniq-exchange 1 refused listener\n" {
			t.Errorf("the pipe got %q", line)
		}
	})

	t.Run("the real facts asked directly", func(t *testing.T) {
		if err := servecheck.ConnectedSocket(r, w); err == nil {
			t.Error("the real socket test passed a pipe")
		}
		if err := servecheck.ConnectedSocket(r, r); err == nil {
			t.Error("the real socket test passed one end of a pipe")
		}
		srv, _ := socketpair(t)
		if err := servecheck.ConnectedSocket(srv, srv); err != nil {
			t.Errorf("the real socket test refused a connected socket: %v", err)
		}
		other, _ := socketpair(t)
		if err := servecheck.ConnectedSocket(srv, other); err == nil {
			t.Error("the real socket test passed two sockets")
		}
		dir, err := os.MkdirTemp("", "s")
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(dir)
		l, err := net.Listen("unix", filepath.Join(dir, "s"))
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		lf, err := l.(*net.UnixListener).File()
		if err != nil {
			t.Fatal(err)
		}
		defer lf.Close()
		if err := servecheck.ConnectedSocket(lf, lf); err == nil {
			t.Error("the real socket test passed a listening socket")
		}
		if err := checkView("/", "p", mountReadOnly); err == nil {
			t.Error("the real view check passed the test's own root folder")
		}
		_, clone := makeView(t, "p")
		if ro, err := mountReadOnly(clone); err != nil || ro {
			t.Errorf("the real mount test says %v, %v of a temporary clone", ro, err)
		}
		if err := executable(uploadPack); err != nil {
			t.Errorf("the real program check refused %s: %v", uploadPack, err)
		}
		if err := executable(filepath.Join(clone, "file.txt")); err == nil {
			t.Error("the real program check passed a file that is not executable")
		}
	})
}

// TestServeOnABlockingSocket runs the serving side as the unit does: the test
// binary started again with one end of a blocking socket pair as descriptors
// 0 and 1, the view, network and mount facts replaced, and the real final
// step, which replaces the process with /usr/bin/git-upload-pack.
func TestServeOnABlockingSocket(t *testing.T) {
	gitPath(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root, _ := makeView(t, "p")
	start := func(t *testing.T, extra []*os.File, args ...string) (*exec.Cmd, net.Conn, *strings.Builder) {
		srv, cli := socketpair(t)
		if fl, err := unix.FcntlInt(srv.Fd(), unix.F_GETFL, 0); err != nil || fl&unix.O_NONBLOCK != 0 {
			t.Fatalf("the serving end is not blocking: %#x, %v", fl, err)
		}
		var errw strings.Builder
		cmd := exec.Command(self, append([]string{helperWord, root, "p", "r"}, args...)...)
		cmd.Env = []string{}
		cmd.ExtraFiles = extra
		cmd.Stdin, cmd.Stdout, cmd.Stderr = srv, srv, &errw
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		srv.Close()
		// The test's own end may take a deadline: a dup of it as a
		// connection.
		conn, err := net.FileConn(cli)
		if err != nil {
			t.Fatal(err)
		}
		cli.Close()
		t.Cleanup(func() { conn.Close(); cmd.Process.Kill(); cmd.Wait() })
		return cmd, conn, &errw
	}
	readLine := func(t *testing.T, c net.Conn) string {
		c.SetReadDeadline(time.Now().Add(20 * time.Second))
		var line []byte
		b := make([]byte, 1)
		for len(line) < 200 {
			if _, err := c.Read(b); err != nil {
				return string(line)
			}
			line = append(line, b[0])
			if b[0] == '\n' {
				break
			}
		}
		return string(line)
	}

	t.Run("a silent caller", func(t *testing.T) {
		cmd, conn, errw := start(t, nil)
		began := time.Now()
		line := readLine(t, conn)
		took := time.Since(began)
		if line != "ataniq-exchange 1 refused hello\n" {
			t.Errorf("the caller got %q", line)
		}
		if took < 4*time.Second || took > 15*time.Second {
			t.Errorf("the refusal came after %v, want about 5 seconds", took)
		}
		err := cmd.Wait()
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 1 || errw.String() != "refused hello\n" {
			t.Errorf("the serving side ended %v, error stream %q", err, errw.String())
		}
	})

	t.Run("a pack hello", func(t *testing.T) {
		// One more descriptor that the helper inherits, not close-on-exec:
		// git must not hold it. The file is made through a link, so its
		// name is not the real path that /proc/PID/fd shows: only a
		// comparison of the files themselves can find it.
		link := filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(t.TempDir(), link); err != nil {
			t.Fatal(err)
		}
		inherited, err := os.Create(filepath.Join(link, "inherited-descriptor"))
		if err != nil {
			t.Fatal(err)
		}
		defer inherited.Close()
		file, err := inherited.Stat()
		if err != nil {
			t.Fatal(err)
		}
		// isInherited reports whether the entry of /proc/PID/fd is that
		// file. A descriptor that is gone is not.
		isInherited := func(entry string) bool {
			fi, err := os.Stat(entry)
			if errors.Is(err, fs.ErrNotExist) {
				return false
			}
			if err != nil {
				t.Errorf("cannot look at %s: %v", entry, err)
				return false
			}
			return os.SameFile(fi, file)
		}
		if own := fmt.Sprintf("/proc/self/fd/%d", inherited.Fd()); !isInherited(own) {
			t.Fatalf("the comparison does not find the file at the test's own %s", own)
		}
		cmd, conn, errw := start(t, []*os.File{inherited})
		conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if _, err := conn.Write([]byte("ataniq-exchange 1 pack p r\n")); err != nil {
			t.Fatal(err)
		}
		if line := readLine(t, conn); line != "ataniq-exchange 1 ok\n" {
			t.Fatalf("the caller got %q; error stream %q", line, errw.String())
		}
		// git's first packet: four hexadecimal digits of length, then
		// "version 2".
		conn.SetReadDeadline(time.Now().Add(20 * time.Second))
		head := make([]byte, 4)
		if _, err := io.ReadFull(conn, head); err != nil {
			t.Fatalf("no packet from git: %v; error stream %q", err, errw.String())
		}
		n, err := strconv.ParseUint(string(head), 16, 16)
		if err != nil || n < 4 {
			t.Fatalf("the first packet starts %q", head)
		}
		body := make([]byte, n-4)
		if _, err := io.ReadFull(conn, body); err != nil {
			t.Fatal(err)
		}
		if string(body) != "version 2\n" {
			t.Errorf("git's first packet says %q, want version 2", body)
		}
		// The process is git now, and git holds the socket blocking.
		pid := cmd.Process.Pid
		if exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid)); err != nil {
			t.Logf("cannot read the process's program: %v", err)
		} else if filepath.Base(exe) != "git" {
			t.Errorf("the process runs %q after the ok line, want git", exe)
		}
		if info, err := os.ReadFile(fmt.Sprintf("/proc/%d/fdinfo/0", pid)); err != nil {
			t.Logf("cannot read the mode of descriptor 0: %v", err)
		} else {
			flags := ""
			for _, l := range strings.Split(string(info), "\n") {
				if v, ok := strings.CutPrefix(l, "flags:"); ok {
					flags = strings.TrimSpace(v)
				}
			}
			fl, err := strconv.ParseUint(flags, 8, 64)
			if err != nil {
				t.Errorf("descriptor 0 has the flags %q", flags)
			} else if fl&unix.O_NONBLOCK != 0 {
				t.Errorf("git took descriptor 0 over non-blocking (flags %o)", fl)
			} else {
				t.Logf("git took descriptor 0 over blocking (flags %o)", fl)
			}
		}
		// git's error stream is /dev/null, and git holds no descriptor
		// of the helper but the three.
		if target, err := os.Readlink(fmt.Sprintf("/proc/%d/fd/2", pid)); err != nil || target != "/dev/null" {
			t.Errorf("git's descriptor 2 is %q, %v; want /dev/null", target, err)
		}
		fds, err := os.ReadDir(fmt.Sprintf("/proc/%d/fd", pid))
		if err != nil {
			t.Errorf("cannot list git's descriptors: %v", err)
		}
		for _, e := range fds {
			if isInherited(fmt.Sprintf("/proc/%d/fd/%s", pid, e.Name())) {
				t.Errorf("git holds the inherited descriptor as %s", e.Name())
			}
		}
		// The end of the caller's stream ends git.
		conn.(*net.UnixConn).CloseWrite()
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("git ended %v", err)
			}
		case <-time.After(20 * time.Second):
			t.Fatal("git did not end at the end of the caller's stream")
		}
		if !strings.HasPrefix(errw.String(), "served pack project=p role=r source=") || strings.Count(errw.String(), "\n") != 1 {
			t.Errorf("the error stream got %q", errw.String())
		}
	})

	t.Run("a program that cannot be started", func(t *testing.T) {
		// access(X_OK) passes, execve refuses: no program format.
		bad := filepath.Join(t.TempDir(), "no-program")
		if err := os.WriteFile(bad, []byte("not a program\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		cmd, conn, errw := start(t, nil, bad)
		conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if _, err := conn.Write([]byte("ataniq-exchange 1 pack p r\n")); err != nil {
			t.Fatal(err)
		}
		if line := readLine(t, conn); line != "ataniq-exchange 1 ok\n" {
			t.Fatalf("the caller got %q", line)
		}
		err := cmd.Wait()
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 1 {
			t.Errorf("the serving side ended %v", err)
		}
		// The refusal reached the error stream, not /dev/null.
		if got := errw.String(); !strings.HasPrefix(got, "served pack project=p role=r source=") || !strings.HasSuffix(got, "\nrefused git\n") {
			t.Errorf("the error stream got %q", got)
		}
		// Nothing but the ok line went to the socket.
		conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		if rest, _ := io.ReadAll(conn); len(rest) != 0 {
			t.Errorf("after the ok line the socket got %q", rest)
		}
	})
}
