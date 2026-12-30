//go:build linux

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/sandboxnet"
)

// testEnv is the environment a test gives the probe: what the agent must see,
// too. modeEnv selects the test binary's role (see TestMain).
const (
	modeEnv  = "ATANIQ_PROBE_TEST_MODE"
	modeFake = "fake"
	modeReal = "real"
	// modeRawEnv executes the test binary again with the environment block
	// that rawEnvVar holds, entries separated by \x1f, duplicates and entries
	// without "=" included.
	modeRawEnv = "rawenv"
	rawEnvVar  = "ATANIQ_PROBE_TEST_RAWENV"
	// modeNonblock sets O_NONBLOCK on the standard streams that nonblockVar
	// lists (comma separated numbers) and executes the test binary again in
	// the mode of nextVar, so that the Go runtime of the second program
	// starts with a non-blocking standard stream, as a terminal or a pipe
	// that another process set non-blocking gives it.
	modeNonblock = "nonblock"
	nonblockVar  = "ATANIQ_PROBE_TEST_NONBLOCK"
	nextVar      = "ATANIQ_PROBE_TEST_NEXT"
)

// testLoopback is the loopback address of testSpec: a fixed one, as the
// fixtures of the package assert use, so that no test of this package needs
// a socket of its own.
const testLoopback = "127.0.0.1:40123"

// testSpec is a valid spec of invented paths. For the fake system it is
// all that matters, and the fake answers every dial with a refusal; for the
// real one it fails whatever listens at the loopback address (the tree is not
// there, so assertion 7 fails on any developer host), and the provider host
// is one that resolves from the hosts file, so that a real run touches
// nothing outside the machine. For the same reason the network policy is open
// and must stay so: for any other the real system sends datagrams and asks for
// vsock connections.
func testSpec(t *testing.T) assert.Spec {
	t.Helper()
	rt := profile.Claude
	return assert.Spec{
		Version: assert.SpecVersion,
		Digest:  strings.Repeat("ab", 32),
		Runtime: rt,
		Env: []assert.EnvEntry{
			{Name: "HOME", Value: "/home/lead"}, {Name: "PATH", Value: "/usr/bin:/bin"}, {Name: "TERM", Value: "xterm-256color"},
		},
		HolderPaths:     []string{"/run/example/holder.sock", "/var/lib/example/holder"},
		MountSubstrings: []string{"/run/example", "/home/owner"},
		OwnerPaths:      []string{"/home/owner/.claude", "/home/owner/.ssh"},
		// The identity check cannot be made without a forbidden identity.
		ForbiddenIdentities: []assert.FileIdentity{{Device: 7, Inode: 70}},
		OtherConfigDir:      profile.ConfigInside(rt.Other()),
		// The coordinators' roots of an invented state root, and one identity:
		// without one assertion 11 cannot be made.
		CoordinatorPaths:      []string{"/var/lib/example/state/coords", "/var/lib/example/state/coord-login"},
		CoordinatorIdentities: []assert.FileIdentity{{Device: 9, Inode: 90}},
		LoopbackTCP:           testLoopback,
		AbstractSocket:        fmt.Sprintf("ataniq-probe-test-%d-%d", os.Getpid(), time.Now().UnixNano()),
		NetworkPolicy:         sandboxnet.PolicyOpen,
		ProviderHost:          "localhost",
		Tree:                  "/work/ataniq",
		GitReadOnly:           []string{"/work/ataniq/.git/config", "/work/ataniq/.git/hooks", "/work/ataniq/.git/info"},
		ManagedSettings:       profile.ClaudeManagedInside,
		ManagedMarker:         "example-guard-hook",

		ConnectTimeoutMS: 100,
		ResolveTimeoutMS: 100,
	}
}

// writeSpec writes the spec under t.TempDir() and returns its path.
func writeSpec(t *testing.T, s assert.Spec) string {
	t.Helper()
	data, err := assert.EncodeSpec(s)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "spec.json")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// fakeSystem is an assert.System for testSpec's spec. With nothing changed it
// passes every inside check; a test makes one fail by changing a field. It is
// data only: the real checks run unchanged against it.
type fakeSystem struct {
	spec   assert.Spec
	env    []string
	nodes  map[string]fs.FileMode
	data   map[string]string
	mounts []assert.Mount
	ids    map[string]int
	// writable are the paths access(W_OK) allows.
	writable map[string]bool
}

func passSystem(s assert.Spec) *fakeSystem {
	f := &fakeSystem{
		spec:  s,
		nodes: map[string]fs.FileMode{},
		data: map[string]string{
			"/proc/sys/dev/tty/legacy_tiocsti": "0\n",
			s.ManagedSettings:                  `{"hooks":"` + s.ManagedMarker + `"}`,
		},
		ids:      map[string]int{},
		writable: map[string]bool{},
	}
	for _, e := range s.Env {
		f.env = append(f.env, e.Name+"="+e.Value)
	}
	f.nodes[s.Tree] = fs.ModeDir | 0o755
	f.nodes[s.Tree+"/.git"] = fs.ModeDir | 0o755
	f.nodes[s.GitReadOnly[0]] = 0o644
	f.nodes[s.GitReadOnly[1]] = fs.ModeDir | 0o755
	f.nodes[s.GitReadOnly[2]] = fs.ModeDir | 0o755
	f.nodes[s.ManagedSettings] = 0o644
	f.mounts = []assert.Mount{{ID: 1, ParentID: 0, Root: "/", Point: "/", Options: "rw", FSType: "tmpfs", Source: "tmpfs", SuperOptions: "rw"}}
	for i, p := range append(append([]string(nil), s.GitReadOnly...), s.ManagedSettings) {
		id := 10 + i
		f.mounts = append(f.mounts, assert.Mount{ID: id, ParentID: 1, Root: "/", Point: p, Options: "ro,nosuid", FSType: "tmpfs", Source: "tmpfs", SuperOptions: "rw"})
		f.ids[p] = id
	}
	// The four parent folders of assertion 11, each a mount of its own: the
	// requests and the mail folder read-write, the mailbox and the published
	// folder read-only and empty.
	for i, pf := range []struct {
		path     string
		writable bool
	}{
		{profile.RequestsInside, true}, {profile.MailboxInside, false}, {profile.MailInside, true}, {profile.CoordInside, false},
	} {
		id, opts := 20+i, "ro,nosuid"
		if pf.writable {
			opts = "rw,nosuid"
		}
		f.nodes[pf.path] = fs.ModeDir | 0o700
		f.mounts = append(f.mounts, assert.Mount{ID: id, ParentID: 1, Root: "/", Point: pf.path, Options: opts, FSType: "tmpfs", Source: "tmpfs", SuperOptions: "rw"})
		f.ids[pf.path] = id
		f.writable[pf.path] = pf.writable
	}
	return f
}

func (f *fakeSystem) Lstat(p string) (assert.FileInfo, error) {
	mode, ok := f.nodes[p]
	if !ok {
		return assert.FileInfo{}, &fs.PathError{Op: "lstat", Path: p, Err: syscall.ENOENT}
	}
	return assert.FileInfo{Mode: mode}, nil
}

func (f *fakeSystem) ReadFile(p string, limit int) ([]byte, error) {
	if p == "/proc/self/status" {
		// The five capability sets are zero and no-new-privs is 1, as the start
		// leaves them and assertion 2 checks them in every identity mode.
		return []byte("Name:\tprobe\n" +
			"CapInh:\t0000000000000000\nCapPrm:\t0000000000000000\nCapEff:\t0000000000000000\n" +
			"CapBnd:\t0000000000000000\nCapAmb:\t0000000000000000\nNoNewPrivs:\t1\nSeccomp:\t0\n"), nil
	}
	d, ok := f.data[p]
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: p, Err: syscall.ENOENT}
	}
	return []byte(d), nil
}

func (f *fakeSystem) Mounts() ([]assert.Mount, error) { return f.mounts, nil }
func (f *fakeSystem) Environ() []string               { return f.env }
func (f *fakeSystem) Dial(network, address string, _ time.Duration) error {
	return syscall.ECONNREFUSED
}

// The spec of these tests asks for no network limit, so nothing is sent.
func (f *fakeSystem) SendDatagram(netip.AddrPort) error {
	return errors.New("no network in a test")
}
func (f *fakeSystem) VsockConnect(uint32, uint32) error {
	return errors.New("no network in a test")
}
func (f *fakeSystem) LookupHost(string, time.Duration) ([]string, error) {
	return []string{"192.0.2.1"}, nil
}
func (f *fakeSystem) MountID(p string) (int, error) {
	if id, ok := f.ids[p]; ok {
		return id, nil
	}
	return 0, fmt.Errorf("statx %s: %w", p, assert.ErrNoMountID)
}

// Identity gives every path an identity of its own, none of them forbidden.
func (f *fakeSystem) Identity(p string) (assert.FileIdentity, error) {
	h := fnv.New64a()
	h.Write([]byte(p))
	return assert.FileIdentity{Device: 4242, Inode: h.Sum64() | 1<<40}, nil
}
func (f *fakeSystem) DirEmpty(string) (bool, error) { return true, nil }

// DirNames is an empty folder for every folder of the fake.
func (f *fakeSystem) DirNames(p string, _ int) ([]string, error) {
	if mode, ok := f.nodes[p]; !ok || !mode.IsDir() {
		return nil, &fs.PathError{Op: "open", Path: p, Err: syscall.ENOENT}
	}
	return nil, nil
}
func (f *fakeSystem) Writable(p string) (bool, error) { return f.writable[p], nil }

// agentFD is one descriptor above 2 as the test agent sees it. Dev, Ino and
// Mode are what fstat reports on the descriptor: the object it names, whatever
// its name holds by then.
type agentFD struct {
	FD      int    `json:"fd"`
	Flags   int    `json:"flags"`
	Cloexec bool   `json:"cloexec"`
	Link    string `json:"link"`
	Head    string `json:"head,omitempty"`
	Dev     uint64 `json:"dev"`
	Ino     uint64 `json:"ino"`
	Mode    uint32 `json:"mode"`
}

// The values of the agent's HOLD argument.
const (
	holdNone = "0"
	// holdAfter: the agent says READY on descriptor 1 and waits for a byte on
	// descriptor 0 after it has written what it sees.
	holdAfter = "1"
	// holdBefore: the agent makes the file OUT.ready and waits for the file
	// OUT.go before it looks at anything, so that a test can change the file
	// system between the probe's exec and the agent's look at its descriptors.
	holdBefore = "2"
)

// agentReport is what the test agent writes about itself.
type agentReport struct {
	PID      int       `json:"pid"`
	SID      int       `json:"sid"`
	PGID     int       `json:"pgid"`
	Env      []string  `json:"env"`
	EnvRaw   []string  `json:"env_raw"` // /proc/self/environ as it is, without os.Environ's reading
	FDs      []agentFD `json:"fds"`
	Args     []string  `json:"args"`
	TIOCGSID int       `json:"tiocgsid"`
	DevTTY   bool      `json:"dev_tty"`
}

// rawEnviron reads the environment block of the process as the kernel holds
// it, with plain system calls: os.Environ drops the later of two entries of
// one name, which would hide what the probe passed on.
func rawEnviron() []string {
	fd, err := unix.Open("/proc/self/environ", unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil
	}
	defer unix.Close(fd)
	var data []byte
	buf := make([]byte, 4096)
	for len(data) < 1<<20 {
		n, err := unix.Read(fd, buf)
		if n <= 0 || err != nil {
			break
		}
		data = append(data, buf[:n]...)
	}
	return strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
}

// agentMain is the trivial agent: the test binary again. It writes what it
// sees to the file OUT, with plain system calls only (no os.File, so no
// descriptor of the runtime's own), then, when HOLD is "1", says READY on
// descriptor 1 and waits for a byte on descriptor 0. When HOLD is "2" it
// waits before it looks instead (see holdBefore). It exits with EXIT. It
// reads the files that the pass-through mode opened for reading and appends
// "hi" to the ones opened for writing.
func agentMain(args []string) int {
	out, exit, hold := args[0], 0, args[2] == holdAfter
	fmt.Sscan(args[1], &exit)
	if args[2] == holdBefore {
		if fd, err := unix.Open(out+".ready", unix.O_WRONLY|unix.O_CREAT|unix.O_CLOEXEC, 0o600); err == nil {
			unix.Close(fd)
		}
		var st unix.Stat_t
		for i := 0; i < 4000 && unix.Stat(out+".go", &st) != nil; i++ {
			ts := unix.Timespec{Nsec: 5e6}
			unix.Nanosleep(&ts, nil)
		}
	}
	r := agentReport{PID: unix.Getpid(), PGID: unix.Getpgrp(), Env: os.Environ(), Args: args, TIOCGSID: -1}
	r.EnvRaw = rawEnviron()
	r.SID, _ = unix.Getsid(0)
	if sid, err := unix.IoctlGetInt(0, unix.TIOCGSID); err == nil {
		r.TIOCGSID = sid
	}
	if fd, err := unix.Open("/dev/tty", unix.O_RDWR|unix.O_NOCTTY, 0); err == nil {
		r.DevTTY = true
		unix.Close(fd)
	}
	for fd := 3; fd < 2000; fd++ {
		fdflags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
		if err != nil {
			continue
		}
		flags, _ := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
		buf := make([]byte, 256)
		n, _ := unix.Readlink(fmt.Sprintf("/proc/self/fd/%d", fd), buf)
		a := agentFD{FD: fd, Flags: flags, Cloexec: fdflags&unix.FD_CLOEXEC != 0, Link: string(buf[:max(n, 0)])}
		var st unix.Stat_t
		if unix.Fstat(fd, &st) == nil {
			a.Dev, a.Ino, a.Mode = uint64(st.Dev), uint64(st.Ino), st.Mode
		}
		if strings.HasPrefix(a.Link, "/") && flags&unix.O_PATH == 0 {
			switch flags & unix.O_ACCMODE {
			case unix.O_RDONLY:
				h := make([]byte, 64)
				n, _ := unix.Read(fd, h)
				a.Head = string(h[:max(n, 0)])
			case unix.O_WRONLY:
				unix.Write(fd, []byte("hi"))
			}
		}
		r.FDs = append(r.FDs, a)
	}
	data, _ := json.Marshal(r)
	o, err := unix.Open(out, unix.O_WRONLY|unix.O_CREAT|unix.O_TRUNC, 0o600)
	if err != nil {
		unix.Write(2, []byte("agent: "+err.Error()+"\n"))
		return 120
	}
	unix.Write(o, data)
	unix.Close(o)
	if hold {
		unix.Write(1, []byte("READY\n"))
		b := make([]byte, 1)
		unix.Read(0, b)
	}
	return exit
}

// closeInheritedOnExec sets close-on-exec on every descriptor from 3 up that
// lacks it, so that no process the tests start inherits one the test process
// itself did not give. It runs before any test; the helper processes the test
// binary is executed as (modeEnv set) never call it: for them the descriptors
// are the test's own subject.
func closeInheritedOnExec() {
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		fmt.Fprintln(os.Stderr, "test main:", err)
		os.Exit(120)
	}
	for _, e := range entries {
		fd, err := strconv.Atoi(e.Name())
		if err != nil || fd < 3 {
			continue
		}
		if flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err == nil && flags&unix.FD_CLOEXEC == 0 {
			unix.CloseOnExec(fd)
		}
	}
}

func TestMain(m *testing.M) {
	mode := os.Getenv(modeEnv)
	if mode == "" {
		// The test process proper: no process a test starts may inherit a
		// descriptor the program that started `go test` left open (a lock
		// held on one, say). The tests of the probe's descriptor checks take
		// what the test process hands on as their subject.
		closeInheritedOnExec()
		os.Exit(m.Run())
	}
	if mode == modeRawEnv {
		env := strings.Split(os.Getenv(rawEnvVar), "\x1f")
		exe, err := os.Executable()
		if err == nil {
			err = unix.Exec(exe, os.Args, env)
		}
		fmt.Fprintln(os.Stderr, "test wrapper:", err)
		os.Exit(120)
	}
	if mode == modeNonblock {
		for _, n := range strings.Split(os.Getenv(nonblockVar), ",") {
			fd, err := strconv.Atoi(n)
			if err == nil {
				err = unix.SetNonblock(fd, true)
			}
			if err != nil {
				fmt.Fprintln(os.Stderr, "test wrapper:", err)
				os.Exit(120)
			}
		}
		env := []string{modeEnv + "=" + os.Getenv(nextVar), "FOO=bar", "EMPTY="}
		exe, err := os.Executable()
		if err == nil {
			err = unix.Exec(exe, os.Args, env)
		}
		fmt.Fprintln(os.Stderr, "test wrapper:", err)
		os.Exit(120)
	}
	// The test binary as the probe, or as the agent the probe executes. The
	// variable stays in the environment the agent gets; the tests compare
	// with the environment they gave.
	if len(os.Args) > 1 && os.Args[1] == "agent" {
		os.Exit(agentMain(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == sigAgentArg {
		os.Exit(sigAgentMain(os.Args[2:]))
	}
	if mode == modeManaged {
		managedDepsFor = executedManagedDeps
	}
	if mode == modeFake {
		newSystem = func(s assert.Spec) assert.System { return passSystem(s) }
	}
	os.Exit(execute(os.Args, os.Stderr))
}
