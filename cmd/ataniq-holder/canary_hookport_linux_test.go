//go:build linux && ataniq_canary

package main

import (
	"context"
	"errors"
	"fmt"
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

	"ataniq/internal/agentsession"
	"ataniq/internal/agentsession/hookwire"
	"ataniq/internal/leadholder/hookport"
	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadholder/serve"
	"ataniq/internal/pack"
)

// sampleHolderGroup is the holder's own group as the fake reader answers it,
// the group of the rig's fake cgroup tree.
const sampleHolderGroup = "/sample.slice/lead.service"

// testHookBuild is a hook build for tests: one row and a decoder that refuses
// every frame. Nothing here serves a frame.
func testHookBuild() *hookBuild {
	return &hookBuild{
		table: hookwire.Table{{ID: "start", Event: "start", Output: "none", Fields: []pack.HookField{{Name: "session"}}}},
		form:  "printable",
		decode: func(pack.HookRow, hookwire.Request, []byte) (agentsession.HookReport, string, error) {
			return agentsession.HookReport{}, "", errors.New("no frame is decoded in this test")
		},
	}
}

// holderPeers answers the holder's own cgroup record, that of group, and notes
// the tasks read. It reads nothing else: no test here serves a peer.
type holderPeers struct {
	group string
	mu    sync.Mutex
	tasks []string
}

func (p *holderPeers) read() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.tasks...)
}

var errNoPeer = errors.New("no peer is read in this test")

func (p *holderPeers) Credentials(net.Conn) (*unix.Ucred, error) { return nil, errNoPeer }
func (p *holderPeers) PIDFD(net.Conn) (int, error)               { return -1, errNoPeer }
func (p *holderPeers) FDInfo(int) ([]byte, error)                { return nil, errNoPeer }
func (p *holderPeers) Stat(int) ([]byte, error)                  { return nil, errNoPeer }
func (p *holderPeers) Status(int) ([]byte, error)                { return nil, errNoPeer }
func (p *holderPeers) Threads(int) ([]string, error)             { return nil, errNoPeer }
func (p *holderPeers) Alive(int) (bool, error)                   { return false, errNoPeer }
func (p *holderPeers) CloseFD(int) error                         { return nil }

func (p *holderPeers) Cgroup(pid int, tid string) ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tasks = append(p.tasks, strconv.Itoa(pid)+"/"+tid)
	return []byte("0::" + p.group + "\n"), nil
}

// hookRecord is what the recording hookServe and the invalidation seam saw.
type hookRecord struct {
	runtime string
	// ret is what the serve returns at once; nil serves until ctx ends.
	ret func() error

	mu            sync.Mutex
	calls         int
	attempt       *hookport.Attempt
	sockets       []string
	invalidations []error
}

func (h *hookRecord) serve(ctx context.Context, a *hookport.Attempt) error {
	h.mu.Lock()
	h.calls++
	h.attempt = a
	h.sockets = nil
	for _, name := range []string{serve.AttachSocket, serve.ControlSocket} {
		if st, err := os.Lstat(filepath.Join(h.runtime, name)); err == nil && st.Mode()&os.ModeSocket != 0 {
			h.sockets = append(h.sockets, name)
		}
	}
	ret := h.ret
	h.mu.Unlock()
	if ret != nil {
		return ret()
	}
	<-ctx.Done()
	return ctx.Err()
}

func (h *hookRecord) invalidated(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.invalidations = append(h.invalidations, err)
}

func (h *hookRecord) seen() (calls int, a *hookport.Attempt, sockets []string, invalidations []error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.calls, h.attempt, append([]string(nil), h.sockets...), append([]error(nil), h.invalidations...)
}

// hookRig is a canary rig whose holders have a test hook build, the fake
// reader and the recording serve. Its digest is found already; the reader and
// the record are fresh ones, not those of the probing start.
func hookRig(t *testing.T) (*canaryRig, *hookRecord, *holderPeers, string) {
	t.Helper()
	c := newCanaryRig(t)
	c.stopGrace = 200 * time.Millisecond
	probe := &hookRecord{runtime: c.runtime}
	c.hookBuild, c.hookPeers, c.hookServe = testHookBuild(), &holderPeers{group: sampleHolderGroup}, probe.serve
	digest := c.digest()
	h, peers := &hookRecord{runtime: c.runtime}, &holderPeers{group: sampleHolderGroup}
	c.hookPeers, c.hookServe, c.hookInvalidated = peers, h.serve, h.invalidated
	return c, h, peers, digest
}

func (c *canaryRig) hookFolder() string { return filepath.Join(c.runtime, hookFolderName) }

// startServing starts the holder and waits until it is ready and its hook port
// is being served.
func (c *canaryRig) startServing(h *hookRecord, digest string) *hookport.Attempt {
	c.t.Helper()
	c.start(c.spec(digest).build())
	c.waitReady()
	poll(c.t, func() string { return "the hook port's serve" }, func() bool { n, _, _, _ := h.seen(); return n > 0 })
	_, a, _, _ := h.seen()
	return a
}

// gone fails when the path still exists.
func gone(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s is still there (%v)", path, err)
	}
}

func folderEntries(t *testing.T, dir string) []string {
	t.Helper()
	list, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range list {
		names = append(names, e.Name())
	}
	return names
}

// onlyOnceInvalidated checks that exactly one invalidation did its work, with
// no error.
func onlyOnceInvalidated(t *testing.T, h *hookRecord) {
	t.Helper()
	_, _, _, inv := h.seen()
	if len(inv) != 1 || inv[0] != nil {
		t.Errorf("the hook port was invalidated %d times: %v", len(inv), inv)
	}
}

// staleHookSocket leaves a socket entry named port in dir with no listener.
func staleHookSocket(t *testing.T, dir string) uint64 {
	t.Helper()
	d, err := unix.Open(dir, unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(d)
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	if err := unix.Bind(fd, &unix.SockaddrUnix{Name: fmt.Sprintf("/proc/self/fd/%d/port", d)}); err != nil {
		t.Fatal(err)
	}
	// The entry is held open until the test ends: a file system may give
	// the number of a removed inode to the next one made, and the caller
	// tells the replacement from the stale socket by that number.
	held, err := unix.Open(filepath.Join(dir, "port"), unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unix.Close(held) })
	var st unix.Stat_t
	if err := unix.Fstat(held, &st); err != nil {
		t.Fatal(err)
	}
	return st.Ino
}

func agentRunning(t *testing.T, c *canaryRig) {
	t.Helper()
	c.mu.Lock()
	pids := append([]int(nil), c.pids...)
	c.mu.Unlock()
	if len(pids) != 1 {
		t.Fatalf("%d agents", len(pids))
	}
	if err := syscall.Kill(pids[0], 0); err != nil {
		t.Errorf("the agent is not running: %v", err)
	}
}

func TestCanaryHookPort(t *testing.T) {
	t.Run("NoHookBuildNoPort", func(t *testing.T) {
		c := newCanaryRig(t)
		h := &hookRecord{runtime: c.runtime}
		// The rig's deps as production leaves them: no build. The serve and
		// the invalidation seams only watch.
		c.hookServe, c.hookInvalidated = h.serve, h.invalidated
		digest := c.digest()
		c.start(c.spec(digest).build())
		c.waitReady()
		want := "CheckHost ToolVersions CheckOwnClone PrepareMountPoints CheckMountPoints DeriveResolv MakeBound WriteResolv " +
			"ResolveSources OpenReport NewCanary WriteSpec CheckMountPoints ResolveSources CheckBindSources ReadLine Trailing " +
			"Channel.Close Bound.Close"
		if got := strings.Join(c.sys.callList(), " "); got != want {
			t.Errorf("the system was called\n%s\nwant\n%s", got, want)
		}
		seen := c.sys.inputs()
		if len(seen) != 1 {
			t.Fatalf("%d starts", len(seen))
		}
		wantPaths := []string{filepath.Join(c.runtime, serve.AttachSocket), filepath.Join(c.runtime, serve.ControlSocket)}
		if !slices.Equal(seen[0].HolderPaths, wantPaths) {
			t.Errorf("HolderPaths %q, want %q", seen[0].HolderPaths, wantPaths)
		}
		gone(t, c.hookFolder())
		c.stopAndWait()
		if n, _, _, inv := h.seen(); n != 0 || len(inv) != 0 {
			t.Errorf("hookServe called %d times, %d invalidations", n, len(inv))
		}
		gone(t, c.hookFolder())
		if log := string(c.logBytes()); strings.Contains(log, `"state":"hook-port`) {
			t.Errorf("the event log has a hook port event: %s", log)
		}
		if strings.Contains(c.errbuf.String(), "hook port") {
			t.Errorf("stderr speaks of a hook port: %s", c.errbuf.String())
		}
	})

	t.Run("PortInTheHoldersRuntimeFolder", func(t *testing.T) {
		c, h, _, digest := hookRig(t)
		a := c.startServing(h, digest)
		if a == nil || a.Folder() != c.hookFolder() {
			t.Fatalf("the served port is not the holder's port in its runtime folder: %v", a)
		}
		var st unix.Stat_t
		if err := unix.Lstat(c.hookFolder(), &st); err != nil {
			t.Fatal(err)
		}
		if st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Mode&07777 != 0o700 || int(st.Uid) != os.Geteuid() {
			t.Errorf("the hook folder: mode %o owner %d", st.Mode, st.Uid)
		}
		if got := folderEntries(t, c.hookFolder()); !slices.Equal(got, []string{"port"}) {
			t.Errorf("the hook folder holds %v", got)
		}
		if fi, err := os.Lstat(filepath.Join(c.hookFolder(), "port")); err != nil || fi.Mode() != os.ModeSocket|0o600 {
			t.Errorf("port: %v %v", fi, err)
		}
		c.stopAndWait()
	})

	t.Run("FolderIsAHolderPath", func(t *testing.T) {
		c, h, _, digest := hookRig(t)
		c.startServing(h, digest)
		seen := c.sys.inputs()
		if len(seen) != 1 || !slices.Contains(seen[0].HolderPaths, c.hookFolder()) {
			t.Errorf("the hook folder is not among the holder paths: %+v", seen)
		}
		c.stopAndWait()
	})

	t.Run("GroupIsTheHoldersOwn", func(t *testing.T) {
		c, h, peers, digest := hookRig(t)
		a := c.startServing(h, digest)
		if a.Group() != sampleHolderGroup {
			t.Errorf("the port's group is %q, want the holder's own %q", a.Group(), sampleHolderGroup)
		}
		self := strconv.Itoa(os.Getpid())
		reads := peers.read()
		if len(reads) == 0 {
			t.Fatal("the holder's own group was not read")
		}
		for _, r := range reads {
			if r != self+"/"+self {
				t.Errorf("a task other than the holder's leader was read: %s", r)
			}
		}
		c.stopAndWait()
	})

	t.Run("GroupNotAServiceRefused", func(t *testing.T) {
		c, h, _, digest := hookRig(t)
		c.hookPeers = &holderPeers{group: "/sample.slice"}
		if code := c.runNow(c.spec(digest).build()); code != exitSandbox {
			t.Fatalf("exit %d; stderr: %s", code, c.errbuf.String())
		}
		if !strings.Contains(c.errbuf.String(), "at the step hook-port") {
			t.Errorf("stderr: %s", c.errbuf.String())
		}
		if n := len(c.launches()); n != 0 {
			t.Errorf("%d launches", n)
		}
		c.noAgentNoClaim()
		gone(t, c.hookFolder())
		if n, _, _, _ := h.seen(); n != 0 {
			t.Errorf("hookServe called %d times", n)
		}
	})

	t.Run("RequestForAnotherLaunchRefused", func(t *testing.T) {
		c := newCanaryRig(t)
		peers := &holderPeers{group: sampleHolderGroup}
		opener := func() *canaryHookPorts {
			return &canaryHookPorts{in: c.in, runtimeDir: c.runtime, build: testHookBuild(), peers: peers}
		}
		good := sandboxstart.HookPortRequest{
			Project: c.in.Project, LayoutRole: c.in.LayoutRole, RuntimeRoot: c.in.RuntimeRoot, StateRoot: c.in.StateRoot,
			UID: uint32(os.Geteuid()), GID: uint32(os.Getegid()),
		}
		for name, change := range map[string]func(*sandboxstart.HookPortRequest){
			"project":      func(r *sandboxstart.HookPortRequest) { r.Project = "throwaway-two" },
			"layout role":  func(r *sandboxstart.HookPortRequest) { r.LayoutRole = "throwaway-two-lead" },
			"runtime root": func(r *sandboxstart.HookPortRequest) { r.RuntimeRoot = c.base + "/other-run" },
			"state root":   func(r *sandboxstart.HookPortRequest) { r.StateRoot = c.base + "/other-state" },
			"uid":          func(r *sandboxstart.HookPortRequest) { r.UID++ },
			"gid":          func(r *sandboxstart.HookPortRequest) { r.GID++ },
		} {
			t.Run(name, func(t *testing.T) {
				req := good
				change(&req)
				if p, err := opener().Open(context.Background(), req); err == nil {
					p.Invalidate()
					t.Fatal("a request for another launch was accepted")
				}
				gone(t, c.hookFolder())
			})
		}
		// The request of this launch is accepted, so the refusals were for
		// what they changed.
		p, err := opener().Open(context.Background(), good)
		if err != nil {
			t.Fatal(err)
		}
		if p.Folder() != c.hookFolder() {
			t.Errorf("folder %q", p.Folder())
		}
		if err := p.Invalidate(); err != nil {
			t.Fatal(err)
		}
		gone(t, c.hookFolder())
	})

	t.Run("SecondOpenRefused", func(t *testing.T) {
		c := newCanaryRig(t)
		peers := &holderPeers{group: sampleHolderGroup}
		h := &hookRecord{}
		op := &canaryHookPorts{in: c.in, runtimeDir: c.runtime, build: testHookBuild(), peers: peers, invalidated: h.invalidated}
		req := sandboxstart.HookPortRequest{
			Project: c.in.Project, LayoutRole: c.in.LayoutRole, RuntimeRoot: c.in.RuntimeRoot, StateRoot: c.in.StateRoot,
			UID: uint32(os.Geteuid()), GID: uint32(os.Getegid()),
		}
		first, err := op.Open(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		if p, err := op.Open(context.Background(), req); err == nil {
			p.Invalidate()
			t.Fatal("a second Open was accepted")
		}
		// The first port is left alone: its socket is there and still listens.
		if got := folderEntries(t, c.hookFolder()); !slices.Equal(got, []string{"port"}) {
			t.Fatalf("the hook folder holds %v", got)
		}
		d, err := unix.Open(c.hookFolder(), unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_RDONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		conn, err := net.DialTimeout("unix", fmt.Sprintf("/proc/self/fd/%d/port", d), time.Second)
		unix.Close(d)
		if err != nil {
			t.Fatal("the first port no longer listens:", err)
		}
		conn.Close()
		if _, _, _, inv := h.seen(); len(inv) != 0 {
			t.Fatal("the first port was invalidated")
		}
		if err := first.Invalidate(); err != nil {
			t.Fatal(err)
		}
		gone(t, c.hookFolder())
	})

	t.Run("LeftoverFolderReplaced", func(t *testing.T) {
		c, h, _, digest := hookRig(t)
		if err := os.Mkdir(c.hookFolder(), 0o700); err != nil {
			t.Fatal(err)
		}
		stale := staleHookSocket(t, c.hookFolder())
		c.startServing(h, digest)
		if got := folderEntries(t, c.hookFolder()); !slices.Equal(got, []string{"port"}) {
			t.Fatalf("the hook folder holds %v", got)
		}
		var st unix.Stat_t
		if err := unix.Lstat(filepath.Join(c.hookFolder(), "port"), &st); err != nil || st.Ino == stale {
			t.Errorf("the stale socket was not replaced (%v)", err)
		}
		c.stopAndWait()
		gone(t, c.hookFolder())
	})

	t.Run("ForeignLeftoverRefused", func(t *testing.T) {
		c, h, _, digest := hookRig(t)
		if err := os.Mkdir(c.hookFolder(), 0o700); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(c.hookFolder(), "x")
		if err := os.WriteFile(file, []byte("mine"), 0o600); err != nil {
			t.Fatal(err)
		}
		if code := c.runNow(c.spec(digest).build()); code != exitSandbox {
			t.Fatalf("exit %d; stderr: %s", code, c.errbuf.String())
		}
		if !strings.Contains(c.errbuf.String(), "at the step hook-port") {
			t.Errorf("stderr: %s", c.errbuf.String())
		}
		if b, err := os.ReadFile(file); err != nil || string(b) != "mine" {
			t.Errorf("the leftover file was touched: %q %v", b, err)
		}
		if n := len(c.launches()); n != 0 {
			t.Errorf("%d launches", n)
		}
		c.noAgentNoClaim()
		if n, _, _, _ := h.seen(); n != 0 {
			t.Errorf("hookServe called %d times", n)
		}
	})

	t.Run("FilterAfterListeners", func(t *testing.T) {
		c, h, _, digest := hookRig(t)
		c.startServing(h, digest)
		_, _, sockets, _ := h.seen()
		if !slices.Equal(sockets, []string{serve.AttachSocket, serve.ControlSocket}) {
			t.Errorf("hookServe found %v in the runtime folder, want both listeners", sockets)
		}
		c.stopAndWait()
		if n, _, _, _ := h.seen(); n != 1 {
			t.Errorf("hookServe called %d times", n)
		}
	})

	t.Run("FilterUnavailablePortOff", func(t *testing.T) {
		c, h, _, digest := hookRig(t)
		h.ret = func() error { return fmt.Errorf("%w: sample refusal", errHookFilter) }
		c.startServing(h, digest)
		poll(t, func() string { return "the hook port's off line" }, func() bool {
			return strings.Contains(c.errbuf.String(), "the hook port is off")
		})
		if n := strings.Count(c.errbuf.String(), "hook port"); n != 1 {
			t.Errorf("%d lines speak of the hook port: %s", n, c.errbuf.String())
		}
		log := string(c.logBytes())
		if strings.Count(log, `"state":"hook-port-off"`) != 1 || !strings.Contains(log, `"reason":"filter-unavailable"`) || strings.Contains(log, "hook-port-ended") {
			t.Errorf("the event log: %s", log)
		}
		gone(t, c.hookFolder())
		onlyOnceInvalidated(t, h)
		agentRunning(t, c)
		c.stopAndWait()
		onlyOnceInvalidated(t, h)
	})

	t.Run("ServeEndLogged", func(t *testing.T) {
		c, h, _, digest := hookRig(t)
		h.ret = func() error { return fmt.Errorf("accept: %w", unix.EMFILE) }
		c.startServing(h, digest)
		poll(t, func() string { return "the hook port's end line" }, func() bool {
			return strings.Contains(c.errbuf.String(), "observations after it are lost")
		})
		if n := strings.Count(c.errbuf.String(), "hook port"); n != 1 {
			t.Errorf("%d lines speak of the hook port: %s", n, c.errbuf.String())
		}
		log := string(c.logBytes())
		if strings.Count(log, `"state":"hook-port-ended"`) != 1 || !strings.Contains(log, `"reason":"serve-ended"`) || strings.Contains(log, "hook-port-off") {
			t.Errorf("the event log: %s", log)
		}
		gone(t, c.hookFolder())
		onlyOnceInvalidated(t, h)
		agentRunning(t, c)
		c.stopAndWait()
		onlyOnceInvalidated(t, h)
	})

	t.Run("InvalidatedOnLaterRefusal", func(t *testing.T) {
		c, h, _, digest := hookRig(t)
		c.sys.fail["CheckBindSources"] = errors.New("sample failure")
		if code := c.runNow(c.spec(digest).build()); code != exitSandbox {
			t.Fatalf("exit %d; stderr: %s", code, c.errbuf.String())
		}
		if !strings.Contains(c.errbuf.String(), "at the step check-bind-sources") {
			t.Errorf("stderr: %s", c.errbuf.String())
		}
		onlyOnceInvalidated(t, h)
		gone(t, c.hookFolder())
		if n := len(c.launches()); n != 0 {
			t.Errorf("%d launches", n)
		}
		c.noAgentNoClaim()
		if n, _, _, _ := h.seen(); n != 0 {
			t.Errorf("hookServe called %d times", n)
		}
	})

	t.Run("InvalidatedOnceAtEnd", func(t *testing.T) {
		c, h, _, digest := hookRig(t)
		c.startServing(h, digest)
		if _, _, _, inv := h.seen(); len(inv) != 0 {
			t.Fatal("the port was invalidated while it served")
		}
		c.stopAndWait()
		onlyOnceInvalidated(t, h)
		gone(t, c.hookFolder())
	})
}
