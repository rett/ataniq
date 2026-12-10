package ipc

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// fakeSys answers the socket checks from tables: the activation variables,
// one inherited descriptor's answers and the lstat of each path.
type fakeSys struct {
	env   map[string]string
	pid   int
	fd    statInfo
	ints  map[int]int
	name  string
	paths map[string]statInfo
	// listener is what Listener returns; taken records the descriptor.
	listener net.Listener
	taken    int
}

func (s *fakeSys) LookupEnv(k string) (string, bool) { v, ok := s.env[k]; return v, ok }
func (s *fakeSys) Getpid() int                       { return s.pid }
func (s *fakeSys) FstatFD(int) (statInfo, error)     { return s.fd, nil }
func (s *fakeSys) SockInt(_ int, opt int) (int, error) {
	return s.ints[opt], nil
}
func (s *fakeSys) SockName(int) (string, error) { return s.name, nil }
func (s *fakeSys) Lstat(p string) (statInfo, error) {
	st, ok := s.paths[p]
	if !ok {
		return statInfo{}, os.ErrNotExist
	}
	return st, nil
}
func (s *fakeSys) Listener(fd int, _ string) (net.Listener, error) {
	s.taken = fd
	return s.listener, nil
}

const (
	gateSocketPath     = "/run/ataniq-render/render.sock"
	operatorSocketPath = "/run/ataniq-render-operator/operator.sock"
	gateGID            = 990
)

func dirInfo(uid, gid, perm uint32) statInfo {
	return statInfo{Mode: unix.S_IFDIR | perm, UID: uid, GID: gid}
}

// activated is a host as the units make it: the gate socket second among
// two descriptors, its folder root's and the gate group's.
func activated(name, path string) *fakeSys {
	return &fakeSys{
		env: map[string]string{"LISTEN_PID": "4321", "LISTEN_FDS": "2", "LISTEN_FDNAMES": "other:" + name},
		pid: 4321,
		fd:  statInfo{Mode: unix.S_IFSOCK | 0o777, UID: 0},
		ints: map[int]int{unix.SO_DOMAIN: unix.AF_UNIX, unix.SO_TYPE: unix.SOCK_STREAM,
			unix.SO_ACCEPTCONN: 1},
		name: path,
		paths: map[string]statInfo{
			"/":                           dirInfo(0, 0, 0o755),
			"/run":                        dirInfo(0, 0, 0o755),
			"/run/ataniq-render":          dirInfo(0, gateGID, 0o750),
			"/run/ataniq-render-operator": dirInfo(0, 0, 0o755),
			operatorSocketPath:            {Mode: unix.S_IFSOCK | 0o600},
		},
		listener: &net.UnixListener{},
		taken:    -1,
	}
}

func TestInheritedGate(t *testing.T) {
	s := activated(GateFDName, gateSocketPath)
	if _, err := inheritedGate(s, gateSocketPath, gateGID); err != nil {
		t.Fatal(err)
	}
	if s.taken != 4 {
		t.Fatalf("took descriptor %d, want 4", s.taken)
	}
	s = activated(GateFDName, gateSocketPath)
	s.paths["/run/ataniq-render"] = dirInfo(0, gateGID, 0o2750)
	if _, err := inheritedGate(s, gateSocketPath, gateGID); err != nil {
		t.Fatalf("a setgid folder: %v", err)
	}
	cases := map[string]func(s *fakeSys){
		"no pid":           func(s *fakeSys) { delete(s.env, "LISTEN_PID") },
		"other pid":        func(s *fakeSys) { s.env["LISTEN_PID"] = "4322" },
		"pid leading zero": func(s *fakeSys) { s.env["LISTEN_PID"] = "04321" },
		"fds not a number": func(s *fakeSys) { s.env["LISTEN_FDS"] = "two" },
		"fds too many":     func(s *fakeSys) { s.env["LISTEN_FDS"] = "17" },
		"names short":      func(s *fakeSys) { s.env["LISTEN_FDNAMES"] = GateFDName },
		"name missing":     func(s *fakeSys) { s.env["LISTEN_FDNAMES"] = "a:b" },
		"name twice":       func(s *fakeSys) { s.env["LISTEN_FDNAMES"] = GateFDName + ":" + GateFDName },
		"not a socket":     func(s *fakeSys) { s.fd.Mode = unix.S_IFREG | 0o600 },
		"not root's":       func(s *fakeSys) { s.fd.UID = 1000 },
		"not unix":         func(s *fakeSys) { s.ints[unix.SO_DOMAIN] = unix.AF_INET },
		"not stream":       func(s *fakeSys) { s.ints[unix.SO_TYPE] = unix.SOCK_DGRAM },
		"not listening":    func(s *fakeSys) { s.ints[unix.SO_ACCEPTCONN] = 0 },
		"other path":       func(s *fakeSys) { s.name = "/run/ataniq-render/other.sock" },
		"abstract":         func(s *fakeSys) { s.name = "@" + gateSocketPath },
		"folder missing":   func(s *fakeSys) { delete(s.paths, "/run/ataniq-render") },
		"folder a link":    func(s *fakeSys) { s.paths["/run/ataniq-render"] = statInfo{Mode: unix.S_IFLNK | 0o777} },
		"folder not root":  func(s *fakeSys) { s.paths["/run/ataniq-render"] = dirInfo(5, gateGID, 0o750) },
		"folder group":     func(s *fakeSys) { s.paths["/run/ataniq-render"] = dirInfo(0, gateGID+1, 0o750) },
		"folder mode":      func(s *fakeSys) { s.paths["/run/ataniq-render"] = dirInfo(0, gateGID, 0o770) },
		"folder sticky":    func(s *fakeSys) { s.paths["/run/ataniq-render"] = dirInfo(0, gateGID, 0o1750) },
		"ancestor writes":  func(s *fakeSys) { s.paths["/run"] = dirInfo(0, 0, 0o775) },
		"ancestor owner":   func(s *fakeSys) { s.paths["/run"] = dirInfo(7, 0, 0o755) },
	}
	for name, change := range cases {
		s := activated(GateFDName, gateSocketPath)
		change(s)
		if _, err := inheritedGate(s, gateSocketPath, gateGID); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if s.taken != -1 {
			t.Errorf("%s: a listener was made", name)
		}
	}
	for _, p := range []string{"run/ataniq-render/render.sock", "/run/ataniq-render/../render.sock", "/" + strings.Repeat("a", 120)} {
		s := activated(GateFDName, p)
		if _, err := inheritedGate(s, p, gateGID); err == nil {
			t.Errorf("path %q accepted", p)
		}
	}
	s = activated(GateFDName, gateSocketPath)
	if _, err := inheritedGate(s, gateSocketPath, 0); err == nil || s.taken != -1 {
		t.Error("gate group 0 accepted")
	}
}

func TestInheritedOperator(t *testing.T) {
	s := activated(OperatorFDName, operatorSocketPath)
	if _, err := inheritedOperator(s, operatorSocketPath); err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(s *fakeSys){
		"gate's name":     func(s *fakeSys) { s.env["LISTEN_FDNAMES"] = "other:" + GateFDName },
		"path missing":    func(s *fakeSys) { delete(s.paths, operatorSocketPath) },
		"path a link":     func(s *fakeSys) { s.paths[operatorSocketPath] = statInfo{Mode: unix.S_IFLNK | 0o777} },
		"path group":      func(s *fakeSys) { s.paths[operatorSocketPath] = statInfo{Mode: unix.S_IFSOCK | 0o600, GID: 5} },
		"path owner":      func(s *fakeSys) { s.paths[operatorSocketPath] = statInfo{Mode: unix.S_IFSOCK | 0o600, UID: 5} },
		"path mode":       func(s *fakeSys) { s.paths[operatorSocketPath] = statInfo{Mode: unix.S_IFSOCK | 0o660} },
		"folder group":    func(s *fakeSys) { s.paths["/run/ataniq-render-operator"] = dirInfo(0, 5, 0o755) },
		"folder writable": func(s *fakeSys) { s.paths["/run/ataniq-render-operator"] = dirInfo(0, 0, 0o757) },
		"not root's":      func(s *fakeSys) { s.fd.UID = 1000 },
	}
	for name, change := range cases {
		s := activated(OperatorFDName, operatorSocketPath)
		change(s)
		if _, err := inheritedOperator(s, operatorSocketPath); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if s.taken != -1 {
			t.Errorf("%s: a listener was made", name)
		}
	}
}

// The real seam reads a real listening socket as the checks need it.
func TestRealSysReadsASocket(t *testing.T) {
	path := filepath.Join(socketDir(t), "s.sock")
	l, err := Listen(path, 0o660)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	f, err := l.(*net.UnixListener).File()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fd := int(f.Fd())
	var s realSys
	st, err := s.FstatFD(fd)
	if err != nil || !st.isType(unix.S_IFSOCK) || st.UID != uint32(os.Geteuid()) {
		t.Fatalf("fstat = %+v, %v", st, err)
	}
	for opt, want := range map[int]int{unix.SO_DOMAIN: unix.AF_UNIX, unix.SO_TYPE: unix.SOCK_STREAM, unix.SO_ACCEPTCONN: 1} {
		if got, err := s.SockInt(fd, opt); err != nil || got != want {
			t.Fatalf("option %d = %d, %v; want %d", opt, got, err, want)
		}
	}
	if name, err := s.SockName(fd); err != nil || name != path {
		t.Fatalf("name = %q, %v", name, err)
	}
	// The socket is this user's, not root's: the inherited check refuses it.
	if err := checkInheritedSocket(s, fd, path); err == nil {
		t.Fatal("a socket this process made passed as root's")
	}
	if st, err := s.Lstat(path); err != nil || st.perm() != 0o660 {
		t.Fatalf("lstat = %+v, %v", st, err)
	}
}

func TestListen(t *testing.T) {
	dir := socketDir(t)
	path := filepath.Join(dir, "s.sock")
	l, err := Listen(path, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(path)
	if err != nil || fi.Mode()&os.ModeSocket == 0 || fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket = %v, %v", fi, err)
	}
	if _, err := Listen(path, 0o600); err == nil {
		t.Fatal("an existing socket was replaced")
	}
	l.Close()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("after close: %v", err)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Listen(path, 0o600); err == nil {
		t.Fatal("an existing file was replaced")
	}
	if _, err := Listen(filepath.Join(dir, "m.sock"), 0o666); err == nil {
		t.Fatal("mode 0666 accepted")
	}
	if _, err := Listen("rel.sock", 0o600); err == nil {
		t.Fatal("a relative path accepted")
	}
	open := filepath.Join(dir, "open")
	if err := os.Mkdir(open, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := Listen(filepath.Join(open, "s.sock"), 0o600); err == nil {
		t.Fatal("a folder others can write accepted")
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Listen(filepath.Join(link, "s.sock"), 0o600); err == nil {
		t.Fatal("a folder reached through a link accepted")
	}
}

func TestCanonicalUint(t *testing.T) {
	for s, ok := range map[string]bool{"1": true, "16": true, "0": false, "17": false, "01": false, "+1": false, "": false,
		strconv.Itoa(1 << 40): false} {
		if _, got := canonicalUint(s, 1, 16); got != ok {
			t.Errorf("%q: %v, want %v", s, got, ok)
		}
	}
}
