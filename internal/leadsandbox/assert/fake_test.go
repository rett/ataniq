package assert

import (
	"errors"
	"fmt"
	"hash/fnv"
	"io/fs"
	"net"
	"net/netip"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/sandboxnet"
)

type fakeNode struct {
	info FileInfo
	data []byte
}

// fakeSys is the fake System: every answer is data the test sets.
type fakeSys struct {
	nodes     map[string]fakeNode
	lstatErr  map[string]error
	readErr   map[string]error
	mounts    []Mount
	mountsErr error
	env       []string
	dialErr   map[string]error // "network address" -> error; nil value means connected
	hosts     map[string][]string
	lookupErr error
	writable  map[string]bool
	accessErr map[string]error
	dirErr    map[string]error
	// namesErr sets the error of DirNames for a path.
	namesErr map[string]error
	// mountIDs sets the answer of MountID for a path; otherwise it is the ID
	// of the mount of the longest point above the path, the last of several on
	// top. noMountID makes every answer ErrNoMountID.
	mountIDs  map[string]int
	noMountID bool
	// identities sets the answer of Identity for a path; any other path has
	// the identity of device 4242 and an inode made of its text, so no two
	// paths share one and none is in the spec's forbidden list.
	identities   map[string]FileIdentity
	identityErr  map[string]error
	identityRead []string

	dialed []string

	// sendErr is the answer of SendDatagram for an address and vsockErr the one
	// of VsockConnect for a CID; nil means sent, or connected. An address or a
	// CID that the test did not set is an error no check accepts.
	sendErr  map[string]error
	vsockErr map[uint32]error
	// asked lists the datagrams, the reads of the vsock mode and the vsock
	// connections, in order, and, under a policy with an egress proxy, the
	// reads of the resolver file, the raw sockets and the asks of the proxy.
	asked []string

	// rawErr is the answer of RawSocket for "family/type/protocol"; one the
	// test did not set opens. answers is the answer of Ask for a request's
	// target; one the test did not set is an error no check accepts. asks
	// records every Ask.
	rawErr  map[string]error
	tiocsti error // the answer of TIOCSTINowhere
	answers map[string]fakeAnswer
	asks    []fakeAsk

	descriptors    []Descriptor
	descriptorsErr error
}

// fakeAnswer is what Ask gives for a target.
type fakeAnswer struct {
	head []byte
	err  error
}

// fakeAsk is one call of Ask, or of AskSocket, which has a socket and no addr.
type fakeAsk struct {
	addr    netip.AddrPort
	socket  string
	request []byte
	limit   int
	timeout time.Duration
}

var _ SocketSystem = (*fakeSys)(nil)

func (f *fakeSys) RawSocket(family, typ, proto int) error {
	key := fmt.Sprintf("%d/%d/%d", family, typ, proto)
	f.asked = append(f.asked, "raw "+key)
	return f.rawErr[key]
}

func (f *fakeSys) Ask(addr netip.AddrPort, request []byte, limit int, timeout time.Duration) ([]byte, error) {
	f.asks = append(f.asks, fakeAsk{addr, "", append([]byte(nil), request...), limit, timeout})
	return f.answer("ask ", request)
}

func (f *fakeSys) AskSocket(path string, request []byte, limit int, timeout time.Duration) ([]byte, error) {
	f.asks = append(f.asks, fakeAsk{netip.AddrPort{}, path, append([]byte(nil), request...), limit, timeout})
	return f.answer("ask socket ", request)
}

func (f *fakeSys) TIOCSTINowhere() error { return f.tiocsti }

func (f *fakeSys) Descriptors(int) ([]Descriptor, error) { return f.descriptors, f.descriptorsErr }

func (f *fakeSys) answer(kind string, request []byte) ([]byte, error) {
	target := requestTarget(request)
	f.asked = append(f.asked, kind+target)
	if a, ok := f.answers[target]; ok {
		return a.head, a.err
	}
	return nil, errors.New("an ask the test did not expect")
}

// requestTarget is the target of a CONNECT request, or "" for another one.
func requestTarget(request []byte) string {
	line, _, _ := strings.Cut(string(request), "\r\n")
	rest, ok := strings.CutPrefix(line, "CONNECT ")
	if !ok {
		return ""
	}
	target, _, _ := strings.Cut(rest, " ")
	return target
}

// signedHead is an answer head of the proxy with the status and one signature
// line, as the proxy of the policy writes it.
func signedHead(status int, reason, signature string) []byte {
	return []byte(fmt.Sprintf("HTTP/1.1 %d %s\r\nAtaniq-Egress: %s\r\n\r\n", status, reason, signature))
}

// setProxy makes the fake answer every question of assertion 12 under a
// policy with an egress proxy as the policy says, and assertion 4 with a
// lookup that fails at once.
func (f *fakeSys) setProxy(s Spec, p sandboxnet.Policy) {
	f.rawErr = map[string]error{
		fmt.Sprintf("%d/%d/%d", afPacket, sockRaw, 0):        fmt.Errorf("socket: %w", syscall.EPERM),
		fmt.Sprintf("%d/%d/%d", afInet, sockRaw, ipprotoRaw): fmt.Errorf("socket: %w", syscall.EPERM),
	}
	f.setFile(resolvConfFile, p.ResolvConf())
	f.dialErr["tcp "+loopbackDNS] = fmt.Errorf("dial: %w", syscall.ECONNREFUSED)
	f.sendErr[p.OutsideLoopback().Addr().String()] = fmt.Errorf("send: %w", syscall.EPERM)
	f.answers = map[string]fakeAnswer{
		s.ProviderHost + ":" + tunnelPort: {head: signedHead(200, "Connection established", p.EgressSignature())},
	}
	for _, target := range p.RefusedTunnels() {
		f.answers[target] = fakeAnswer{head: signedHead(403, "Forbidden", p.EgressSignature())}
	}
	f.lookupErr = &net.DNSError{Err: "no such host", Name: s.ProviderHost, IsNotFound: true}
}

// The kernel's tables of a namespace with loopback only, as one shows them.
const (
	loopbackOnlyDev = "Inter-|   Receive                                                |  Transmit\n" +
		" face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed\n" +
		"    lo:       0       0    0    0    0     0          0         0        0       0    0    0    0     0       0          0\n"
	noRoutes  = "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT   \n"
	noRoutes6 = "00000000000000000000000000000000 00 00000000000000000000000000000000 00 00000000000000000000000000000000 ffffffff 00000001 00000000 00200200       lo\n" +
		"00000000000000000000000000000001 80 00000000000000000000000000000000 00 00000000000000000000000000000000 00000000 00000002 00000000 80200001       lo\n" +
		"00000000000000000000000000000000 00 00000000000000000000000000000000 00 00000000000000000000000000000000 ffffffff 00000001 00000000 00200200       lo\n"
)

// setNoDevice changes what setProxy set to the answers of a sandbox without a
// network device that runs under the filter.
func (f *fakeSys) setNoDevice(s Spec, p sandboxnet.Policy) {
	f.setFile(netDevFile, loopbackOnlyDev)
	f.setFile(netRouteFile, noRoutes)
	f.setFile(netRoute6File, noRoutes6)
	for _, a := range s.NetworkDenied {
		f.sendErr[a] = fmt.Errorf("send: %w", syscall.ENETUNREACH)
	}
	// Loopback is the sandbox's own: the kernel takes a datagram to it.
	f.sendErr[p.OutsideLoopback().Addr().String()] = nil
	f.dialErr["tcp "+p.OutsideLoopback().String()] = fmt.Errorf("dial: %w", syscall.ECONNREFUSED)
	f.rawErr[fmt.Sprintf("%d/%d/%d", afPacket, sockRaw, 0)] = fmt.Errorf("socket: %w", syscall.EAFNOSUPPORT)
	f.rawErr[fmt.Sprintf("%d/%d/%d", afVsock, sockStream, 0)] = fmt.Errorf("socket: %w", syscall.EAFNOSUPPORT)
	delete(f.nodes, vsockModeFile)
	f.vsockErr = map[uint32]error{}
}

func (f *fakeSys) Lstat(path string) (FileInfo, error) {
	if err := f.lstatErr[path]; err != nil {
		return FileInfo{}, err
	}
	n, ok := f.nodes[path]
	if !ok {
		return FileInfo{}, &fs.PathError{Op: "lstat", Path: path, Err: syscall.ENOENT}
	}
	return n.info, nil
}

func (f *fakeSys) ReadFile(path string, limit int) ([]byte, error) {
	if path == vsockModeFile || path == resolvConfFile {
		f.asked = append(f.asked, "read "+path)
	}
	if err := f.readErr[path]; err != nil {
		return nil, err
	}
	n, ok := f.nodes[path]
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: path, Err: syscall.ENOENT}
	}
	if !n.info.IsRegular() {
		return nil, fmt.Errorf("read %s: %w", path, ErrNotRegular)
	}
	if len(n.data) > limit {
		return nil, fmt.Errorf("read %s: %w", path, ErrTooLarge)
	}
	return n.data, nil
}

func (f *fakeSys) Mounts() ([]Mount, error) { return f.mounts, f.mountsErr }
func (f *fakeSys) Environ() []string        { return f.env }

func (f *fakeSys) Dial(network, address string, _ time.Duration) error {
	key := network + " " + address
	f.dialed = append(f.dialed, key)
	if err, ok := f.dialErr[key]; ok {
		return err
	}
	return syscall.ECONNREFUSED
}

func (f *fakeSys) SendDatagram(addr netip.AddrPort) error {
	f.asked = append(f.asked, "send "+addr.String())
	if err, ok := f.sendErr[addr.Addr().String()]; ok {
		return err
	}
	return errors.New("a datagram the test did not expect")
}

func (f *fakeSys) VsockConnect(cid, port uint32) error {
	f.asked = append(f.asked, fmt.Sprintf("vsock %d:%d", cid, port))
	if err, ok := f.vsockErr[cid]; ok {
		return err
	}
	return errors.New("a vsock connection the test did not expect")
}

func (f *fakeSys) LookupHost(host string, _ time.Duration) ([]string, error) {
	if f.lookupErr != nil {
		return nil, f.lookupErr
	}
	return f.hosts[host], nil
}

// DirEmpty is true for a folder that no other node lies below.
func (f *fakeSys) DirEmpty(path string) (bool, error) {
	if err := f.dirErr[path]; err != nil {
		return false, err
	}
	n, ok := f.nodes[path]
	if !ok {
		return false, &fs.PathError{Op: "open", Path: path, Err: syscall.ENOENT}
	}
	if !n.info.IsDir() {
		return false, &fs.PathError{Op: "open", Path: path, Err: syscall.ENOTDIR}
	}
	for p := range f.nodes {
		if strings.HasPrefix(p, path+"/") {
			return false, nil
		}
	}
	return true, nil
}

// DirNames is the names of what lies directly in the folder, by the nodes.
func (f *fakeSys) DirNames(path string, limit int) ([]string, error) {
	if err := f.namesErr[path]; err != nil {
		return nil, err
	}
	n, ok := f.nodes[path]
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: path, Err: syscall.ENOENT}
	}
	if !n.info.IsDir() {
		return nil, &fs.PathError{Op: "open", Path: path, Err: syscall.ENOTDIR}
	}
	seen := map[string]bool{}
	var names []string
	for p := range f.nodes {
		rest, ok := strings.CutPrefix(p, path+"/")
		if !ok {
			continue
		}
		name, _, _ := strings.Cut(rest, "/")
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	if len(names) > limit {
		return nil, fmt.Errorf("list %s: %w", path, ErrTooLarge)
	}
	sort.Strings(names)
	return names, nil
}

func (f *fakeSys) MountID(path string) (int, error) {
	if f.noMountID {
		return 0, fmt.Errorf("statx %s: %w", path, ErrNoMountID)
	}
	if id, ok := f.mountIDs[path]; ok {
		return id, nil
	}
	best, found := Mount{}, false
	for _, m := range f.mounts {
		if within(path, m.Point) && (!found || len(m.Point) >= len(best.Point)) {
			best, found = m, true
		}
	}
	if !found {
		return 0, &fs.PathError{Op: "statx", Path: path, Err: syscall.ENOENT}
	}
	return best.ID, nil
}

func (f *fakeSys) Identity(path string) (FileIdentity, error) {
	f.identityRead = append(f.identityRead, path)
	if err := f.identityErr[path]; err != nil {
		return FileIdentity{}, err
	}
	if id, ok := f.identities[path]; ok {
		return id, nil
	}
	h := fnv.New64a()
	h.Write([]byte(path))
	return FileIdentity{Device: 4242, Inode: h.Sum64() | 1<<40}, nil
}

func (f *fakeSys) Writable(path string) (bool, error) {
	if err := f.accessErr[path]; err != nil {
		return false, err
	}
	return f.writable[path], nil
}

func (f *fakeSys) setFile(path string, data string) {
	f.nodes[path] = fakeNode{info: FileInfo{Mode: 0o644, Size: int64(len(data))}, data: []byte(data)}
	delete(f.lstatErr, path)
}

func (f *fakeSys) setDir(path string) {
	f.nodes[path] = fakeNode{info: FileInfo{Mode: fs.ModeDir | 0o755}}
}

func (f *fakeSys) setMount(point string, ro bool) {
	opts := "rw,nosuid,nodev,relatime"
	if ro {
		opts = "ro,nosuid,nodev,relatime"
	}
	f.mounts = append(f.mounts, Mount{ID: 100 + len(f.mounts), Root: "/", Point: point, Options: opts, FSType: "tmpfs", Source: "tmpfs", SuperOptions: "rw"})
}

// zeroCapStatus is the five capability lines of /proc/self/status, all zero,
// and NoNewPrivs 1, as assertion 2 checks them in every identity mode.
const zeroCapStatus = "CapInh:\t0000000000000000\n" +
	"CapPrm:\t0000000000000000\n" +
	"CapEff:\t0000000000000000\n" +
	"CapBnd:\t0000000000000000\n" +
	"CapAmb:\t0000000000000000\n" +
	"NoNewPrivs:\t1\n"

// goodSystem is a fake that passes every inside check of the spec.
func goodSystem(s Spec) *fakeSys {
	f := &fakeSys{
		nodes:     map[string]fakeNode{},
		lstatErr:  map[string]error{},
		readErr:   map[string]error{},
		dialErr:   map[string]error{},
		hosts:     map[string][]string{s.ProviderHost: {"192.0.2.10", "2001:db8::10"}},
		writable:  map[string]bool{},
		accessErr: map[string]error{},
		dirErr:    map[string]error{},
		namesErr:  map[string]error{},
		mountIDs:  map[string]int{},

		identities:  map[string]FileIdentity{},
		identityErr: map[string]error{},

		sendErr:  map[string]error{},
		vsockErr: map[uint32]error{},
	}
	for _, e := range s.Env {
		f.env = append(f.env, e.Name+"="+e.Value)
	}
	if len(s.NetworkDenied) > 0 {
		for _, a := range s.NetworkDenied {
			f.sendErr[a] = fmt.Errorf("send: %w", syscall.EPERM)
			if strings.Contains(a, ":") {
				f.sendErr[a] = fmt.Errorf("send: %w", syscall.ENETUNREACH)
			}
		}
		f.sendErr[s.NetworkAllowed] = nil
		f.setFile(vsockModeFile, "local\n")
		for _, cid := range []uint32{0, 2} {
			f.vsockErr[cid] = fmt.Errorf("connect: %w", syscall.ENETUNREACH)
		}
	}
	if p, err := sandboxnet.LookupPolicy(s.NetworkPolicy); err == nil && p.HasProxy() {
		delete(f.sendErr, s.NetworkAllowed)
		f.setProxy(s, p)
		if p.NoDevice() {
			f.setNoDevice(s, p)
		}
	}
	f.setFile(tiocstiSysctl, "0\n")
	f.setFile(procStatus, "Name:\tprobe\n"+zeroCapStatus+"Seccomp:\t0\nSeccomp_filters:\t0\n")
	f.setDir(s.Tree)
	if len(s.GitReadOnly) > 0 {
		f.setDir(s.Tree + "/.git")
		f.setFile(s.GitReadOnly[0], "[core]\n")
		f.setDir(s.GitReadOnly[1])
		f.setDir(s.GitReadOnly[2])
	}
	f.setFile(s.ManagedSettings, `{"hooks":{"PreToolUse":"`+s.ManagedMarker+`"}}`)
	if passwd, group, own := s.Identity.UserFiles(); own {
		f.setFile(procStatus, "Name:\tprobe\nUid:\t1000\t1000\t1000\t1000\nGid:\t1000\t1000\t1000\t1000\n"+zeroCapStatus+"Seccomp:\t0\nSeccomp_filters:\t0\n")
		for p, content := range map[string]string{"/etc/passwd": passwd, "/etc/group": group} {
			f.setFile(p, content)
			f.setMount(p, true)
		}
	}
	// The root is read-only where the spec puts something of the lead on it.
	f.setMount("/", s.Identity.UserPlaces())
	f.setMount("/home/lead", false)
	f.setMount(s.Tree, false)
	for _, p := range s.GitReadOnly {
		f.setMount(p, true)
	}
	f.setMount(s.ManagedSettings, true)
	if s.ManagedInstructions != "" {
		f.setFile(s.ManagedInstructions, "Do the work.\n")
		f.setDir(s.ManagedSkills)
		f.setFile(s.ManagedSkills+"/sample/SKILL.md", "sample\n")
		f.setFile(profile.InstructionInside(s.Runtime), "")
		f.setDir(profile.SkillsInside(s.Runtime))
		for _, p := range []string{s.ManagedInstructions, s.ManagedSkills, profile.InstructionInside(s.Runtime), profile.SkillsInside(s.Runtime)} {
			f.setMount(p, true)
		}
	}
	if s.Identity.UserPlaces() {
		f.setFile("/etc/machine-id", s.MachineID+"\n")
		f.setDir("/mnt")
		f.setMount("/etc/machine-id", true)
		f.setMount("/mnt", true)
		f.setDir("/var")
		f.setDir("/run")
		for _, p := range []string{"/var/tmp", "/run/lock"} {
			f.setDir(p)
			f.setMount(p, false)
			f.writable[p] = true
		}
	}
	if s.noDevice() {
		status := strings.Replace(string(f.nodes[procStatus].data), "Seccomp:\t0\nSeccomp_filters:\t0\n", "Seccomp:\t2\nSeccomp_filters:\t1\n", 1)
		f.setFile(procStatus, status)
		f.tiocsti = fmt.Errorf("ioctl: %w", syscall.EPERM)
		for _, n := range append([]int{0, 1, 2}, s.OpenDescriptors...) {
			f.descriptors = append(f.descriptors, Descriptor{Number: n, Target: "/dev/pts/0"})
		}
	}
	// The four parent folders, each a bind of its own: the requests and the
	// mail folder read-write, the mailbox and the published folder read-only.
	for _, pf := range parentFolders() {
		f.setDir(pf.path)
		f.setMount(pf.path, !pf.writable)
		f.writable[pf.path] = pf.writable
	}
	return f
}

// find returns the result of assertion n.
func find(t *testing.T, r Report, n int) Result {
	t.Helper()
	for _, res := range r.Results {
		if res.Number == n && !strings.HasSuffix(res.ID, OutsideSuffix) {
			return res
		}
	}
	t.Fatalf("no result for assertion %d in %+v", n, r.Results)
	return Result{}
}

// want checks status and a substring of the detail of assertion n.
func want(t *testing.T, r Report, n int, st Status, detail string) {
	t.Helper()
	res := find(t, r, n)
	if res.Status != st {
		t.Errorf("assertion %d: status %s (%s), want %s", n, res.Status, res.Detail, st)
		return
	}
	if !strings.Contains(res.Detail, detail) {
		t.Errorf("assertion %d: detail %q does not contain %q", n, res.Detail, detail)
	}
}
