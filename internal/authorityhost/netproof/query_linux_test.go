//go:build linux && (amd64 || arm64)

package netproof

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/unix"
)

// TestNetproofLayoutMatchesHeader pins every offset, size and constant the
// query gives the kernel against the values of include/uapi/linux/bpf.h
// (linux-api-headers 7.3), so a change to a struct here is a deliberate one.
func TestNetproofLayoutMatchesHeader(t *testing.T) {
	var q queryAttr
	var g getIDAttr
	var i infoAttr
	var p progInfo
	cases := []struct {
		name      string
		got, want uintptr
	}{
		{"query size", unsafe.Sizeof(q), 64},
		{"query target_fd", unsafe.Offsetof(q.targetFD), 0},
		{"query attach_type", unsafe.Offsetof(q.attachType), 4},
		{"query query_flags", unsafe.Offsetof(q.queryFlags), 8},
		{"query attach_flags", unsafe.Offsetof(q.attachFlags), 12},
		{"query prog_ids", unsafe.Offsetof(q.progIDs), 16},
		{"query prog_ids size", unsafe.Sizeof(q.progIDs), 8},
		{"query prog_cnt", unsafe.Offsetof(q.progCnt), 24},
		{"query prog_attach_flags", unsafe.Offsetof(q.progAttachFlags), 32},
		{"query link_ids", unsafe.Offsetof(q.linkIDs), 40},
		{"query link_attach_flags", unsafe.Offsetof(q.linkAttachFlags), 48},
		{"query revision", unsafe.Offsetof(q.revision), 56},
		{"get id size", unsafe.Sizeof(g), 16},
		{"get id prog_id", unsafe.Offsetof(g.progID), 0},
		{"get id next_id", unsafe.Offsetof(g.nextID), 4},
		{"get id open_flags", unsafe.Offsetof(g.openFlags), 8},
		{"get id fd_by_id_token_fd", unsafe.Offsetof(g.tokenFD), 12},
		{"info size", unsafe.Sizeof(i), 16},
		{"info bpf_fd", unsafe.Offsetof(i.bpfFD), 0},
		{"info info_len", unsafe.Offsetof(i.infoLen), 4},
		{"info info", unsafe.Offsetof(i.info), 8},
		{"prog info size through name", unsafe.Sizeof(p), 80},
		{"prog info type", unsafe.Offsetof(p.typ), 0},
		{"prog info id", unsafe.Offsetof(p.id), 4},
		{"prog info tag", unsafe.Offsetof(p.tag), 8},
		{"prog info jited_prog_len", unsafe.Offsetof(p.jitedProgLen), 16},
		{"prog info xlated_prog_len", unsafe.Offsetof(p.xlatedProgLen), 20},
		{"prog info jited_prog_insns", unsafe.Offsetof(p.jitedProgInsns), 24},
		{"prog info xlated_prog_insns", unsafe.Offsetof(p.xlatedProgInsns), 32},
		{"prog info load_time", unsafe.Offsetof(p.loadTime), 40},
		{"prog info created_by_uid", unsafe.Offsetof(p.createdByUID), 48},
		{"prog info nr_map_ids", unsafe.Offsetof(p.nrMapIDs), 52},
		{"prog info map_ids", unsafe.Offsetof(p.mapIDs), 56},
		{"prog info name", unsafe.Offsetof(p.name), 64},
		{"sizes given: query", queryAttrSize, 64},
		{"sizes given: get id", getIDAttrSize, 16},
		{"sizes given: info", infoAttrSize, 16},
		{"sizes given: prog info", progInfoSize, 80},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("%s: %d, header says %d", c.name, c.got, c.want)
		}
	}
	consts := []struct {
		name      string
		got, want int64
	}{
		{"BPF_PROG_GET_FD_BY_ID", cmdProgGetFDByID, 13},
		{"BPF_OBJ_GET_INFO_BY_FD", cmdObjGetInfo, 15},
		{"BPF_PROG_QUERY", cmdProgQuery, 16},
		{"BPF_CGROUP_INET_INGRESS", attachIngress, 0},
		{"BPF_CGROUP_INET_EGRESS", attachEgress, 1},
		{"BPF_PROG_TYPE_CGROUP_SKB", progTypeCgroupSKB, 8},
		{"BPF_PROG_TYPE_CGROUP_SKB in x/sys", unix.BPF_PROG_TYPE_CGROUP_SKB, 8},
		{"BPF_F_ALLOW_OVERRIDE", flagAllowOverride, unix.BPF_F_ALLOW_OVERRIDE},
		{"BPF_F_ALLOW_MULTI", flagAllowMulti, unix.BPF_F_ALLOW_MULTI},
		{"BPF_TAG_SIZE", tagSize, 8},
		{"BPF_OBJ_NAME_LEN", nameLen, 16},
		{"CGROUP2_SUPER_MAGIC", cgroup2Magic, 0x63677270},
	}
	for _, c := range consts {
		if c.got != c.want {
			t.Errorf("%s: %d, header says %d", c.name, c.got, c.want)
		}
	}
	sysBPF := map[string]int64{"amd64": 321, "arm64": 280}[runtime.GOARCH]
	if unix.SYS_BPF != sysBPF {
		t.Errorf("SYS_BPF on %s is %d, the kernel's table says %d", runtime.GOARCH, unix.SYS_BPF, sysBPF)
	}
	if openFlags&(unix.O_DIRECTORY|unix.O_NOFOLLOW) != unix.O_DIRECTORY|unix.O_NOFOLLOW || openFlags&unix.O_ACCMODE != unix.O_RDONLY {
		t.Errorf("open flags %#x lack O_DIRECTORY|O_NOFOLLOW or are not read-only", openFlags)
	}
}

// fakeProg is a program the fake kernel holds.
type fakeProg struct {
	typ  uint32
	tag  [8]byte
	name string
	// readsAs is the id the information reports, when not the program's own.
	readsAs uint32
	// infoLen is the length the kernel reports filled, when not all.
	infoLen uint32
}

// fakeSys is a kernel that answers from tables and checks every request
// against the header's rules.
type fakeSys struct {
	t        *testing.T
	magic    int64
	openErr  error
	statErr  error
	attached map[uint32][]uint32 // attach type -> ids
	flags    map[uint32]uint32
	progs    map[uint32]fakeProg
	// queryErr, getErr and infoErr fail the call of that kind.
	queryErr map[uint32]error
	getErr   error
	infoErr  error
	// countOverride, when set, is the count the query reports with no error.
	countOverride map[uint32]uint32

	nextFD   int
	fds      map[int]uint32 // open fd -> program id, 0 for the cgroup
	dirFD    int
	opened   string
	queries  []uint32
	maxQuery int
}

func newFake(t *testing.T) *fakeSys {
	return &fakeSys{
		t:        t,
		magic:    unix.CGROUP2_SUPER_MAGIC,
		attached: map[uint32][]uint32{attachIngress: {41}, attachEgress: {42}},
		flags:    map[uint32]uint32{attachIngress: unix.BPF_F_ALLOW_MULTI, attachEgress: unix.BPF_F_ALLOW_MULTI},
		progs: map[uint32]fakeProg{
			41: {typ: unix.BPF_PROG_TYPE_CGROUP_SKB, tag: [8]byte{1, 2, 3, 4, 5, 6, 7, 8}, name: "sd_fw_ingress"},
			42: {typ: unix.BPF_PROG_TYPE_CGROUP_SKB, tag: [8]byte{9, 10, 11, 12, 13, 14, 15, 16}, name: "sd_fw_egress"},
		},
		queryErr: map[uint32]error{},
		nextFD:   10,
		fds:      map[int]uint32{},
	}
}

func (f *fakeSys) newFD(id uint32) int {
	f.nextFD++
	f.fds[f.nextFD] = id
	return f.nextFD
}

func (f *fakeSys) open(p string, flags int) (int, error) {
	if flags != unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC {
		f.t.Errorf("cgroup opened with flags %#x", flags)
	}
	if f.openErr != nil {
		return -1, f.openErr
	}
	f.opened = p
	f.dirFD = f.newFD(0)
	return f.dirFD, nil
}

func (f *fakeSys) fstatfsType(fd int) (int64, error) {
	if fd != f.dirFD {
		f.t.Errorf("statfs of fd %d, not the cgroup's %d", fd, f.dirFD)
	}
	return f.magic, f.statErr
}

func (f *fakeSys) bpf(cmd int, attr unsafe.Pointer, size uintptr) (int, error) {
	switch cmd {
	case unix.BPF_PROG_QUERY:
		if size != 64 {
			f.t.Errorf("query given size %d", size)
		}
		q := (*queryAttr)(attr)
		if int(q.targetFD) != f.dirFD || q.queryFlags != 0 || q.attachFlags != 0 || q.progAttachFlags != 0 || q.linkIDs != 0 || q.linkAttachFlags != 0 || q.revision != 0 {
			f.t.Errorf("query attr not as the header asks: %+v", *q)
		}
		f.queries = append(f.queries, q.attachType)
		if err := f.queryErr[q.attachType]; err != nil {
			if errors.Is(err, unix.ENOSPC) {
				q.progCnt = maxPrograms + 1
			}
			return 0, err
		}
		ids := f.attached[q.attachType]
		room := unsafe.Slice((*uint32)(q.progIDs), q.progCnt)
		if int(q.progCnt) > f.maxQuery {
			f.maxQuery = int(q.progCnt)
		}
		if len(ids) > len(room) {
			q.progCnt = uint32(len(ids))
			return 0, unix.ENOSPC
		}
		copy(room, ids)
		q.progCnt = uint32(len(ids))
		if n, ok := f.countOverride[q.attachType]; ok {
			q.progCnt = n
		}
		q.attachFlags = f.flags[q.attachType]
		q.revision = 7
		return 0, nil
	case unix.BPF_PROG_GET_FD_BY_ID:
		if size != 16 {
			f.t.Errorf("get fd by id given size %d", size)
		}
		g := (*getIDAttr)(attr)
		if g.nextID != 0 || g.openFlags != 0 || g.tokenFD != 0 {
			f.t.Errorf("get fd by id attr not as the header asks: %+v", *g)
		}
		if f.getErr != nil {
			return -1, f.getErr
		}
		if _, ok := f.progs[g.progID]; !ok {
			return -1, unix.ENOENT
		}
		return f.newFD(g.progID), nil
	case unix.BPF_OBJ_GET_INFO_BY_FD:
		if size != 16 {
			f.t.Errorf("info given size %d", size)
		}
		a := (*infoAttr)(attr)
		if a.infoLen != 80 {
			f.t.Errorf("info length %d", a.infoLen)
		}
		if f.infoErr != nil {
			return 0, f.infoErr
		}
		id, ok := f.fds[int(a.bpfFD)]
		if !ok || id == 0 {
			f.t.Fatalf("info of fd %d, which is not an open program", a.bpfFD)
		}
		p := f.progs[id]
		info := (*progInfo)(a.info)
		if *info != (progInfo{}) {
			f.t.Errorf("info buffer not zero: %+v", *info)
		}
		info.typ, info.id, info.tag = p.typ, id, p.tag
		if p.readsAs != 0 {
			info.id = p.readsAs
		}
		copy(info.name[:], p.name)
		if p.infoLen != 0 {
			a.infoLen = p.infoLen
		}
		return 0, nil
	}
	f.t.Fatalf("unexpected bpf command %d", cmd)
	return 0, nil
}

func (f *fakeSys) close(fd int) error {
	if _, ok := f.fds[fd]; !ok {
		f.t.Errorf("close of fd %d, which is not open", fd)
	}
	delete(f.fds, fd)
	return nil
}

const testDir = "/sys/fs/cgroup/system.slice/ah-fetch.service"

func TestNetproofQueryHappyPath(t *testing.T) {
	f := newFake(t)
	f.attached[attachEgress] = []uint32{42, 43}
	f.progs[43] = fakeProg{typ: unix.BPF_PROG_TYPE_CGROUP_SKB, name: "fifteen_bytes_x"}
	cg, err := query(f, testDir)
	if err != nil {
		t.Fatal(err)
	}
	if f.opened != testDir {
		t.Errorf("opened %q", f.opened)
	}
	if len(f.queries) != 2 || f.queries[0] != attachIngress || f.queries[1] != attachEgress {
		t.Errorf("queries %v, want ingress then egress", f.queries)
	}
	if f.maxQuery != maxPrograms {
		t.Errorf("query room %d, want %d", f.maxQuery, maxPrograms)
	}
	if len(f.fds) != 0 {
		t.Errorf("fds left open: %v", f.fds)
	}
	if cg.Ingress.Flags != unix.BPF_F_ALLOW_MULTI || len(cg.Ingress.Programs) != 1 || len(cg.Egress.Programs) != 2 {
		t.Fatalf("answer %+v", cg)
	}
	in := cg.Ingress.Programs[0]
	if in.ID != 41 || in.Type != unix.BPF_PROG_TYPE_CGROUP_SKB || in.Name != "sd_fw_ingress" || in.Tag != [8]byte{1, 2, 3, 4, 5, 6, 7, 8} {
		t.Errorf("ingress program %+v", in)
	}
	if cg.Egress.Programs[1].Name != "fifteen_bytes_x" {
		t.Errorf("egress name %q", cg.Egress.Programs[1].Name)
	}
}

func TestNetproofQueryRefusals(t *testing.T) {
	cases := []struct {
		name   string
		dir    string
		setup  func(*fakeSys)
		errno  error
		reason string
	}{
		{"relative directory", "sys/fs/cgroup/x.service", nil, nil, "not a plain path"},
		{"outside the mount", "/tmp/x.service", nil, nil, "not a plain path"},
		{"the mount itself", "/sys/fs/cgroup", nil, nil, "not a plain path"},
		{"unclean directory", "/sys/fs/cgroup/a/../b.service", nil, nil, "not a plain path"},
		{"open follows no link", testDir, func(f *fakeSys) { f.openErr = unix.ELOOP }, unix.ELOOP, "ELOOP"},
		{"not a directory", testDir, func(f *fakeSys) { f.openErr = unix.ENOTDIR }, unix.ENOTDIR, "ENOTDIR"},
		{"statfs fails", testDir, func(f *fakeSys) { f.statErr = unix.EIO }, unix.EIO, "statfs"},
		{"not cgroup2", testDir, func(f *fakeSys) { f.magic = 0x27e0eb }, nil, "not on cgroup2"},
		{"ingress EPERM", testDir, func(f *fakeSys) { f.queryErr[attachIngress] = unix.EPERM }, unix.EPERM, "EPERM"},
		{"egress EPERM", testDir, func(f *fakeSys) { f.queryErr[attachEgress] = unix.EPERM }, unix.EPERM, "EPERM"},
		{"EINVAL", testDir, func(f *fakeSys) { f.queryErr[attachIngress] = unix.EINVAL }, unix.EINVAL, "EINVAL"},
		{"ENOSYS", testDir, func(f *fakeSys) { f.queryErr[attachEgress] = unix.ENOSYS }, unix.ENOSYS, "ENOSYS"},
		{"other errno", testDir, func(f *fakeSys) { f.queryErr[attachEgress] = unix.EBADF }, unix.EBADF, "EBADF"},
		{"ENOSPC is a short answer", testDir, func(f *fakeSys) { f.queryErr[attachIngress] = unix.ENOSPC }, nil, "short answer"},
		{"more programs than room", testDir, func(f *fakeSys) {
			ids := make([]uint32, maxPrograms+1)
			for i := range ids {
				ids[i] = uint32(100 + i)
				f.progs[ids[i]] = fakeProg{typ: unix.BPF_PROG_TYPE_CGROUP_SKB}
			}
			f.attached[attachEgress] = ids
		}, nil, "short answer"},
		{"count above room without an error", testDir, func(f *fakeSys) { f.countOverride = map[uint32]uint32{attachIngress: maxPrograms + 1} }, nil, "short answer"},
		{"count of 0 ingress", testDir, func(f *fakeSys) { f.attached[attachIngress] = nil }, nil, "count of 0"},
		{"count of 0 egress", testDir, func(f *fakeSys) { f.attached[attachEgress] = nil }, nil, "count of 0"},
		{"program id 0", testDir, func(f *fakeSys) { f.attached[attachIngress] = []uint32{0} }, nil, "id 0"},
		{"program id twice", testDir, func(f *fakeSys) { f.attached[attachIngress] = []uint32{41, 41} }, nil, "repeat"},
		{"program gone", testDir, func(f *fakeSys) { f.attached[attachIngress] = []uint32{77} }, unix.ENOENT, "ENOENT"},
		{"get fd by id EPERM", testDir, func(f *fakeSys) { f.getErr = unix.EPERM }, unix.EPERM, "EPERM"},
		{"info EINVAL", testDir, func(f *fakeSys) { f.infoErr = unix.EINVAL }, unix.EINVAL, "EINVAL"},
		{"info short", testDir, func(f *fakeSys) { p := f.progs[42]; p.infoLen = 64; f.progs[42] = p }, nil, "short answer"},
		{"info of another program", testDir, func(f *fakeSys) { p := f.progs[41]; p.readsAs = 99; f.progs[41] = p }, nil, "reads as program 99"},
		{"not cgroup_skb", testDir, func(f *fakeSys) { p := f.progs[42]; p.typ = unix.BPF_PROG_TYPE_CGROUP_SOCK; f.progs[42] = p }, nil, "not cgroup_skb"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFake(t)
			if c.setup != nil {
				c.setup(f)
			}
			_, err := query(f, c.dir)
			if err == nil {
				t.Fatal("query passed")
			}
			if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), c.reason) {
				t.Errorf("error %q, want a refusal naming %q", err, c.reason)
			}
			if c.errno != nil && !errors.Is(err, c.errno) {
				t.Errorf("error %q does not wrap %v", err, c.errno)
			}
			if strings.Count(err.Error(), ErrRefused.Error()) != 1 {
				t.Errorf("error %q names the refusal more than once", err)
			}
			if len(f.fds) != 0 {
				t.Errorf("fds left open: %v", f.fds)
			}
		})
	}
}

// TestNetproofSystemShowArguments runs Show with a stub in place of
// systemctl (never the real one) and checks its arguments and environment.
func TestNetproofSystemShowArguments(t *testing.T) {
	dir := t.TempDir()
	stub := filepath.Join(dir, "stub")
	record := filepath.Join(dir, "record")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + record + "\nenv >> " + record + "\nprintf 'Id=a.service\\n'\n"
	if err := os.WriteFile(stub, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	out, err := System{Systemctl: stub}.Show("ah-fetch.service")
	if err != nil || out != "Id=a.service\n" {
		t.Fatalf("show %q, %v", out, err)
	}
	b, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(b), "\n")
	want := []string{"--system", "show", "--property=" + ShowProperties, "--", "ah-fetch.service"}
	for i, w := range want {
		if i >= len(lines) || lines[i] != w {
			t.Fatalf("arguments %q, want %q first", lines, want)
		}
	}
	for _, l := range lines[len(want):] {
		if l != "" && l != "LANG=C" && l != "LC_ALL=C" && !strings.HasPrefix(l, "PWD=") && !strings.HasPrefix(l, "SHLVL=") && !strings.HasPrefix(l, "_=") {
			t.Errorf("environment holds %q", l)
		}
	}
	if _, err := (System{Systemctl: stub}).ShowSlice("system.slice"); err != nil {
		t.Fatal(err)
	}
	b, err = os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	lines = strings.Split(string(b), "\n")
	want = []string{"--system", "show", "--property=" + SliceProperties, "--", "system.slice"}
	for i, w := range want {
		if i >= len(lines) || lines[i] != w {
			t.Fatalf("slice arguments %q, want %q first", lines, want)
		}
	}
	if _, err := (System{Systemctl: "systemctl"}).Show("ah-fetch.service"); err == nil {
		t.Error("a relative systemctl path ran")
	}
	if _, err := (System{Systemctl: "systemctl"}).ShowSlice("system.slice"); err == nil {
		t.Error("a relative systemctl path ran for a slice")
	}
	big := filepath.Join(dir, "big")
	if err := os.WriteFile(big, []byte("#!/bin/sh\nhead -c 20000 /dev/zero\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := (System{Systemctl: big}).Show("ah-fetch.service"); err == nil {
		t.Error("output over the bound was taken")
	}
	fail := filepath.Join(dir, "fail")
	if err := os.WriteFile(fail, []byte("#!/bin/sh\necho Id=a.service\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := (System{Systemctl: fail}).Show("ah-fetch.service"); err == nil {
		t.Error("a failed show was taken")
	}
}

// TestNetproofSystemProcCgroup reads this process's own cgroup file.
func TestNetproofSystemProcCgroup(t *testing.T) {
	text, err := System{}.ProcCgroup(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if text == "" {
		t.Error("empty cgroup file")
	}
	if _, err := (System{}).ProcCgroup(0); err == nil {
		t.Error("pid 0 read")
	}
}

// TestNetproofSystemQueryRefusesBadPath checks the path before any call.
func TestNetproofSystemQueryRefusesBadPath(t *testing.T) {
	for _, cg := range []string{"", "/", "system.slice/x.service", "/a/../b", "/a\nb"} {
		if _, err := (System{}).Query(cg); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "not a plain cgroup path") {
			t.Errorf("Query(%q): %v", cg, err)
		}
	}
}
