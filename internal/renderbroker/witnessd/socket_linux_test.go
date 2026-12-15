package witnessd

import (
	"errors"
	"net"
	"strings"
	"syscall"
	"testing"
)

const (
	testSocket   = "/run/ataniq-render-witness/witness.sock"
	testBrokerGr = 4321
)

// fakeSys reports an inherited socket made by the system manager, its
// folder and the folders above it.
type fakeSys struct {
	env    map[string]string
	pid    int
	sock   syscall.Stat_t
	ints   map[int]int
	name   string
	stats  map[string]syscall.Stat_t
	listen bool
}

func goodSys() *fakeSys {
	dir := func(uid, gid uint32, mode uint32) syscall.Stat_t {
		return syscall.Stat_t{Mode: syscall.S_IFDIR | mode, Uid: uid, Gid: gid}
	}
	return &fakeSys{
		env:  map[string]string{"LISTEN_PID": "77", "LISTEN_FDS": "2", "LISTEN_FDNAMES": "other:" + FDName},
		pid:  77,
		sock: syscall.Stat_t{Mode: syscall.S_IFSOCK | 0o777},
		ints: map[int]int{syscall.SO_DOMAIN: syscall.AF_UNIX, syscall.SO_TYPE: syscall.SOCK_STREAM, syscall.SO_ACCEPTCONN: 1},
		name: testSocket,
		stats: map[string]syscall.Stat_t{
			"/run/ataniq-render-witness": dir(0, testBrokerGr, 0o750),
			"/run":                       dir(0, 0, 0o755),
			"/":                          dir(0, 0, 0o755),
		},
	}
}

func (f *fakeSys) LookupEnv(k string) (string, bool) { v, ok := f.env[k]; return v, ok }
func (f *fakeSys) Getpid() int                       { return f.pid }
func (f *fakeSys) Fstat(fd int, st *syscall.Stat_t) error {
	if fd != listenFDsStart+1 {
		return errors.New("wrong descriptor")
	}
	*st = f.sock
	return nil
}
func (f *fakeSys) Lstat(p string, st *syscall.Stat_t) error {
	s, ok := f.stats[p]
	if !ok {
		return syscall.ENOENT
	}
	*st = s
	return nil
}
func (f *fakeSys) SockInt(_, opt int) (int, error) { return f.ints[opt], nil }
func (f *fakeSys) SockName(int) (string, error)    { return f.name, nil }
func (f *fakeSys) Listener(int) (net.Listener, error) {
	f.listen = true
	return nil, nil
}

// The witness takes only the socket the system manager made for it, bound
// to its path in root's folder of the broker's group.
func TestWitnessInheritedSocket(t *testing.T) {
	if SocketPath("/run/ataniq-render-witness") != testSocket {
		t.Fatal(SocketPath("/run/ataniq-render-witness"))
	}
	f := goodSys()
	if _, err := inherited(f, testSocket, testBrokerGr); err != nil || !f.listen {
		t.Fatalf("good socket: %v", err)
	}
	setgid := goodSys()
	st := setgid.stats["/run/ataniq-render-witness"]
	st.Mode |= 0o2000
	setgid.stats["/run/ataniq-render-witness"] = st
	if _, err := inherited(setgid, testSocket, testBrokerGr); err != nil {
		t.Fatalf("set-group-ID folder: %v", err)
	}
	for name, c := range map[string]struct {
		change func(f *fakeSys)
		path   string
		gid    uint32
		want   string
	}{
		"no pid":        {change: func(f *fakeSys) { delete(f.env, "LISTEN_PID") }, want: "LISTEN_PID"},
		"another pid":   {change: func(f *fakeSys) { f.pid = 78 }, want: "LISTEN_PID"},
		"zero fds":      {change: func(f *fakeSys) { f.env["LISTEN_FDS"] = "0" }, want: "LISTEN_FDS"},
		"padded fds":    {change: func(f *fakeSys) { f.env["LISTEN_FDS"] = "02" }, want: "LISTEN_FDS"},
		"names short":   {change: func(f *fakeSys) { f.env["LISTEN_FDNAMES"] = FDName }, want: "LISTEN_FDNAMES"},
		"name missing":  {change: func(f *fakeSys) { f.env["LISTEN_FDNAMES"] = "a:b" }, want: "no inherited"},
		"name twice":    {change: func(f *fakeSys) { f.env["LISTEN_FDNAMES"] = FDName + ":" + FDName }, want: "twice"},
		"not a socket":  {change: func(f *fakeSys) { f.sock.Mode = syscall.S_IFREG | 0o600 }, want: "not a socket"},
		"not root's":    {change: func(f *fakeSys) { f.sock.Uid = 1000 }, want: "not made by root"},
		"datagram":      {change: func(f *fakeSys) { f.ints[syscall.SO_TYPE] = syscall.SOCK_DGRAM }, want: "stream"},
		"not listening": {change: func(f *fakeSys) { f.ints[syscall.SO_ACCEPTCONN] = 0 }, want: "listening"},
		"other path":    {change: func(f *fakeSys) { f.name = "/run/other.sock" }, want: "not bound"},
		"folder group":  {gid: testBrokerGr + 1, want: "broker's group"},
		"root group":    {gid: 0, want: "group is 0"},
		"relative path": {path: "witness.sock", want: "clean absolute"},
		"unclean path":  {path: "/run//ataniq-render-witness/witness.sock", want: "clean absolute"},
		"folder of a user": {change: func(f *fakeSys) {
			s := f.stats["/run/ataniq-render-witness"]
			s.Uid = 1000
			f.stats["/run/ataniq-render-witness"] = s
		}, want: "not owned by root"},
		"folder open": {change: func(f *fakeSys) {
			s := f.stats["/run/ataniq-render-witness"]
			s.Mode = syscall.S_IFDIR | 0o755
			f.stats["/run/ataniq-render-witness"] = s
		}, want: "mode"},
		"folder a link": {change: func(f *fakeSys) {
			s := f.stats["/run/ataniq-render-witness"]
			s.Mode = syscall.S_IFLNK | 0o750
			f.stats["/run/ataniq-render-witness"] = s
		}, want: "real folder"},
		"parent writable": {change: func(f *fakeSys) { s := f.stats["/run"]; s.Mode = syscall.S_IFDIR | 0o777; f.stats["/run"] = s }, want: "writable"},
		"parent a user's": {change: func(f *fakeSys) { s := f.stats["/"]; s.Uid = 1000; f.stats["/"] = s }, want: "not owned by root"},
	} {
		t.Run(name, func(t *testing.T) {
			f := goodSys()
			if c.change != nil {
				c.change(f)
			}
			path, gid := testSocket, uint32(testBrokerGr)
			if c.path != "" {
				path = c.path
			}
			if c.gid != 0 || name == "root group" {
				gid = c.gid
			}
			_, err := inherited(f, path, gid)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want %q", err, c.want)
			}
			if f.listen {
				t.Fatal("a refused descriptor became a listener")
			}
		})
	}
}
