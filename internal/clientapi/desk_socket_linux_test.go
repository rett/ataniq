package clientapi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/peercred"
)

const (
	testSockDir  = "/run/ataniq-test/desk"
	testSockPath = testSockDir + "/desk.sock"
	testSockFD   = listenFDsStart
)

// fakeSockSys is a system with no file system and no real descriptor: the
// environment, the process ID, one descriptor's answers and the stat of a few
// paths are what the test sets. It records what the code made of it. Its nodes
// hold no entry for the socket's path, which the daemon cannot look up.
type fakeSockSys struct {
	realSys
	env      map[string]string
	pid      int
	euid     uint32
	fdNum    int
	fdStat   statInfo
	sockInts map[int]int
	name     string
	nameErr  error
	nodes    map[string]statInfo
	file     *os.File // what NewFile returns
	// files, when set, answers the open and the stat of the map file and the
	// lstat of every path that nodes does not name.
	files *fakeDeskSys

	greetMu  sync.Mutex
	greeted  []net.Conn // every connection SendGreeting was given
	greetErr error      // what SendGreeting returns

	lstats    []string // every path Lstat was asked for, in order
	newFiles  int
	listeners int
	listener  net.Listener // what FileListener returns
	listenErr error
}

// cleanSockSys is a system in which every check of the desk socket passes.
func cleanSockSys(t *testing.T) *fakeSockSys {
	t.Helper()
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	dir := func(mode uint32, gid uint32) statInfo { return statInfo{Mode: unix.S_IFDIR | mode, GID: gid} }
	return &fakeSockSys{
		env:      map[string]string{"LISTEN_PID": "4321", "LISTEN_FDS": "1", "LISTEN_FDNAMES": deskFDName},
		pid:      4321,
		euid:     4300,
		fdNum:    testSockFD,
		fdStat:   statInfo{Mode: unix.S_IFSOCK | 0o755, UID: 0}, // the descriptor's own mode does not matter
		sockInts: map[int]int{unix.SO_DOMAIN: unix.AF_UNIX, unix.SO_TYPE: unix.SOCK_STREAM, unix.SO_ACCEPTCONN: 1},
		name:     testSockPath,
		nodes: map[string]statInfo{
			"/":                        dir(0o755, 0),
			"/run":                     dir(0o755, 0),
			"/run/ataniq-test":         dir(0o755, 0),
			testSockDir:                dir(0o750, testDeskGID),
			"/run/ataniq-test/missing": dir(0o755, 0),
		},
		file: f,
	}
}

func (s *fakeSockSys) LookupEnv(k string) (string, bool) { v, ok := s.env[k]; return v, ok }
func (s *fakeSockSys) Getpid() int                       { return s.pid }
func (s *fakeSockSys) Geteuid() uint32                   { return s.euid }

func (s *fakeSockSys) FstatFD(fd int) (statInfo, error) {
	if fd != s.fdNum {
		return statInfo{}, unix.EBADF
	}
	return s.fdStat, nil
}

func (s *fakeSockSys) SockInt(fd, opt int) (int, error) {
	if fd != s.fdNum {
		return 0, unix.EBADF
	}
	return s.sockInts[opt], nil
}

func (s *fakeSockSys) SockName(fd int) (string, error) {
	if fd != s.fdNum {
		return "", unix.EBADF
	}
	return s.name, s.nameErr
}

func (s *fakeSockSys) StatFile(f *os.File) (statInfo, error) {
	if s.files != nil {
		return s.files.StatFile(f)
	}
	return s.realSys.StatFile(f)
}

func (s *fakeSockSys) Lstat(path string) (statInfo, error) {
	s.lstats = append(s.lstats, path)
	st, ok := s.nodes[path]
	if !ok && s.files != nil {
		return s.files.Lstat(path)
	}
	if !ok {
		return statInfo{}, &os.PathError{Op: "lstat", Path: path, Err: unix.ENOENT}
	}
	return st, nil
}

// SendGreeting records the connection: a net.Pipe has no credentials to send,
// and the real sending is tested over a real socket.
func (s *fakeSockSys) SendGreeting(c net.Conn, b []byte) error {
	s.greetMu.Lock()
	defer s.greetMu.Unlock()
	if string(b) != DeskGreeting {
		return errors.New("not the desk greeting")
	}
	s.greeted = append(s.greeted, c)
	return s.greetErr
}

// wasGreeted reports whether SendGreeting was given c.
func (s *fakeSockSys) wasGreeted(c net.Conn) bool {
	s.greetMu.Lock()
	defer s.greetMu.Unlock()
	for _, g := range s.greeted {
		if g == c {
			return true
		}
	}
	return false
}

func (s *fakeSockSys) NewFile(fd int, name string) *os.File {
	s.newFiles++
	return s.file
}

func (s *fakeSockSys) FileListener(f *os.File) (net.Listener, error) {
	s.listeners++
	return s.listener, s.listenErr
}

func testInheritedDescriptorOnly(t *testing.T) {
	t.Run("clean environment", func(t *testing.T) {
		sys := cleanSockSys(t)
		sys.listener = newFakeListener()
		l, err := takeDeskSocket(sys, deskFDName, testSockPath, testDeskGID)
		if err != nil || l != sys.listener {
			t.Fatalf("takeDeskSocket = %v, %v", l, err)
		}
		if sys.newFiles != 1 || sys.listeners != 1 {
			t.Fatalf("NewFile %d times, FileListener %d times", sys.newFiles, sys.listeners)
		}
		if err := sys.file.Close(); !errors.Is(err, os.ErrClosed) {
			t.Fatalf("the original file was not closed: %v", err)
		}
	})

	pid := strconv.Itoa(4321)
	cases := []struct {
		name  string
		set   map[string]string
		unset []string
	}{
		{name: "LISTEN_PID missing", unset: []string{"LISTEN_PID"}},
		{name: "LISTEN_PID another process", set: map[string]string{"LISTEN_PID": "4322"}},
		{name: "LISTEN_PID 0", set: map[string]string{"LISTEN_PID": "0"}},
		{name: "LISTEN_PID with a leading zero", set: map[string]string{"LISTEN_PID": "0" + pid}},
		{name: "LISTEN_PID with a plus", set: map[string]string{"LISTEN_PID": "+" + pid}},
		{name: "LISTEN_PID with a minus", set: map[string]string{"LISTEN_PID": "-" + pid}},
		{name: "LISTEN_PID with a space", set: map[string]string{"LISTEN_PID": pid + " "}},
		{name: "LISTEN_PID empty", set: map[string]string{"LISTEN_PID": ""}},
		{name: "LISTEN_FDS missing", unset: []string{"LISTEN_FDS"}},
		{name: "LISTEN_FDS 0", set: map[string]string{"LISTEN_FDS": "0"}},
		{name: "LISTEN_FDS 17", set: map[string]string{"LISTEN_FDS": "17", "LISTEN_FDNAMES": deskFDName + strings.Repeat(":x", 16)}},
		{name: "LISTEN_FDS with a leading zero", set: map[string]string{"LISTEN_FDS": "01"}},
		{name: "LISTEN_FDS with a plus", set: map[string]string{"LISTEN_FDS": "+1"}},
		{name: "LISTEN_FDS empty", set: map[string]string{"LISTEN_FDS": ""}},
		{name: "LISTEN_FDNAMES missing", unset: []string{"LISTEN_FDNAMES"}},
		{name: "one name too many", set: map[string]string{"LISTEN_FDNAMES": deskFDName + ":other"}},
		{name: "one name too few", set: map[string]string{"LISTEN_FDS": "2"}},
		{name: "an empty name counts", set: map[string]string{"LISTEN_FDNAMES": deskFDName + ":"}},
		{name: "name absent", set: map[string]string{"LISTEN_FDNAMES": "ataniq-admin"}},
		{name: "name twice", set: map[string]string{"LISTEN_FDS": "2", "LISTEN_FDNAMES": deskFDName + ":" + deskFDName}},
		{name: "name differs in case", set: map[string]string{"LISTEN_FDNAMES": "Ataniq-Desk"}},
		{name: "name with a suffix", set: map[string]string{"LISTEN_FDNAMES": deskFDName + "x"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sys := cleanSockSys(t)
			for k, v := range tc.set {
				sys.env[k] = v
			}
			for _, k := range tc.unset {
				delete(sys.env, k)
			}
			if fd, err := inheritedFD(sys, deskFDName); err == nil {
				t.Fatalf("inheritedFD = %d, want a refusal", fd)
			}
			if l, err := takeDeskSocket(sys, deskFDName, testSockPath, testDeskGID); err == nil || l != nil {
				t.Fatalf("takeDeskSocket = %v, %v, want a refusal", l, err)
			}
			if sys.newFiles != 0 || sys.listeners != 0 {
				t.Fatalf("a descriptor was taken (%d) or a listener made (%d)", sys.newFiles, sys.listeners)
			}
		})
	}

	t.Run("the descriptor is 3 and the name's index", func(t *testing.T) {
		for _, tc := range []struct {
			names string
			want  int
		}{
			{deskFDName, 3},
			{"ataniq-admin:" + deskFDName, 4},
			{"ataniq-admin:" + deskFDName + ":other", 4},
			{"a:b:c:" + deskFDName, 6},
		} {
			sys := cleanSockSys(t)
			sys.env["LISTEN_FDNAMES"] = tc.names
			sys.env["LISTEN_FDS"] = strconv.Itoa(strings.Count(tc.names, ":") + 1)
			fd, err := inheritedFD(sys, deskFDName)
			if err != nil || fd != tc.want {
				t.Fatalf("names %q: fd = %d, %v; want %d", tc.names, fd, err, tc.want)
			}
		}
		sys := cleanSockSys(t)
		sys.env["LISTEN_FDNAMES"] = "ataniq-admin:" + deskFDName + ":other"
		sys.env["LISTEN_FDS"] = "3"
		sys.fdNum = 4
		sys.listener = newFakeListener()
		if _, err := takeDeskSocket(sys, deskFDName, testSockPath, testDeskGID); err != nil {
			t.Fatalf("with the desk second of three: %v", err)
		}
		// The checks must have read descriptor 4, not 3.
		sys.fdNum = 3
		if _, err := takeDeskSocket(sys, deskFDName, testSockPath, testDeskGID); err == nil {
			t.Fatal("the checks read descriptor 3 although the desk is the second name")
		}
	})

	t.Run("the name is a parameter", func(t *testing.T) {
		sys := cleanSockSys(t)
		sys.env["LISTEN_FDNAMES"] = "ataniq-admin:" + deskFDName
		sys.env["LISTEN_FDS"] = "2"
		if fd, err := inheritedFD(sys, "ataniq-admin"); err != nil || fd != 3 {
			t.Fatalf("fd = %d, %v", fd, err)
		}
	})

	t.Run("the environment is left as it was", func(t *testing.T) {
		sys := cleanSockSys(t)
		before := map[string]string{}
		for k, v := range sys.env {
			before[k] = v
		}
		sys.listener = newFakeListener()
		if _, err := takeDeskSocket(sys, deskFDName, testSockPath, testDeskGID); err != nil {
			t.Fatal(err)
		}
		if len(sys.env) != len(before) {
			t.Fatalf("env = %v", sys.env)
		}
		for k, v := range before {
			if sys.env[k] != v {
				t.Fatalf("%s changed", k)
			}
		}
	})

	t.Run("the desk files bind, listen, create and remove nothing", func(t *testing.T) {
		files, err := filepath.Glob("desk*.go")
		if err != nil {
			t.Fatal(err)
		}
		var scanned int
		for _, name := range files {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			scanned++
			src, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			// A call is a name and a parenthesis, so that the type net.Listener
			// is not a hit.
			for _, banned := range []string{
				"net.Listen(", "net.ListenConfig", "ListenUnix(", "unix.Bind(", "syscall.Bind(", "unix.Listen(", "syscall.Listen(",
				"os.Remove(", "os.RemoveAll(", "unix.Unlink(", "unix.Unlinkat(", "os.Chmod(", "unix.Chmod(", "unix.Fchmod(",
				"os.Chown(", "unix.Chown(", "unix.Fchown(", "os.Mkdir(", "os.MkdirAll(", "unix.Mknod(", "os.Rename(", "SetUnlinkOnClose(true)",
			} {
				if strings.Contains(string(src), banned) {
					t.Errorf("%s names %s", name, banned)
				}
			}
		}
		if scanned < 3 {
			t.Fatalf("the scan reached %d desk files", scanned)
		}
	})
}

func testSocketModeAndGroupChecked(t *testing.T) {
	t.Run("clean case passes", func(t *testing.T) {
		sys := cleanSockSys(t)
		if err := checkDeskSocket(sys, testSockFD, testSockPath, testDeskGID); err != nil {
			t.Fatal(err)
		}
	})
	long := "/run/ataniq-test/" + strings.Repeat("d", 100) + "/desk.sock"
	cases := []struct {
		name string
		mut  func(s *fakeSockSys)
	}{
		{"not a socket", func(s *fakeSockSys) { s.fdStat.Mode = unix.S_IFREG | 0o644 }},
		{"a FIFO", func(s *fakeSockSys) { s.fdStat.Mode = unix.S_IFIFO | 0o644 }},
		{"socket not made by root", func(s *fakeSockSys) { s.fdStat.UID = 4300 }},
		{"domain is not AF_UNIX", func(s *fakeSockSys) { s.sockInts[unix.SO_DOMAIN] = unix.AF_INET }},
		{"type is not SOCK_STREAM", func(s *fakeSockSys) { s.sockInts[unix.SO_TYPE] = unix.SOCK_DGRAM }},
		{"type is SEQPACKET", func(s *fakeSockSys) { s.sockInts[unix.SO_TYPE] = unix.SOCK_SEQPACKET }},
		{"not listening", func(s *fakeSockSys) { s.sockInts[unix.SO_ACCEPTCONN] = 0 }},
		{"abstract address", func(s *fakeSockSys) { s.name = "@" + testSockPath }},
		{"unnamed address", func(s *fakeSockSys) { s.name = "" }},
		{"address that is not absolute", func(s *fakeSockSys) { s.name = "desk.sock" }},
		{"bound path differs", func(s *fakeSockSys) { s.name = testSockDir + "/other.sock" }},
		{"bound path differs by a slash", func(s *fakeSockSys) { s.name = testSockDir + "//desk.sock" }},
		{"address too long", func(s *fakeSockSys) { s.name = long }},
		{"getsockname fails", func(s *fakeSockSys) { s.nameErr = unix.EBADF }},
		{"folder owner not 0", func(s *fakeSockSys) {
			s.nodes[testSockDir] = statInfo{Mode: unix.S_IFDIR | 0o750, UID: 1000, GID: testDeskGID}
		}},
		{"folder group wrong", func(s *fakeSockSys) {
			s.nodes[testSockDir] = statInfo{Mode: unix.S_IFDIR | 0o750, GID: testDeskGID + 1}
		}},
		{"folder group 0", func(s *fakeSockSys) { s.nodes[testSockDir] = statInfo{Mode: unix.S_IFDIR | 0o750, GID: 0} }},
		{"folder mode 0770", func(s *fakeSockSys) { s.nodes[testSockDir] = statInfo{Mode: unix.S_IFDIR | 0o770, GID: testDeskGID} }},
		{"folder mode 0755", func(s *fakeSockSys) { s.nodes[testSockDir] = statInfo{Mode: unix.S_IFDIR | 0o755, GID: testDeskGID} }},
		{"folder mode 0700", func(s *fakeSockSys) { s.nodes[testSockDir] = statInfo{Mode: unix.S_IFDIR | 0o700, GID: testDeskGID} }},
		{"folder mode 2750", func(s *fakeSockSys) {
			s.nodes[testSockDir] = statInfo{Mode: unix.S_IFDIR | unix.S_ISGID | 0o750, GID: testDeskGID}
		}},
		{"folder a symlink", func(s *fakeSockSys) { s.nodes[testSockDir] = statInfo{Mode: unix.S_IFLNK | 0o750, GID: testDeskGID} }},
		{"folder a file", func(s *fakeSockSys) { s.nodes[testSockDir] = statInfo{Mode: unix.S_IFREG | 0o750, GID: testDeskGID} }},
		{"folder missing", func(s *fakeSockSys) { delete(s.nodes, testSockDir) }},
		{"ancestor writable by group", func(s *fakeSockSys) { s.nodes["/run/ataniq-test"] = statInfo{Mode: unix.S_IFDIR | 0o775} }},
		{"ancestor writable by others", func(s *fakeSockSys) { s.nodes["/run"] = statInfo{Mode: unix.S_IFDIR | 0o757} }},
		{"root of the file system writable", func(s *fakeSockSys) { s.nodes["/"] = statInfo{Mode: unix.S_IFDIR | 0o777} }},
		{"ancestor not owned by root", func(s *fakeSockSys) { s.nodes["/run/ataniq-test"] = statInfo{Mode: unix.S_IFDIR | 0o755, UID: 1000} }},
		{"ancestor a symlink", func(s *fakeSockSys) { s.nodes["/run/ataniq-test"] = statInfo{Mode: unix.S_IFLNK | 0o755} }},
		{"ancestor missing", func(s *fakeSockSys) { delete(s.nodes, "/run") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sys := cleanSockSys(t)
			sys.listener = newFakeListener()
			tc.mut(sys)
			if l, err := takeDeskSocket(sys, deskFDName, testSockPath, testDeskGID); err == nil || l != nil {
				t.Fatalf("takeDeskSocket = %v, %v, want a refusal", l, err)
			}
			if sys.newFiles != 0 || sys.listeners != 0 {
				t.Fatalf("the descriptor was taken (%d) or a listener made (%d) before the checks ended", sys.newFiles, sys.listeners)
			}
		})
	}
	// The daemon is not in the desk group, so on a correctly made host it
	// cannot search the socket's folder: the path is never looked up, and
	// whatever a lookup would say does not matter.
	t.Run("the socket path is never looked up", func(t *testing.T) {
		for name, st := range map[string]*statInfo{
			"absent":       nil,
			"not a socket": {Mode: unix.S_IFREG | 0o666, UID: 1000},
		} {
			t.Run(name, func(t *testing.T) {
				sys := cleanSockSys(t)
				if st == nil {
					delete(sys.nodes, testSockPath)
				} else {
					sys.nodes[testSockPath] = *st
				}
				sys.listener = newFakeListener()
				if _, err := takeDeskSocket(sys, deskFDName, testSockPath, testDeskGID); err != nil {
					t.Fatalf("takeDeskSocket = %v", err)
				}
				for _, p := range sys.lstats {
					if p == testSockPath {
						t.Fatalf("the socket path was looked up: %q", sys.lstats)
					}
				}
				if len(sys.lstats) == 0 || sys.lstats[0] != testSockDir {
					t.Fatalf("lookups %q: the folder was not checked first", sys.lstats)
				}
			})
		}
	})
	t.Run("DeskGID 0", func(t *testing.T) {
		sys := cleanSockSys(t)
		sys.nodes[testSockDir] = statInfo{Mode: unix.S_IFDIR | 0o750, GID: 0}
		if _, err := takeDeskSocket(sys, deskFDName, testSockPath, 0); err == nil {
			t.Fatal("a desk group of 0 was accepted")
		}
		if sys.newFiles != 0 || sys.listeners != 0 {
			t.Fatal("a listener was made")
		}
	})
	t.Run("socket path that is not clean and absolute", func(t *testing.T) {
		for _, p := range []string{"", "desk.sock", "run/ataniq-test/desk/desk.sock", testSockDir + "/../desk/desk.sock", testSockPath + "/", "/"} {
			sys := cleanSockSys(t)
			sys.name = p
			if err := checkDeskSocket(sys, testSockFD, p, testDeskGID); err == nil {
				t.Fatalf("path %q accepted", p)
			}
		}
	})
	t.Run("a listener that cannot be made closes the file", func(t *testing.T) {
		sys := cleanSockSys(t)
		sys.listenErr = errors.New("no listener")
		if l, err := takeDeskSocket(sys, deskFDName, testSockPath, testDeskGID); err == nil || l != nil {
			t.Fatalf("takeDeskSocket = %v, %v", l, err)
		}
		if err := sys.file.Close(); !errors.Is(err, os.ErrClosed) {
			t.Fatalf("the file stayed open: %v", err)
		}
	})
}

func testNeverBindsOrUnlinks(t *testing.T) {
	dir := socketDir(t)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := SocketPath(dir)
	// The test makes the socket the way the system manager would: not the
	// code under test.
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	l.SetUnlinkOnClose(false)
	t.Cleanup(func() { l.Close(); os.Remove(path) })
	f, err := l.File() // a duplicate: the descriptor the system manager would pass
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })

	// The real file-listener half of the seam; the stat half reports what the
	// system manager's layout would show, root ownership included. The
	// descriptor's own answers are the real ones.
	mapPath := writeDeskMap(t, deskLineOwner)
	sys := &realFileSys{fakeDeskSys: newFakeDeskSys(testDeskGID), f: f, pid: os.Getpid()}
	sys.fixes[path] = modeFix(unix.S_IFSOCK | 0o660)
	sys.fixes[dir] = modeFix(unix.S_IFDIR | 0o750)
	sys.fixes[mapPath] = gidFix(testDaemonGID)
	gate := &fakeGate{}
	var logs closeLog
	d, err := listenDesk(sys, &n4Handler{}, ManagedOptions{Gate: gate, OnClose: logs.add}, DeskOptions{
		Authority: testAuthority, MapPath: mapPath, DaemonGID: testDaemonGID, SocketPath: path, DeskGID: testDeskGID,
		Peer: &peercred.Fake{Cred: peercred.Cred{UID: 1001}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := d.l.(*net.UnixListener); !ok {
		t.Fatalf("listener is a %T", d.l)
	}
	if err := f.Close(); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("the file handed to the seam was not closed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	served := make(chan error, 1)
	go func() { served <- d.Serve(ctx) }()
	c, err := net.DialTimeout("unix", path, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	// The first frame is the greeting, sent with the daemon's own
	// credentials: here this process's.
	greeting, sender, err := peercred.ReadCredentialed(c, len(DeskGreeting))
	if err != nil || string(greeting) != DeskGreeting {
		t.Fatalf("greeting = %q, %v", greeting, err)
	}
	if want := (peercred.Sender{PID: os.Getpid(), UID: uint32(os.Geteuid()), GID: uint32(os.Getegid())}); sender != want {
		t.Fatalf("the greeting's sender is %+v, want %+v", sender, want)
	}
	if _, err := c.Write([]byte(openControl + "\n")); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(c).ReadBytes('\n')
	var resp Response
	if err != nil || json.Unmarshal(line, &resp) != nil || !resp.OK {
		t.Fatalf("open response = %q, %v", line, err)
	}
	if got := gate.opened(); len(got) != 1 || got[0].p != (Principal{Issuer: testAuthority, ClientID: "desk:owner"}) {
		t.Fatalf("gate opens = %+v", got)
	}
	for i := 0; i < 2; i++ {
		d.Close()
	}
	select {
	case err := <-served:
		if err != nil {
			t.Fatalf("Serve = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after Close")
	}
	d.Close()
	if recs := logs.all(); len(recs) != 1 || recs[0].kind != KindControl {
		t.Fatalf("OnClose calls = %+v", recs)
	}
	if fi, err := os.Lstat(path); err != nil || fi.Mode().Type() != os.ModeSocket {
		t.Fatalf("the socket path is gone after Close: %v", err)
	}
}

// realFileSys answers the descriptor's questions from a real descriptor and
// the path questions from the root-ownership fake. It numbers the descriptor
// as the environment says (3), whatever its real number is.
type realFileSys struct {
	*fakeDeskSys
	f   *os.File
	pid int
}

func (s *realFileSys) LookupEnv(k string) (string, bool) {
	v, ok := map[string]string{"LISTEN_PID": strconv.Itoa(s.pid), "LISTEN_FDS": "1", "LISTEN_FDNAMES": deskFDName}[k]
	return v, ok
}
func (s *realFileSys) Getpid() int     { return s.pid }
func (s *realFileSys) Geteuid() uint32 { return 4300 }
func (s *realFileSys) realFD() int     { return int(s.f.Fd()) }

// FstatFD is the real descriptor's, reported as the system manager's socket:
// owned by root, as a socket the test makes cannot be.
func (s *realFileSys) FstatFD(fd int) (statInfo, error) {
	st, err := s.fakeDeskSys.realSys.FstatFD(s.realFD())
	st.UID = 0
	return st, err
}
func (s *realFileSys) SockInt(fd, opt int) (int, error) {
	return s.fakeDeskSys.realSys.SockInt(s.realFD(), opt)
}
func (s *realFileSys) SockName(fd int) (string, error) {
	return s.fakeDeskSys.realSys.SockName(s.realFD())
}
func (s *realFileSys) NewFile(fd int, name string) *os.File { return s.f }

// fakeListener is a listener whose Accept returns what the test queues.
type fakeListener struct {
	once   sync.Once
	conns  chan net.Conn
	closed chan struct{}
}

func newFakeListener() *fakeListener {
	return &fakeListener{conns: make(chan net.Conn, 16), closed: make(chan struct{})}
}

func (l *fakeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *fakeListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *fakeListener) Addr() net.Addr { return &net.UnixAddr{Name: testSockPath, Net: "unix"} }
