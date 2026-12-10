package hookport

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"ataniq/internal/peeradmit"
	"golang.org/x/sys/unix"
)

// defaultLauncherUID is read before any case replaces launcherUID.
var defaultLauncherUID = launcherUID

const (
	managedHex      = "0123456789abcdef0123456789abcdef"
	managedOtherHex = "fedcba9876543210fedcba9876543210"
	managedSlice    = "/ataniq-0123456789abcdef.slice"
)

func managedUnit(hex string) string {
	return managedSlice + "/ataniq-m2-" + hex + "-workload.service"
}

func managedFixture() Managed {
	return Managed{UID: uint32(os.Geteuid()) + 5, GID: uint32(os.Getegid()), Unit: managedUnit(managedHex)}
}

// managedPeers returns a peer that is the workload in its unit, on the leader
// and on the worker thread.
func managedPeers(t *testing.T, m Managed) *fakePeers {
	p := peers(t)
	p.uid = m.UID
	p.group = "0::" + m.Unit + "\n"
	p.workerGroup = p.group
	return p
}

func managedPort(t *testing.T, m Managed, peer *fakePeers) *Port {
	t.Helper()
	cfg := fixture(t).cfg
	cfg.Group, cfg.Managed, cfg.Peers = "", &m, peer
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

type managedCase struct {
	name string
	set  func(p *fakePeers, m Managed)
	uid  bool // refused at the credentials step
}

func (tc managedCase) peer(t *testing.T, m Managed) *fakePeers {
	p := managedPeers(t, m)
	tc.set(p, m)
	return p
}

func record(group string) string { return "0::" + group + "\n" }

// The refusals the managed rule shares with its start socket.
var managedRefusals = []managedCase{
	{name: "sibling workload", set: func(p *fakePeers, m Managed) {
		p.group = record(managedUnit(managedOtherHex))
		p.workerGroup = p.group
	}},
	{name: "holder uid", uid: true, set: func(p *fakePeers, m Managed) { p.uid = uint32(os.Geteuid()) }},
	{name: "daemon uid", uid: true, set: func(p *fakePeers, m Managed) { p.uid = m.UID + 1 }},
	{name: "root uid", uid: true, set: func(p *fakePeers, m Managed) { p.uid = 0 }},
	{name: "unrelated cgroup", set: func(p *fakePeers, m Managed) {
		p.group = record("/other")
		p.workerGroup = p.group
	}},
	{name: "holder unit of the stem", set: func(p *fakePeers, m Managed) {
		p.group = record(managedSlice + "/ataniq-m2-" + managedHex + "-holder.service")
		p.workerGroup = p.group
	}},
	{name: "subgroup on the leader", set: func(p *fakePeers, m Managed) { p.group = record(m.Unit + "/x") }},
	{name: "subgroup on a worker", set: func(p *fakePeers, m Managed) { p.workerGroup = record(m.Unit + "/x") }},
	{name: "slice of the unit", set: func(p *fakePeers, m Managed) {
		p.group = record(managedSlice)
		p.workerGroup = p.group
	}},
	{name: "worker outside", set: func(p *fakePeers, m Managed) { p.workerGroup = record("/other") }},
	{name: "zombie leader", set: func(p *fakePeers, m Managed) { p.stat = "123 (peer) Z 1" }},
}

func managedNamed(names ...string) []managedCase {
	var out []managedCase
	for _, tc := range managedRefusals {
		if slices.Contains(names, tc.name) {
			out = append(out, tc)
		}
	}
	return out
}

func managedRefused(t *testing.T, tc managedCase) {
	t.Helper()
	m := managedFixture()
	peer := tc.peer(t, m)
	p := managedPort(t, m, peer)
	c := mem(request(t, "end", "", false))
	runOne(p, c)
	if peer.open || !c.closed || c.reads != 0 || c.writes != 0 || p.Snapshot().Counters.Peer != 1 {
		t.Fatalf("%s: %v reads %d writes %d", tc.name, peer.trace, c.reads, c.writes)
	}
	if tc.uid && !slices.Equal(peer.trace, []string{"cred"}) {
		t.Fatalf("%s: a uid refusal read more: %v", tc.name, peer.trace)
	}
}

func TestManagedHookPeer(t *testing.T) {
	m := managedFixture()
	admitted := []string{"cred", "open", "info", "stat", "group/123", "status", "threads", "group/124", "alive", "close"}

	t.Run("WorkloadOfThisLaunchAdmitted", func(t *testing.T) {
		peer := managedPeers(t, m)
		p := managedPort(t, m, peer)
		c := mem(request(t, "end", "", false))
		runOne(p, c)
		if !slices.Equal(peer.trace, admitted) || c.writes != 1 || peer.open || !c.closed || p.Snapshot().Counters.Peer != 0 {
			t.Fatal(peer.trace, c.writes)
		}
	})
	for name, names := range map[string][]string{
		"SiblingWorkloadSameUIDRefused": {"sibling workload"},
		"HolderUIDRefused":              {"holder uid"},
		"DaemonUIDRefused":              {"daemon uid"},
		"RootUIDRefused":                {"root uid"},
		"WrongCgroupRefused":            {"unrelated cgroup", "holder unit of the stem"},
		"SubgroupOfWorkloadRefused":     {"subgroup on the leader", "subgroup on a worker"},
		"SliceOfWorkloadRefused":        {"slice of the unit"},
		"WorkerThreadOutsideRefused":    {"worker outside"},
		"ZombieLeaderRefused":           {"zombie leader"},
	} {
		t.Run(name, func(t *testing.T) {
			cases := managedNamed(names...)
			if len(cases) != len(names) {
				t.Fatal("missing case", names)
			}
			for _, tc := range cases {
				managedRefused(t, tc)
			}
		})
	}
	t.Run("RefusalReadsNothing", func(t *testing.T) {
		for _, tc := range managedRefusals {
			managedRefused(t, tc)
		}
	})
	t.Run("StartSockSameCheck", func(t *testing.T) {
		for _, tc := range append([]managedCase{{name: "admitted", set: func(*fakePeers, Managed) {}}}, managedRefusals...) {
			peer := tc.peer(t, m)
			c := mem(request(t, "end", "", false))
			err := AdmitManaged(c, peer, m)
			port := managedPort(t, m, tc.peer(t, m))
			pc := mem(request(t, "end", "", false))
			runOne(port, pc)
			if (err == nil) != (pc.writes == 1) || (err != nil) != (port.Snapshot().Counters.Peer == 1) {
				t.Fatalf("%s: AdmitManaged %v, port writes %d", tc.name, err, pc.writes)
			}
			if err != nil && !errors.Is(err, peeradmit.ErrRefused) {
				t.Fatalf("%s: %v", tc.name, err)
			}
			if peer.open || c.reads != 0 || c.writes != 0 || c.closed {
				t.Fatalf("%s: pidfd open %t, reads %d, writes %d, closed %t", tc.name, peer.open, c.reads, c.writes, c.closed)
			}
			if err == nil && !slices.Equal(peer.trace, admitted) || tc.uid && !slices.Equal(peer.trace, []string{"cred"}) {
				t.Fatalf("%s: %v", tc.name, peer.trace)
			}
		}
		bad := managedPeers(t, m)
		if err := AdmitManaged(nil, bad, Managed{UID: m.UID, GID: m.GID, Unit: "/"}); err == nil || len(bad.trace) != 0 {
			t.Fatal("AdmitManaged read evidence for an invalid workload", err, bad.trace)
		}
		if err := AdmitManaged(nil, nil, m); !errors.Is(err, peeradmit.ErrRefused) {
			t.Fatal("a nil reader must select the kernel, which refuses a missing socket", err)
		}
	})

	t.Run("ConfigExclusive", func(t *testing.T) {
		cfg := fixture(t).cfg
		cfg.Managed = &m
		if _, err := New(cfg); err == nil {
			t.Fatal("both Group and Managed accepted")
		}
		cfg.Group, cfg.Managed = "", nil
		if _, err := New(cfg); err == nil {
			t.Fatal("neither Group nor Managed accepted")
		}
		cfg.Managed = &m
		p, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		m.Unit = "/changed" // the port holds its own copy
		if p.cfg.Managed.Unit != managedUnit(managedHex) {
			t.Fatal("the port aliases the caller's Managed")
		}
		m = managedFixture()
	})
	t.Run("ConfigRefusesHolderAsWorkload", func(t *testing.T) {
		bad := m
		bad.UID = uint32(os.Geteuid())
		refuseManaged(t, bad)
	})
	t.Run("ConfigRefusesRootWorkload", func(t *testing.T) {
		bad := m
		bad.UID = 0
		refuseManaged(t, bad)
		bad = m
		bad.GID = 0
		refuseManaged(t, bad)
	})
	t.Run("ConfigRefusesBadUnit", func(t *testing.T) {
		good := managedUnit(managedHex)
		for name, unit := range map[string]string{
			"relative":        strings.TrimPrefix(good, "/"),
			"unclean":         managedSlice + "//ataniq-m2-" + managedHex + "-workload.service",
			"trailing slash":  good + "/",
			"root":            "/",
			"empty":           "",
			"holder leaf":     managedSlice + "/ataniq-m2-" + managedHex + "-holder.service",
			"upper hex":       managedUnit(strings.ToUpper(managedHex)),
			"31 hex":          managedUnit(managedHex[:31]),
			"33 hex":          managedUnit(managedHex + "0"),
			"legacy name":     managedSlice + "/ataniq-lead-x.service",
			"trailing .d":     good + ".d",
			"trailing byte":   good + "x",
			"at sign":         managedSlice + "/ataniq-m2-" + managedHex + "-workload@x.service",
			"parent root":     "/ataniq-m2-" + managedHex + "-workload.service",
			"parent no slice": "/ataniq/ataniq-m2-" + managedHex + "-workload.service",
			"bare slice name": "/.slice/ataniq-m2-" + managedHex + "-workload.service",
			"NUL":             good + "\x00",
			"newline":         good + "\n",
		} {
			bad := m
			bad.Unit = unit
			t.Run(name, func(t *testing.T) { refuseManaged(t, bad) })
		}
		if m.Stem() != "ataniq-m2-"+managedHex || (Managed{Unit: "/x"}).Stem() != "" {
			t.Fatal("stem", m.Stem())
		}
	})

	t.Run("ScratchRuleUnchanged", func(t *testing.T) {
		p := peers(t) // the holder's own uid
		for _, group := range []string{"/unit", "/unit/agent"} {
			p.group, p.workerGroup = record(group), record(group)
			if err := admit(nil, p, "/unit"); err != nil {
				t.Fatal(group, err)
			}
		}
		p = peers(t)
		p.uid = m.UID
		if err := admit(nil, p, "/unit"); !errors.Is(err, peeradmit.ErrRefused) {
			t.Fatal("the workload uid passed the scratch rule", err)
		}
		p = managedPeers(t, m)
		if err := admit(nil, p, m.Unit); !errors.Is(err, peeradmit.ErrRefused) {
			t.Fatal("the workload uid passed the scratch rule in its own unit", err)
		}
		private := t.TempDir()
		if err := os.Chmod(private, 0700); err != nil {
			t.Fatal(err)
		}
		l, err := Listen(private)
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		if st, err := os.Lstat(filepath.Join(private, "port")); err != nil || st.Mode() != os.ModeSocket|0600 {
			t.Fatal(st, err)
		}
		for _, mode := range []os.FileMode{0750, 0750 | os.ModeSetgid} {
			dir := t.TempDir()
			setFolderMode(t, dir, mode)
			if l, err := Listen(dir); err == nil {
				l.Close()
				t.Fatalf("Listen accepted a %v folder", mode)
			}
		}
	})
	managedListenCases(t, m)
}

// folderMode converts the numeric mode of a folder, setgid bit included.
func folderMode(mode uint32) os.FileMode {
	fm := os.FileMode(mode & 0o777)
	if mode&0o2000 != 0 {
		fm |= os.ModeSetgid
	}
	return fm
}

// setFolderMode sets a mode and fails when the file system does not keep it.
func setFolderMode(t *testing.T, dir string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(dir, mode); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(dir)
	if err != nil || st.Mode() != os.ModeDir|mode {
		t.Fatalf("cannot make a %v folder here: %v %v", mode, st, err)
	}
}

func refuseManaged(t *testing.T, m Managed) {
	t.Helper()
	if err := m.Validate(); err == nil {
		t.Fatalf("Validate accepted %+v", m)
	}
	cfg := fixture(t).cfg
	cfg.Group, cfg.Managed = "", &m
	if _, err := New(cfg); err == nil {
		t.Fatalf("New accepted %+v", m)
	}
	peer := managedPeers(t, m)
	if err := AdmitManaged(nil, peer, m); err == nil || len(peer.trace) != 0 {
		t.Fatalf("AdmitManaged accepted %+v: %v", m, peer.trace)
	}
}

// launcherIsMe makes the test's own uid the launcher, for one case.
func launcherIsMe(t *testing.T) {
	t.Helper()
	was := launcherUID
	launcherUID = os.Geteuid()
	t.Cleanup(func() { launcherUID = was })
}

// hookFolder makes a parent of mode 0755 and in it the folder named after the
// fixed stem with mode 02750 and the workload's group.
func hookFolder(t *testing.T, m Managed) (parent, folder string) {
	t.Helper()
	parent = filepath.Join(t.TempDir(), "hook")
	if err := os.Mkdir(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	setFolderMode(t, parent, 0o755)
	return parent, hookSubfolder(t, parent, m.Stem(), m.GID, 0o2750)
}

func hookSubfolder(t *testing.T, parent, name string, gid uint32, mode uint32) string {
	t.Helper()
	folder := filepath.Join(parent, name)
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(folder, -1, int(gid)); err != nil {
		t.Fatal(err)
	}
	setFolderMode(t, folder, folderMode(mode))
	return folder
}

func entries(t *testing.T, dir string) []string {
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

// dial connects to a socket of the folder through the folder's descriptor,
// since the temporary folder's full path can exceed the socket path limit.
func dial(t *testing.T, folder, name string) net.Conn {
	t.Helper()
	d, err := os.Open(folder)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	c, err := net.DialTimeout("unix", fmt.Sprintf("/proc/self/fd/%d/%s", d.Fd(), name), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func managedListenCases(t *testing.T, m Managed) {
	refuses := func(t *testing.T, folder, name string, m Managed) {
		t.Helper()
		if l, err := ListenManaged(folder, name, m); err == nil {
			l.Close()
			t.Fatalf("ListenManaged accepted %q in %q", name, folder)
		}
	}
	t.Run("LauncherFolderAccepted", func(t *testing.T) {
		launcherIsMe(t)
		_, folder := hookFolder(t, m)
		l, err := ListenManaged(folder, HookSocket, m)
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		c := dial(t, folder, HookSocket)
		defer c.Close()
		l.(*net.UnixListener).SetDeadline(time.Now().Add(time.Second))
		a, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		a.Close()
	})
	t.Run("SocketModeAndGroup", func(t *testing.T) {
		launcherIsMe(t)
		_, folder := hookFolder(t, m)
		l, err := ListenManaged(folder, StartSocket, m)
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		var st unix.Stat_t
		if err := unix.Lstat(filepath.Join(folder, StartSocket), &st); err != nil {
			t.Fatal(err)
		}
		if st.Mode&(unix.S_IFMT|07777) != unix.S_IFSOCK|0660 || int(st.Uid) != os.Geteuid() || st.Gid != m.GID {
			t.Fatalf("mode %o owner %d group %d", st.Mode, st.Uid, st.Gid)
		}
	})
	t.Run("BothSocketsInOneFolder", func(t *testing.T) {
		launcherIsMe(t)
		_, folder := hookFolder(t, m)
		for _, name := range []string{HookSocket, StartSocket} {
			l, err := ListenManaged(folder, name, m)
			if err != nil {
				t.Fatal(name, err)
			}
			defer l.Close()
		}
		if got := entries(t, folder); !slices.Equal(got, []string{HookSocket, StartSocket}) {
			t.Fatal(got)
		}
	})
	t.Run("NameOutsideClosedSetRefused", func(t *testing.T) {
		launcherIsMe(t)
		parent, folder := hookFolder(t, m)
		for _, name := range []string{"port", "../hook.sock", "hook.sock/", "x", ""} {
			refuses(t, folder, name, m)
		}
		if got := entries(t, folder); len(got) != 0 {
			t.Fatal("an entry was made", got)
		}
		if got := entries(t, parent); !slices.Equal(got, []string{m.Stem()}) {
			t.Fatal("an entry was made in the parent", got)
		}
	})
	t.Run("FolderModeRefused", func(t *testing.T) {
		launcherIsMe(t)
		for _, mode := range []uint32{0o700, 0o750, 0o2770, 0o2755, 0o2700} {
			_, folder := hookFolder(t, m)
			setFolderMode(t, folder, folderMode(mode))
			refuses(t, folder, HookSocket, m)
			if got := entries(t, folder); len(got) != 0 {
				t.Fatalf("%o: an entry was made %v", mode, got)
			}
		}
	})
	t.Run("FolderGroupRefused", func(t *testing.T) {
		launcherIsMe(t)
		_, folder := hookFolder(t, m)
		other := m
		other.GID++
		refuses(t, folder, HookSocket, other)
	})
	t.Run("FolderSymlinkRefused", func(t *testing.T) {
		launcherIsMe(t)
		parent, folder := hookFolder(t, m)
		real := filepath.Join(parent, "real")
		if err := os.Rename(folder, real); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(real, folder); err != nil {
			t.Fatal(err)
		}
		refuses(t, folder, HookSocket, m)
		if got := entries(t, real); len(got) != 0 {
			t.Fatal("an entry was made through the link", got)
		}
	})
	t.Run("ParentWritableRefused", func(t *testing.T) {
		launcherIsMe(t)
		for _, mode := range []os.FileMode{0o775, 0o757} {
			parent, folder := hookFolder(t, m)
			setFolderMode(t, parent, mode)
			refuses(t, folder, HookSocket, m)
		}
	})
	t.Run("ParentNotLauncherOwnedRefused", func(t *testing.T) {
		launcherIsMe(t)
		launcherUID = os.Geteuid() + 1
		_, folder := hookFolder(t, m)
		refuses(t, folder, HookSocket, m)
	})
	t.Run("LauncherOwnerIsRoot", func(t *testing.T) {
		if defaultLauncherUID != 0 {
			t.Fatal("launcherUID is", defaultLauncherUID)
		}
		if os.Geteuid() != 0 {
			// The parent is the test's own, so root's check refuses it.
			if launcherUID != 0 {
				t.Fatal("a case left launcherUID replaced")
			}
			_, folder := hookFolder(t, m)
			refuses(t, folder, HookSocket, m)
		}
	})
	t.Run("StemMismatchRefused", func(t *testing.T) {
		launcherIsMe(t)
		parent, _ := hookFolder(t, m)
		other := hookSubfolder(t, parent, "ataniq-m2-"+managedOtherHex, m.GID, 0o2750)
		refuses(t, other, HookSocket, m)
		refuses(t, "relative/"+m.Stem(), HookSocket, m)
		refuses(t, filepath.Join(parent, m.Stem())+"/", HookSocket, m)
		if got := entries(t, other); len(got) != 0 {
			t.Fatal("an entry was made", got)
		}
	})
	t.Run("ForeignEntryRefused", func(t *testing.T) {
		launcherIsMe(t)
		_, folder := hookFolder(t, m)
		if err := os.WriteFile(filepath.Join(folder, "x"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		refuses(t, folder, HookSocket, m)
		if got := entries(t, folder); !slices.Equal(got, []string{"x"}) {
			t.Fatal(got)
		}
	})
	t.Run("ExistingEntryRefused", func(t *testing.T) {
		launcherIsMe(t)
		_, folder := hookFolder(t, m)
		file := filepath.Join(folder, HookSocket)
		if err := os.WriteFile(file, []byte("mine"), 0o600); err != nil {
			t.Fatal(err)
		}
		refuses(t, folder, HookSocket, m)
		if b, err := os.ReadFile(file); err != nil || !bytes.Equal(b, []byte("mine")) {
			t.Fatal("the file was touched", b, err)
		}
		_, folder = hookFolder(t, m)
		l, err := ListenManaged(folder, HookSocket, m)
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		refuses(t, folder, HookSocket, m)
		c := dial(t, folder, HookSocket) // the live socket is still the first one
		c.Close()
		if st, err := os.Lstat(filepath.Join(folder, HookSocket)); err != nil || st.Mode()&os.ModeSocket == 0 {
			t.Fatal(st, err)
		}
	})
}
