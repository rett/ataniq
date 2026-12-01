package hookport

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// holderGroup is the holder's own group as the fake reader answers it.
const holderGroup = "/sample.slice/lead.service"

// selfPeers answers the holder's own cgroup record and admits every peer as the
// holder's uid in that group. It notes which tasks' groups were read.
type selfPeers struct {
	record string
	err    error

	mu    sync.Mutex
	tasks []string
}

func newSelfPeers(group string) *selfPeers { return &selfPeers{record: "0::" + group + "\n"} }

func (p *selfPeers) Credentials(net.Conn) (*unix.Ucred, error) {
	return &unix.Ucred{Uid: uint32(os.Geteuid()), Pid: 123}, nil
}
func (p *selfPeers) PIDFD(net.Conn) (int, error)   { return 7, nil }
func (p *selfPeers) FDInfo(int) ([]byte, error)    { return []byte("Pid:\t123\n"), nil }
func (p *selfPeers) Stat(int) ([]byte, error)      { return []byte("123 (peer) S 1"), nil }
func (p *selfPeers) Status(int) ([]byte, error)    { return []byte("Threads:\t1\n"), nil }
func (p *selfPeers) Threads(int) ([]string, error) { return []string{"123"}, nil }
func (p *selfPeers) Alive(int) (bool, error)       { return true, nil }
func (p *selfPeers) CloseFD(int) error             { return nil }

func (p *selfPeers) Cgroup(pid int, tid string) ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tasks = append(p.tasks, strconv.Itoa(pid)+"/"+tid)
	return []byte(p.record), p.err
}

func (p *selfPeers) read() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.tasks...)
}

// scratchConfig is the fixture's configuration on the scratch rule with the
// holder's own group, read through peers.
func scratchConfig(t *testing.T, peers PeerReader) Config {
	cfg := fixture(t).cfg
	cfg.Group, cfg.Managed, cfg.Peers = holderGroup, nil, peers
	return cfg
}

// openScratch opens an attempt in a fresh private folder.
func openScratch(t *testing.T) (*Attempt, string) {
	t.Helper()
	dir := privateFolder(t)
	a, err := OpenScratch(dir, scratchConfig(t, newSelfPeers(holderGroup)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Invalidate() })
	return a, dir
}

// failingListener fails every Accept with err.
type failingListener struct {
	net.Listener
	err     error
	accepts int
}

func (l *failingListener) Accept() (net.Conn, error) {
	l.accepts++
	return nil, &net.OpError{Op: "accept", Net: "unix", Err: os.NewSyscallError("accept4", l.err)}
}

func (l *failingListener) Close() error { return nil }

// tryDial dials a socket of the folder through the folder's descriptor.
func tryDial(t *testing.T, folder, name string) error {
	t.Helper()
	d := folderFD(t, folder)
	c, err := net.DialTimeout("unix", fmt.Sprintf("/proc/self/fd/%d/%s", d, name), time.Second)
	if err == nil {
		c.Close()
	}
	return err
}

var testFilter = Filtered{digest: [32]byte{1}}

// privateFolder is an empty folder of the test's own, mode 0700.
func privateFolder(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

// onBind sets afterBind for one case and counts its calls.
func onBind(t *testing.T, fn func(d int, name string)) *int {
	t.Helper()
	calls := new(int)
	afterBind = func(d int, name string) {
		*calls++
		if fn != nil {
			fn(d, name)
		}
	}
	t.Cleanup(func() { afterBind = nil })
	return calls
}

// staleSocket leaves a bound socket entry named name in the folder of d, with
// no listener behind it.
func staleSocket(t *testing.T, d int, name string) {
	t.Helper()
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	if err := unix.Bind(fd, &unix.SockaddrUnix{Name: procPath(d, name)}); err != nil {
		t.Fatal(err)
	}
}

// foreignListener binds and listens on name in the folder of d, as another
// party would, and returns its descriptor.
func foreignListener(t *testing.T, d int, name string) int {
	t.Helper()
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unix.Close(fd) })
	if err := unix.Bind(fd, &unix.SockaddrUnix{Name: procPath(d, name)}); err != nil {
		t.Fatal(err)
	}
	if err := unix.Listen(fd, 4); err != nil {
		t.Fatal(err)
	}
	return fd
}

// folderFD opens dir for a case that works in it by descriptor.
func folderFD(t *testing.T, dir string) int {
	t.Helper()
	d, err := unix.Open(dir, unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unix.Close(d) })
	return d
}

// swapAside moves the bound entry aside and binds a listener of the test's own
// in its place.
func swapAside(t *testing.T) func(d int, name string) {
	return func(d int, name string) {
		if err := unix.Renameat(d, name, d, name+".aside"); err != nil {
			t.Fatal(err)
		}
		foreignListener(t, d, name)
	}
}

// swapAsideAtMode is swapAside with the foreign socket's mode set to a value
// the holder would never ask for, so a test can see whether the holder changed
// it.
func swapAsideAtMode(t *testing.T, mode uint32) func(d int, name string) {
	return func(d int, name string) {
		swapAside(t)(d, name)
		if err := unix.Chmod(procPath(d, name), mode); err != nil {
			t.Fatal(err)
		}
	}
}

func modeOf(t *testing.T, path string) uint32 {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		t.Fatal(err)
	}
	return st.Mode & 07777
}

// foreignMode is neither mode the holder sets on its own sockets.
const foreignMode = 0o640

func sameIno(t *testing.T, path string, want uint64) bool {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		t.Fatal(err)
	}
	return uint64(st.Ino) == want
}

func inoOf(t *testing.T, path string) uint64 {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		t.Fatal(err)
	}
	return uint64(st.Ino)
}

func TestHookWire(t *testing.T) {
	t.Run("ListenFolderMustBeEmpty", func(t *testing.T) {
		for _, kind := range []string{"file", "folder", "link", "stale socket", "port file", "port folder"} {
			t.Run(kind, func(t *testing.T) {
				dir := privateFolder(t)
				var err error
				switch kind {
				case "file":
					err = os.WriteFile(filepath.Join(dir, "x"), []byte("mine"), 0o600)
				case "folder":
					err = os.Mkdir(filepath.Join(dir, "x"), 0o700)
				case "link":
					err = os.Symlink("/nonexistent", filepath.Join(dir, "x"))
				case "stale socket":
					staleSocket(t, folderFD(t, dir), "port")
				case "port file":
					err = os.WriteFile(filepath.Join(dir, "port"), []byte("mine"), 0o600)
				case "port folder":
					err = os.Mkdir(filepath.Join(dir, "port"), 0o700)
				}
				if err != nil {
					t.Fatal(err)
				}
				before := entries(t, dir)
				calls := onBind(t, nil)
				if l, err := Listen(dir); err == nil {
					l.Close()
					t.Fatal("Listen accepted a folder holding an entry")
				}
				if *calls != 0 {
					t.Fatal("Listen bound in a folder that was not empty")
				}
				if got := entries(t, dir); !slices.Equal(got, before) {
					t.Fatalf("the folder changed: %v, was %v", got, before)
				}
			})
		}
	})

	t.Run("ListenFolderHoldsOnlyTheSocket", func(t *testing.T) {
		dir := privateFolder(t)
		l, err := Listen(dir)
		if err != nil {
			t.Fatal(err)
		}
		if got := entries(t, dir); !slices.Equal(got, []string{"port"}) {
			t.Fatal(got)
		}
		l.Close()
		if err := os.Remove(filepath.Join(dir, "port")); err != nil {
			t.Fatal(err)
		}

		calls := onBind(t, func(d int, _ string) {
			fd, err := unix.Openat(d, "extra", unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY|unix.O_CLOEXEC, 0o600)
			if err != nil {
				t.Fatal(err)
			}
			unix.Close(fd)
		})
		if l, err := Listen(dir); err == nil {
			l.Close()
			t.Fatal("Listen accepted a folder that gained an entry")
		} else if !strings.Contains(err.Error(), "left") {
			t.Fatalf("the error does not say the other entry is left: %v", err)
		}
		if *calls != 1 {
			t.Fatal("afterBind ran", *calls, "times")
		}
		// The holder's own socket is gone, the added entry is left.
		if got := entries(t, dir); !slices.Equal(got, []string{"extra"}) {
			t.Fatal(got)
		}
	})

	t.Run("ListenSwappedSocketRefused", func(t *testing.T) {
		dir := privateFolder(t)
		var foreignIno uint64
		onBind(t, func(d int, name string) {
			swapAsideAtMode(t, foreignMode)(d, name)
			foreignIno = inoOf(t, filepath.Join(dir, name))
		})
		l, err := Listen(dir)
		if err == nil {
			l.Close()
			t.Fatal("Listen accepted a swapped socket")
		}
		if !strings.Contains(err.Error(), "not proven") {
			t.Fatalf("the error does not say the entry is left: %v", err)
		}
		// The foreign entry is where it was, and still the same entry.
		if !sameIno(t, filepath.Join(dir, "port"), foreignIno) {
			t.Fatal("the foreign entry at port was replaced or removed")
		}
		if got := modeOf(t, filepath.Join(dir, "port")); got != foreignMode {
			t.Fatalf("the foreign entry's mode was changed from %04o to %04o", foreignMode, got)
		}
	})

	t.Run("ListenProbeNotQueued", func(t *testing.T) {
		dir := privateFolder(t)
		l, err := Listen(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		if err := l.(*net.UnixListener).SetDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
			t.Fatal(err)
		}
		c, err := l.Accept()
		if err == nil {
			c.Close()
			t.Fatal("the identity probe was left queued")
		}
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatal(err)
		}
		// The listener still serves a real connection.
		client := dial(t, dir, "port")
		defer client.Close()
		l.(*net.UnixListener).SetDeadline(time.Now().Add(time.Second))
		a, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		a.Close()
	})

	t.Run("ManagedSwappedSocketRefused", func(t *testing.T) {
		launcherIsMe(t)
		m := managedFixture()
		_, folder := hookFolder(t, m)
		var foreignIno uint64
		onBind(t, func(d int, name string) {
			swapAsideAtMode(t, foreignMode)(d, name)
			foreignIno = inoOf(t, filepath.Join(folder, name))
		})
		if l, err := ListenManaged(folder, HookSocket, m); err == nil {
			l.Close()
			t.Fatal("ListenManaged accepted a swapped socket")
		}
		if !sameIno(t, filepath.Join(folder, HookSocket), foreignIno) {
			t.Fatal("the foreign entry was replaced or removed")
		}
		if got := modeOf(t, filepath.Join(folder, HookSocket)); got != foreignMode {
			t.Fatalf("the foreign entry's mode was changed from %04o to %04o", foreignMode, got)
		}
	})

	t.Run("ManagedLinkSwapLeavesTheTargetAlone", func(t *testing.T) {
		launcherIsMe(t)
		m := managedFixture()
		_, folder := hookFolder(t, m)
		unrelated := filepath.Join(t.TempDir(), "fixture")
		if err := os.WriteFile(unrelated, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(unrelated, 0o600); err != nil {
			t.Fatal(err)
		}
		onBind(t, func(d int, name string) {
			if err := unix.Unlinkat(d, name, 0); err != nil {
				t.Fatal(err)
			}
			if err := unix.Symlinkat(unrelated, d, name); err != nil {
				t.Fatal(err)
			}
		})
		if l, err := ListenManaged(folder, HookSocket, m); err == nil {
			l.Close()
			t.Fatal("ListenManaged accepted a link in place of its socket")
		}
		info, err := os.Stat(unrelated)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Fatalf("refused socket setup changed an unrelated file's mode to %04o", got)
		}
	})

	t.Run("SelfGroupIsTheLeaders", func(t *testing.T) {
		peers := newSelfPeers(holderGroup)
		got, err := SelfGroup(peers)
		if err != nil || got != holderGroup {
			t.Fatal(got, err)
		}
		pid := strconv.Itoa(os.Getpid())
		if tasks := peers.read(); !slices.Equal(tasks, []string{pid + "/" + pid}) {
			t.Fatalf("read %v, want only the leader task %s/%s", tasks, pid, pid)
		}
	})

	t.Run("SelfGroupRefusals", func(t *testing.T) {
		for name, record := range map[string]string{
			"root":          "0::/\n",
			"hybrid":        "1:name:/sample.slice/lead.service\n0::/sample.slice/lead.service\n",
			"two lines":     "0::/sample.slice/lead.service\n0::/sample.slice/other.service\n",
			"noncanonical":  "0::/sample.slice/../lead.service\n",
			"slice":         "0::/sample.slice\n",
			"session scope": "0::/user.slice/user-1.slice/session-2.scope\n",
			"bare suffix":   "0::/sample.slice/.service\n",
		} {
			t.Run(name, func(t *testing.T) {
				if g, err := SelfGroup(&selfPeers{record: record}); err == nil {
					t.Fatalf("SelfGroup accepted %q as %q", record, g)
				}
			})
		}
		if _, err := SelfGroup(&selfPeers{err: errors.New("sample")}); err == nil {
			t.Fatal("SelfGroup accepted a failed read")
		}
	})

	t.Run("OpenScratchRefusesOtherGroup", func(t *testing.T) {
		for name, group := range map[string]string{
			"parent":  "/sample.slice",
			"sibling": "/sample.slice/other.service",
			"child":   holderGroup + "/child",
			"root":    "/",
		} {
			t.Run(name, func(t *testing.T) {
				dir := privateFolder(t)
				calls := onBind(t, nil)
				cfg := scratchConfig(t, newSelfPeers(holderGroup))
				cfg.Group = group
				if a, err := OpenScratch(dir, cfg); err == nil {
					a.Invalidate()
					t.Fatalf("OpenScratch accepted the group %q", group)
				}
				if *calls != 0 || len(entries(t, dir)) != 0 {
					t.Fatal("OpenScratch bound before it refused the group")
				}
			})
		}
		// A holder outside a service unit gets no port at all.
		dir := privateFolder(t)
		cfg := scratchConfig(t, newSelfPeers("/sample.slice"))
		cfg.Group = "/sample.slice"
		if a, err := OpenScratch(dir, cfg); err == nil {
			a.Invalidate()
			t.Fatal("OpenScratch accepted a holder in a slice")
		}
	})

	t.Run("OpenScratchRefusesManaged", func(t *testing.T) {
		m := managedFixture()
		for _, group := range []string{"", holderGroup} {
			dir := privateFolder(t)
			calls := onBind(t, nil)
			cfg := scratchConfig(t, newSelfPeers(holderGroup))
			cfg.Group, cfg.Managed = group, &m
			if a, err := OpenScratch(dir, cfg); err == nil {
				a.Invalidate()
				t.Fatal("OpenScratch accepted a managed workload")
			}
			if *calls != 0 || len(entries(t, dir)) != 0 {
				t.Fatal("OpenScratch bound for a managed workload")
			}
		}
	})

	t.Run("ServeEndAcceptFailed", func(t *testing.T) {
		p := fixture(t)
		l := &failingListener{err: unix.EMFILE}
		err := p.Serve(context.Background(), l, testFilter)
		if !errors.Is(err, unix.EMFILE) {
			t.Fatalf("Serve returned %v, want EMFILE", err)
		}
		s := p.Snapshot()
		if s.End.Reason != EndAcceptFailed || s.End.At.IsZero() || s.Counters.AcceptFailed != 1 || l.accepts != 1 {
			t.Fatalf("end %+v, accept failures %d, accepts %d", s.End, s.Counters.AcceptFailed, l.accepts)
		}
		if err := p.Serve(context.Background(), &failingListener{err: unix.EMFILE}, testFilter); err == nil {
			t.Fatal("a second Serve was accepted")
		}
		if again := p.Snapshot(); again.End != s.End || again.Counters.AcceptFailed != 1 {
			t.Fatal("a refused Serve changed the end", again.End)
		}
	})

	t.Run("ServeEndCancelled", func(t *testing.T) {
		p, l := fixture(t), newQueue()
		ctx, cancel := context.WithCancel(context.Background())
		served := make(chan error, 1)
		go func() { served <- p.Serve(ctx, l, testFilter) }()
		cancel()
		if err := <-served; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		s := p.Snapshot()
		if s.End.Reason != EndCancelled || s.End.At.IsZero() || s.Counters.AcceptFailed != 0 {
			t.Fatalf("end %+v, accept failures %d", s.End, s.Counters.AcceptFailed)
		}
	})

	t.Run("AttemptServeNeedsFilter", func(t *testing.T) {
		a, dir := openScratch(t)
		c := dial(t, dir, "port")
		defer c.Close()
		if err := a.Serve(context.Background(), Filtered{}); err == nil {
			t.Fatal("Serve accepted a zero Filtered")
		}
		s := a.Snapshot()
		if s.Counters.Accepted != 0 || s.End != (End{}) {
			t.Fatalf("a refused Serve accepted %d or recorded an end %+v", s.Counters.Accepted, s.End)
		}
	})

	t.Run("InvalidateEndsServing", func(t *testing.T) {
		a, dir := openScratch(t)
		served := make(chan error, 1)
		go func() { served <- a.Serve(context.Background(), testFilter) }()
		c := dial(t, dir, "port")
		defer c.Close()
		// The first byte of a frame whose length never completes: the port
		// holds the connection mid-exchange.
		if _, err := c.Write([]byte{0}); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(2 * time.Second)
		for a.Snapshot().Counters.Accepted != 1 {
			if time.Now().After(deadline) {
				t.Fatal("the connection was not accepted")
			}
			time.Sleep(5 * time.Millisecond)
		}
		start := time.Now()
		if err := a.Invalidate(); err != nil {
			t.Fatal(err)
		}
		if took := time.Since(start); took > invalidateWait {
			t.Fatalf("Invalidate took %s", took)
		}
		select {
		case err := <-served:
			if !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		case <-time.After(time.Second):
			t.Fatal("Serve has not returned")
		}
		if err := c.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		// A close with unread bytes queued reaches the peer as a reset.
		if _, err := c.Read(make([]byte, 1)); err != io.EOF && !errors.Is(err, syscall.ECONNRESET) {
			t.Fatalf("the held connection was not closed: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(dir, "port")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("the socket is still there", err)
		}
		if err := tryDial(t, dir, "port"); err == nil {
			t.Fatal("a new dial reached the invalidated port")
		}
		if r := a.Snapshot().End.Reason; r != EndCancelled {
			t.Fatal(r)
		}
	})

	t.Run("InvalidateIdempotent", func(t *testing.T) {
		a, dir := openScratch(t)
		if err := a.Invalidate(); err != nil {
			t.Fatal(err)
		}
		if got := entries(t, dir); len(got) != 0 {
			t.Fatal(got)
		}
		// Whatever is there by now is not the attempt's to touch.
		if err := os.WriteFile(filepath.Join(dir, "port"), []byte("later"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := a.Invalidate(); err != nil {
			t.Fatal("a second Invalidate:", err)
		}
		if got := entries(t, dir); !slices.Equal(got, []string{"port"}) {
			t.Fatal("a second Invalidate changed the folder", got)
		}
	})

	t.Run("InvalidateBeforeServe", func(t *testing.T) {
		a, dir := openScratch(t)
		if err := a.Invalidate(); err != nil {
			t.Fatal(err)
		}
		if _, err := a.l.Accept(); !errors.Is(err, net.ErrClosed) {
			t.Fatal("the listener is not closed:", err)
		}
		if _, err := os.Lstat(filepath.Join(dir, "port")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("the socket is still there", err)
		}
		if err := a.Serve(context.Background(), testFilter); err == nil {
			t.Fatal("Serve was accepted after Invalidate")
		}
		if a.Snapshot().End != (End{}) {
			t.Fatal("a refused Serve recorded an end")
		}
	})

	t.Run("InvalidateLeavesReplacedSocket", func(t *testing.T) {
		a, dir := openScratch(t)
		d := folderFD(t, dir)
		if err := unix.Renameat(d, "port", d, "port.old"); err != nil {
			t.Fatal(err)
		}
		foreignListener(t, d, "port")
		foreign := inoOf(t, filepath.Join(dir, "port"))
		err := a.Invalidate()
		if err == nil || !strings.Contains(err.Error(), "left") {
			t.Fatalf("Invalidate did not say the replaced entry is left: %v", err)
		}
		if !sameIno(t, filepath.Join(dir, "port"), foreign) {
			t.Fatal("the replacing entry was removed")
		}
	})

	t.Run("NoDatagramSocket", func(t *testing.T) {
		banned := map[string]bool{"SOCK_DGRAM": true, "SOCK_SEQPACKET": true, "unixgram": true, "unixpacket": true}
		names, err := filepath.Glob("*.go")
		if err != nil {
			t.Fatal(err)
		}
		checked := 0
		for _, name := range names {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			checked++
			ast.Inspect(f, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.Ident:
					if banned[n.Name] {
						t.Errorf("%s names %s", name, n.Name)
					}
				case *ast.BasicLit:
					if v, err := strconv.Unquote(n.Value); n.Kind == token.STRING && err == nil && banned[v] {
						t.Errorf("%s names %q", name, v)
					}
				}
				return true
			})
		}
		if checked == 0 {
			t.Fatal("no file was checked")
		}
	})
}
