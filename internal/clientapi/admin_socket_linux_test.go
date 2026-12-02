package clientapi

import (
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// The tests of the root admin socket's descriptor and path (N4 1.4, N6 4.2
// S8, N2 4.2). They open no file socket the code under test made: the system is
// fakeSockSys or fakeDeskSys, and the one real socket pair reads the kernel's
// answer for a socket descriptor's mode. Every top-level name here but the
// entry starts with adminSock.

const (
	adminSockDir  = "/run/ataniq-test/0123456789abcdef"
	adminSockPath = adminSockDir + "/admin.sock"
)

// adminSockSys is a system in which every check of the admin socket passes:
// the descriptor is named ataniq-admin, root's, a listening Unix stream socket
// bound to adminSockPath, and the path is root:root 0600 in a root:root 0755
// folder under root's folders.
func adminSockSys(t *testing.T) *fakeSockSys {
	t.Helper()
	s := cleanSockSys(t)
	s.env["LISTEN_FDNAMES"] = adminFDName
	s.name = adminSockPath
	s.nodes = map[string]statInfo{
		"/":                {Mode: unix.S_IFDIR | 0o755},
		"/run":             {Mode: unix.S_IFDIR | 0o755},
		"/run/ataniq-test": {Mode: unix.S_IFDIR | 0o755},
		adminSockDir:       {Mode: unix.S_IFDIR | 0o755},
		adminSockPath:      {Mode: unix.S_IFSOCK | 0o600},
	}
	s.listener = newFakeListener()
	return s
}

// adminSockRefused runs listenAdminSocket on sys and wants a refusal that made
// no listener and left the descriptor open.
func adminSockRefused(t *testing.T, sys *fakeSockSys) {
	t.Helper()
	if l, err := listenAdminSocket(sys, adminSockPath); err == nil || l != nil {
		t.Fatalf("listenAdminSocket = %v, %v, want a refusal", l, err)
	}
	if sys.newFiles != 0 || sys.listeners != 0 {
		t.Fatalf("the descriptor was taken (%d) or a listener made (%d)", sys.newFiles, sys.listeners)
	}
	if _, err := sys.file.Stat(); err != nil {
		t.Fatalf("the descriptor was closed: %v", err)
	}
}

// testN4AdminSocket runs the subtests of the admin socket under TestN4.
func testN4AdminSocket(t *testing.T) {
	t.Run("AdminRefusesOwnSocket", adminSockRefusesOwn)
	t.Run("AdminInheritedDescriptorOnly", adminSockInheritedOnly)
	t.Run("AdminSocketShapeChecked", adminSockShape)
	t.Run("AdminPathRootOnly", adminSockPathRootOnly)
}

func adminSockRefusesOwn(t *testing.T) {
	t.Run("the clean case is taken", func(t *testing.T) {
		sys := adminSockSys(t)
		if l, err := listenAdminSocket(sys, adminSockPath); err != nil || l != sys.listener {
			t.Fatalf("listenAdminSocket = %v, %v", l, err)
		}
	})
	t.Run("a socket not made by root", func(t *testing.T) {
		for _, uid := range []uint32{4300, 1000, 1} {
			sys := adminSockSys(t)
			sys.fdStat.UID = uid
			adminSockRefused(t, sys)
		}
	})
	t.Run("no ataniq-admin among the names", func(t *testing.T) {
		for _, names := range []string{deskFDName, "ataniq-adminx", "Ataniq-Admin", "admin"} {
			sys := adminSockSys(t)
			sys.env["LISTEN_FDNAMES"] = names
			adminSockRefused(t, sys)
		}
	})
	// The kernel reports a socket descriptor's own mode, which is not the
	// path's: the check reads the owner of the inode and never the mode.
	t.Run("a socket descriptor's mode is recorded and never judged", func(t *testing.T) {
		fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer unix.Close(fds[0])
		defer unix.Close(fds[1])
		st, err := realSys{}.FstatFD(fds[0])
		if err != nil {
			t.Fatal(err)
		}
		if !st.isType(unix.S_IFSOCK) {
			t.Fatalf("a socket pair's fstat type is %o", st.Mode&unix.S_IFMT)
		}
		t.Logf("the kernel reports mode %04o for a socket descriptor", st.perm())
		for _, perm := range []uint32{st.perm(), 0o777, 0o600, 0} {
			sys := adminSockSys(t)
			sys.fdStat.Mode = unix.S_IFSOCK | perm
			if _, err := listenAdminSocket(sys, adminSockPath); err != nil {
				t.Fatalf("descriptor mode %04o was judged: %v", perm, err)
			}
		}
	})
}

func adminSockInheritedOnly(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  map[string]string
	}{
		{"another LISTEN_PID", map[string]string{"LISTEN_PID": "4322"}},
		{"the name twice", map[string]string{"LISTEN_FDS": "2", "LISTEN_FDNAMES": adminFDName + ":" + adminFDName}},
		{"one name too few", map[string]string{"LISTEN_FDS": "2"}},
		{"one name too many", map[string]string{"LISTEN_FDNAMES": adminFDName + ":" + deskFDName}},
		{"LISTEN_FDS with a leading zero", map[string]string{"LISTEN_FDS": "01"}},
		{"LISTEN_FDS with a plus", map[string]string{"LISTEN_FDS": "+1"}},
		{"LISTEN_FDS 0", map[string]string{"LISTEN_FDS": "0"}},
		{"LISTEN_FDS empty", map[string]string{"LISTEN_FDS": ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sys := adminSockSys(t)
			for k, v := range tc.set {
				sys.env[k] = v
			}
			adminSockRefused(t, sys)
		})
	}
	t.Run("the right one is taken from a duplicate and the original closed", func(t *testing.T) {
		sys := adminSockSys(t)
		sys.env["LISTEN_FDS"] = "2"
		sys.env["LISTEN_FDNAMES"] = deskFDName + ":" + adminFDName
		sys.fdNum = 4
		before := map[string]string{}
		for k, v := range sys.env {
			before[k] = v
		}
		l, err := listenAdminSocket(sys, adminSockPath)
		if err != nil || l != sys.listener {
			t.Fatalf("listenAdminSocket = %v, %v", l, err)
		}
		if sys.newFiles != 1 || sys.listeners != 1 {
			t.Fatalf("NewFile %d times, FileListener %d times", sys.newFiles, sys.listeners)
		}
		if err := sys.file.Close(); !errors.Is(err, os.ErrClosed) {
			t.Fatalf("the original was not closed: %v", err)
		}
		for k, v := range before {
			if sys.env[k] != v {
				t.Fatalf("%s changed: the activation variables must stay for the caller", k)
			}
		}
		// The checks read descriptor 4, the admin socket's: with 3 they fail.
		sys = adminSockSys(t)
		sys.env["LISTEN_FDS"] = "2"
		sys.env["LISTEN_FDNAMES"] = deskFDName + ":" + adminFDName
		sys.fdNum = 3
		adminSockRefused(t, sys)
	})
	t.Run("the admin files bind, listen, create and remove nothing", func(t *testing.T) {
		src, err := os.ReadFile("admin_socket_linux.go")
		if err != nil {
			t.Fatal(err)
		}
		for _, banned := range []string{
			"net.Listen(", "net.ListenConfig", "ListenUnix(", "unix.Bind(", "syscall.Bind(", "unix.Listen(", "syscall.Listen(",
			"os.Remove(", "os.RemoveAll(", "unix.Unlink(", "unix.Unlinkat(", "os.Chmod(", "unix.Chmod(", "unix.Fchmod(",
			"os.Chown(", "unix.Chown(", "unix.Fchown(", "os.Mkdir(", "os.MkdirAll(", "unix.Mknod(", "os.Rename(", "SetUnlinkOnClose(true)",
		} {
			if strings.Contains(string(src), banned) {
				t.Errorf("admin_socket_linux.go names %s", banned)
			}
		}
	})
}

func adminSockShape(t *testing.T) {
	for _, tc := range []struct {
		name string
		mut  func(*fakeSockSys)
	}{
		{"not a socket", func(s *fakeSockSys) { s.fdStat.Mode = unix.S_IFREG | 0o600 }},
		{"not AF_UNIX", func(s *fakeSockSys) { s.sockInts[unix.SO_DOMAIN] = unix.AF_INET }},
		{"not a stream", func(s *fakeSockSys) { s.sockInts[unix.SO_TYPE] = unix.SOCK_DGRAM }},
		{"a seqpacket", func(s *fakeSockSys) { s.sockInts[unix.SO_TYPE] = unix.SOCK_SEQPACKET }},
		{"not listening", func(s *fakeSockSys) { s.sockInts[unix.SO_ACCEPTCONN] = 0 }},
		{"an abstract address", func(s *fakeSockSys) { s.name = "@" + adminSockPath }},
		{"an empty address", func(s *fakeSockSys) { s.name = "" }},
		{"another path", func(s *fakeSockSys) { s.name = adminSockDir + "/desk.sock" }},
		{"another instance", func(s *fakeSockSys) { s.name = "/run/ataniq-test/fedcba9876543210/admin.sock" }},
		{"getsockname fails", func(s *fakeSockSys) { s.nameErr = unix.EBADF }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sys := adminSockSys(t)
			tc.mut(sys)
			adminSockRefused(t, sys)
		})
	}
	t.Run("an expected path that is not clean, absolute and short", func(t *testing.T) {
		long := "/run/ataniq-test/" + strings.Repeat("d", 100) + "/admin.sock"
		for _, p := range []string{"", "admin.sock", adminSockDir + "/../x/admin.sock", adminSockPath + "/", "/", long} {
			sys := adminSockSys(t)
			sys.name = p
			if l, err := listenAdminSocket(sys, p); err == nil || l != nil {
				t.Fatalf("path %q accepted", p)
			}
			if err := checkAdminSocketPath(sys, p); err == nil {
				t.Fatalf("CheckAdminSocketPath accepted %q", p)
			}
		}
	})
}

func adminSockPathRootOnly(t *testing.T) {
	sock := func(mode uint32, uid, gid uint32) statInfo {
		return statInfo{Mode: unix.S_IFSOCK | mode, UID: uid, GID: gid}
	}
	dir := func(mode uint32, uid, gid uint32) statInfo {
		return statInfo{Mode: unix.S_IFDIR | mode, UID: uid, GID: gid}
	}
	cases := []struct {
		name string
		mut  func(*fakeSockSys)
	}{
		{"the path a link", func(s *fakeSockSys) { s.nodes[adminSockPath] = statInfo{Mode: unix.S_IFLNK | 0o777} }},
		{"the path a regular file", func(s *fakeSockSys) { s.nodes[adminSockPath] = statInfo{Mode: unix.S_IFREG | 0o600} }},
		{"the path missing", func(s *fakeSockSys) { delete(s.nodes, adminSockPath) }},
		{"the socket's owner not 0", func(s *fakeSockSys) { s.nodes[adminSockPath] = sock(0o600, 4300, 0) }},
		{"the socket's group not 0", func(s *fakeSockSys) { s.nodes[adminSockPath] = sock(0o600, 0, 4300) }},
		{"the socket 0660", func(s *fakeSockSys) { s.nodes[adminSockPath] = sock(0o660, 0, 0) }},
		{"the socket 0666", func(s *fakeSockSys) { s.nodes[adminSockPath] = sock(0o666, 0, 0) }},
		{"the socket 0700", func(s *fakeSockSys) { s.nodes[adminSockPath] = sock(0o700, 0, 0) }},
		{"the socket 0400", func(s *fakeSockSys) { s.nodes[adminSockPath] = sock(0o400, 0, 0) }},
		{"the socket set-uid", func(s *fakeSockSys) { s.nodes[adminSockPath] = sock(unix.S_ISUID|0o600, 0, 0) }},
		{"the folder group-writable", func(s *fakeSockSys) { s.nodes[adminSockDir] = dir(0o775, 0, 0) }},
		{"the folder writable by others", func(s *fakeSockSys) { s.nodes[adminSockDir] = dir(0o757, 0, 0) }},
		{"the folder not root's", func(s *fakeSockSys) { s.nodes[adminSockDir] = dir(0o755, 4300, 0) }},
		{"the folder in another group", func(s *fakeSockSys) { s.nodes[adminSockDir] = dir(0o755, 0, 4300) }},
		{"the folder a link", func(s *fakeSockSys) { s.nodes[adminSockDir] = statInfo{Mode: unix.S_IFLNK | 0o777} }},
		{"the folder missing", func(s *fakeSockSys) { delete(s.nodes, adminSockDir) }},
		{"an ancestor writable by group", func(s *fakeSockSys) { s.nodes["/run/ataniq-test"] = dir(0o775, 0, 0) }},
		{"an ancestor writable by others", func(s *fakeSockSys) { s.nodes["/run"] = dir(0o777, 0, 0) }},
		{"an ancestor not root's", func(s *fakeSockSys) { s.nodes["/run/ataniq-test"] = dir(0o755, 4300, 0) }},
		{"an ancestor a link", func(s *fakeSockSys) { s.nodes["/run"] = statInfo{Mode: unix.S_IFLNK | 0o777} }},
		{"the root writable", func(s *fakeSockSys) { s.nodes["/"] = dir(0o777, 0, 0) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sys := adminSockSys(t)
			tc.mut(sys)
			adminSockRefused(t, sys)
			if err := checkAdminSocketPath(sys, adminSockPath); err == nil {
				t.Fatal("the path rule accepted it")
			}
		})
	}
	t.Run("root:root 0600 in a root 0755 folder is accepted", func(t *testing.T) {
		for _, folder := range []uint32{0o755, 0o700, 0o750} {
			sys := adminSockSys(t)
			sys.nodes[adminSockDir] = dir(folder, 0, 0)
			if err := checkAdminSocketPath(sys, adminSockPath); err != nil {
				t.Fatalf("folder %04o: %v", folder, err)
			}
			if _, err := listenAdminSocket(sys, adminSockPath); err != nil {
				t.Fatalf("folder %04o: %v", folder, err)
			}
		}
	})

	// On the real file system: fakeDeskSys reports every file and folder as
	// root's in group 0 and every folder 0755, and keeps the type and a file's
	// own mode, so the rule sees a real socket, link and file; the real system
	// sees the test's own UID, which is not root.
	t.Run("CheckAdminSocketPath gives the same verdicts", func(t *testing.T) {
		// A short folder of its own, so that the socket's address fits.
		tmp, err := os.MkdirTemp("", "as")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(tmp) })
		base, err := filepath.EvalSymlinks(tmp)
		if err != nil {
			t.Fatal(err)
		}
		folder := filepath.Join(base, "inst")
		if err := os.Mkdir(folder, 0o755); err != nil {
			t.Fatal(err)
		}
		good := filepath.Join(folder, "admin.sock")
		// The test makes the socket the way the system manager would.
		l, err := net.ListenUnix("unix", &net.UnixAddr{Name: good, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		l.SetUnlinkOnClose(false)
		t.Cleanup(func() { l.Close() })
		if err := os.Chmod(good, 0o600); err != nil {
			t.Fatal(err)
		}
		wide := filepath.Join(folder, "wide.sock")
		lw, err := net.ListenUnix("unix", &net.UnixAddr{Name: wide, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		lw.SetUnlinkOnClose(false)
		t.Cleanup(func() { lw.Close() })
		if err := os.Chmod(wide, 0o666); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(folder, "link.sock")
		if err := os.Symlink(good, link); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(folder, "file.sock")
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		fake := newFakeDeskSys(0)
		if err := checkAdminSocketPath(fake, good); err != nil {
			t.Fatalf("the rule refused a root-made socket: %v", err)
		}
		if os.Geteuid() != 0 {
			if err := CheckAdminSocketPath(good); err == nil {
				t.Fatal("the real check accepted a socket the test's own user owns")
			}
		}
		// No socket at the path is told apart from a refused one: root's
		// client says the daemon serves no admin socket.
		if err := CheckAdminSocketPath(filepath.Join(folder, "missing.sock")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("a missing path: %v, want fs.ErrNotExist", err)
		}
		if err := CheckAdminSocketPath(wide); errors.Is(err, fs.ErrNotExist) {
			t.Errorf("a refused path reads as a missing one: %v", err)
		}
		for _, p := range []string{wide, link, file, filepath.Join(folder, "missing.sock"), folder} {
			if err := checkAdminSocketPath(fake, p); err == nil {
				t.Errorf("the rule accepted %s", filepath.Base(p))
			}
			if err := CheckAdminSocketPath(p); err == nil {
				t.Errorf("CheckAdminSocketPath accepted %s", filepath.Base(p))
			}
		}
	})
}
