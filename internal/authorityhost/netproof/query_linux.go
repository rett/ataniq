//go:build linux && (amd64 || arm64)

package netproof

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"ataniq/internal/systemd"
)

// The kernel interface of the query. golang.org/x/sys/unix has the command
// numbers, the attach and program types, the sizes and the magic; it has no
// type for the attributes, so they are built by hand below. Every layout is
// the one of the kernel's uapi header include/uapi/linux/bpf.h (as shipped in
// linux-api-headers 7.3): union bpf_attr, its anonymous structs "used by
// BPF_PROG_QUERY command", "used by BPF_*_GET_*_ID" and "used by
// BPF_OBJ_GET_INFO_BY_FD", and struct bpf_prog_info. The tests pin every
// offset and size below against the values of that header. The file builds
// only where a pointer is 8 bytes, so a pointer field is exactly the header's
// __aligned_u64.
const (
	cmdProgQuery     = unix.BPF_PROG_QUERY         // 16
	cmdProgGetFDByID = unix.BPF_PROG_GET_FD_BY_ID  // 13
	cmdObjGetInfo    = unix.BPF_OBJ_GET_INFO_BY_FD // 15
	attachIngress    = unix.BPF_CGROUP_INET_INGRESS
	attachEgress     = unix.BPF_CGROUP_INET_EGRESS
	tagSize          = unix.BPF_TAG_SIZE     // 8
	nameLen          = unix.BPF_OBJ_NAME_LEN // 16
	cgroup2Magic     = unix.CGROUP2_SUPER_MAGIC
)

// queryAttr is the BPF_PROG_QUERY member of union bpf_attr, 64 bytes:
//
//	offset  0 __u32 target_fd       (in: the cgroup directory)
//	offset  4 __u32 attach_type     (in)
//	offset  8 __u32 query_flags     (in: 0, the programs attached here only)
//	offset 12 __u32 attach_flags    (out)
//	offset 16 __aligned_u64 prog_ids (in: the buffer for the ids)
//	offset 24 __u32 prog_cnt        (in: the buffer's length; out: the count)
//	offset 28 __u32 :32
//	offset 32 __aligned_u64 prog_attach_flags (in: 0, not asked for)
//	offset 40 __aligned_u64 link_ids          (in: 0)
//	offset 48 __aligned_u64 link_attach_flags (in: 0)
//	offset 56 __u64 revision        (out)
//
// The whole member is passed, and its size given: a kernel that knows fewer
// fields accepts the zero tail, and a newer one writes the revision (offset
// 56) into it, whatever size it was given, so the buffer must cover it.
type queryAttr struct {
	targetFD        uint32
	attachType      uint32
	queryFlags      uint32
	attachFlags     uint32
	progIDs         unsafe.Pointer
	progCnt         uint32
	_               uint32
	progAttachFlags uint64
	linkIDs         uint64
	linkAttachFlags uint64
	revision        uint64
}

// getIDAttr is the BPF_*_GET_*_ID member, 16 bytes: prog_id at 0, next_id at
// 4, open_flags at 8 (0: read and write), fd_by_id_token_fd at 12 (0).
type getIDAttr struct {
	progID    uint32
	nextID    uint32
	openFlags uint32
	tokenFD   int32
}

// infoAttr is the BPF_OBJ_GET_INFO_BY_FD member, 16 bytes: bpf_fd at 0,
// info_len at 4 (in: the buffer's length; out: what the kernel filled), info
// at 8 (the buffer).
type infoAttr struct {
	bpfFD   uint32
	infoLen uint32
	info    unsafe.Pointer
}

// progInfo is struct bpf_prog_info up to and including name, 80 bytes: type at
// 0, id at 4, tag at 8, name at 64. The kernel fills only the length it is
// given, and the fields that ask for buffers (the lengths and pointers) stay
// 0, so it copies nothing else.
type progInfo struct {
	typ             uint32
	id              uint32
	tag             [tagSize]byte
	jitedProgLen    uint32
	xlatedProgLen   uint32
	jitedProgInsns  uint64
	xlatedProgInsns uint64
	loadTime        uint64
	createdByUID    uint32
	nrMapIDs        uint32
	mapIDs          uint64
	name            [nameLen]byte
}

// The sizes the kernel is given; the tests pin them, and so does the build.
const (
	queryAttrSize = 64
	getIDAttrSize = 16
	infoAttrSize  = 16
	progInfoSize  = 80
)

var (
	_ [queryAttrSize - unsafe.Sizeof(queryAttr{})]byte
	_ [unsafe.Sizeof(queryAttr{}) - queryAttrSize]byte
	_ [getIDAttrSize - unsafe.Sizeof(getIDAttr{})]byte
	_ [unsafe.Sizeof(getIDAttr{}) - getIDAttrSize]byte
	_ [infoAttrSize - unsafe.Sizeof(infoAttr{})]byte
	_ [unsafe.Sizeof(infoAttr{}) - infoAttrSize]byte
	_ [progInfoSize - unsafe.Sizeof(progInfo{})]byte
	_ [unsafe.Sizeof(progInfo{}) - progInfoSize]byte
)

// maxPrograms is the room the query gives for ids in one direction. systemd
// attaches one firewall program per direction; a count above it is refused as
// a short answer.
const maxPrograms = 16

// cgroupMount is where the cgroup2 hierarchy is mounted.
const cgroupMount = "/sys/fs/cgroup"

// openFlags are the flags the cgroup directory is opened with.
const openFlags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC

// sys is the kernel boundary of the query: each method is one system call,
// so tests feed a fake and no test makes a real bpf call.
type sys interface {
	open(path string, flags int) (int, error)
	fstatfsType(fd int) (int64, error)
	bpf(cmd int, attr unsafe.Pointer, size uintptr) (int, error)
	close(fd int) error
}

// kernel is the real sys.
type kernel struct{}

func (kernel) open(p string, flags int) (int, error) { return unix.Open(p, flags, 0) }

func (kernel) fstatfsType(fd int) (int64, error) {
	var st unix.Statfs_t
	if err := unix.Fstatfs(fd, &st); err != nil {
		return 0, err
	}
	return int64(st.Type), nil
}

func (kernel) bpf(cmd int, attr unsafe.Pointer, size uintptr) (int, error) {
	r, _, e := unix.Syscall(unix.SYS_BPF, uintptr(cmd), uintptr(attr), size)
	if e != 0 {
		return 0, e
	}
	return int(r), nil
}

func (kernel) close(fd int) error { return unix.Close(fd) }

// query asks the kernel, through s, which programs are attached to the cgroup2
// directory dir for ingress and egress, and checks the answer.
func query(s sys, dir string) (Cgroup, error) {
	if !cleanCgroup(dir) || !strings.HasPrefix(dir, cgroupMount+"/") {
		return Cgroup{}, refuse("the cgroup directory %s is not a plain path under %s", field(dir), cgroupMount)
	}
	fd, err := s.open(dir, openFlags)
	if err != nil {
		return Cgroup{}, fmt.Errorf("%w: opening the cgroup directory %s: %s: %w", ErrRefused, field(dir), errnoText(err), err)
	}
	defer s.close(fd)
	magic, err := s.fstatfsType(fd)
	if err != nil {
		return Cgroup{}, fmt.Errorf("%w: statfs of the cgroup directory: %s: %w", ErrRefused, errnoText(err), err)
	}
	if magic != cgroup2Magic {
		return Cgroup{}, refuse("the cgroup directory %s is not on cgroup2 (filesystem type 0x%x)", field(dir), magic)
	}
	var cg Cgroup
	if cg.Ingress, err = queryDirection(s, fd, attachIngress, "ingress"); err != nil {
		return Cgroup{}, err
	}
	if cg.Egress, err = queryDirection(s, fd, attachEgress, "egress"); err != nil {
		return Cgroup{}, err
	}
	return cg, nil
}

// queryDirection runs one BPF_PROG_QUERY and reads each program it names.
func queryDirection(s sys, fd int, attach uint32, dir string) (Attached, error) {
	ids := make([]uint32, maxPrograms)
	attr := queryAttr{targetFD: uint32(fd), attachType: attach, progIDs: unsafe.Pointer(&ids[0]), progCnt: maxPrograms}
	_, err := s.bpf(cmdProgQuery, unsafe.Pointer(&attr), unsafe.Sizeof(attr))
	runtime.KeepAlive(ids)
	if errors.Is(err, unix.ENOSPC) {
		return Attached{}, refuse("the %s query is a short answer: more than %d programs", dir, maxPrograms)
	}
	if err != nil {
		return Attached{}, fmt.Errorf("%w: the %s query: %s: %w", ErrRefused, dir, errnoText(err), err)
	}
	if attr.progCnt > maxPrograms {
		return Attached{}, refuse("the %s query is a short answer: a count of %d for room of %d", dir, attr.progCnt, maxPrograms)
	}
	got := Attached{Flags: attr.attachFlags}
	for _, id := range ids[:attr.progCnt] {
		p, err := readProgram(s, id, dir)
		if err != nil {
			return Attached{}, err
		}
		got.Programs = append(got.Programs, p)
	}
	if err := checkDirection(dir, got); err != nil {
		return Attached{}, err
	}
	return got, nil
}

// readProgram opens the program by id and reads its type, tag and name.
func readProgram(s sys, id uint32, dir string) (Program, error) {
	if id == 0 {
		return Program{}, refuse("the %s query named program id 0", dir)
	}
	getID := getIDAttr{progID: id}
	pfd, err := s.bpf(cmdProgGetFDByID, unsafe.Pointer(&getID), unsafe.Sizeof(getID))
	if err != nil {
		return Program{}, fmt.Errorf("%w: opening the %s program %d: %s: %w", ErrRefused, dir, id, errnoText(err), err)
	}
	defer s.close(pfd)
	var info progInfo
	attr := infoAttr{bpfFD: uint32(pfd), infoLen: progInfoSize, info: unsafe.Pointer(&info)}
	_, err = s.bpf(cmdObjGetInfo, unsafe.Pointer(&attr), unsafe.Sizeof(attr))
	runtime.KeepAlive(&info)
	if err != nil {
		return Program{}, fmt.Errorf("%w: reading the %s program %d: %s: %w", ErrRefused, dir, id, errnoText(err), err)
	}
	if attr.infoLen < progInfoSize {
		return Program{}, refuse("the %s program %d is a short answer: %d bytes of information, not %d", dir, id, attr.infoLen, progInfoSize)
	}
	if info.id != id {
		return Program{}, refuse("the %s program %d reads as program %d", dir, id, info.id)
	}
	name := info.name[:]
	if i := bytes.IndexByte(name, 0); i >= 0 {
		name = name[:i]
	}
	return Program{ID: id, Type: info.typ, Tag: info.tag, Name: string(name)}, nil
}

// errnoText names the error numbers the proof expects to see refused, and
// says what each most likely means.
func errnoText(err error) string {
	switch {
	case errors.Is(err, unix.EPERM):
		return "EPERM (the query needs root: CAP_SYS_ADMIN, or CAP_BPF and CAP_NET_ADMIN)"
	case errors.Is(err, unix.EINVAL):
		return "EINVAL (the kernel does not accept the request's layout or attach type)"
	case errors.Is(err, unix.ENOSYS):
		return "ENOSYS (no bpf system call: the kernel lacks it, or a filter refuses it)"
	}
	var e unix.Errno
	if errors.As(err, &e) {
		if n := unix.ErrnoName(e); n != "" {
			return n
		}
		return "errno " + strconv.Itoa(int(e))
	}
	return "error"
}

// systemctlPath is the systemctl System runs when its Systemctl is empty.
const systemctlPath = "/usr/bin/systemctl"

// System is the Source of the running host: systemctl show of the system
// manager, /proc and the kernel. It must run as root (the query needs it).
type System struct {
	// Systemctl is the absolute path of systemctl; empty is /usr/bin/systemctl.
	Systemctl string
	// Deadline, when it is set, bounds all the reads of a proof together: no
	// systemctl call runs past it, and none, nor a kernel query, begins once
	// it has passed. The zero value bounds each systemctl call by
	// systemd.MaxCall alone.
	Deadline time.Time
}

// errDeadline is the failure of a read that would begin after System.Deadline.
var errDeadline = errors.New("the deadline of the proof has passed")

// now is the clock of the deadline; a test replaces it.
var now = time.Now

// expired reports whether the deadline is set and has passed.
func (s System) expired() bool { return !s.Deadline.IsZero() && !now().Before(s.Deadline) }

// Show runs systemctl --system show --property=ShowProperties -- UNIT with a
// fixed locale and no other environment, bounded in time and output.
func (s System) Show(unitID string) (string, error) {
	return s.show(ShowProperties, unitID)
}

// ShowSlice runs systemctl --system show --property=SliceProperties -- SLICE
// as Show does.
func (s System) ShowSlice(slice string) (string, error) {
	return s.show(SliceProperties, slice)
}

func (s System) show(properties, name string) (string, error) {
	exe := s.Systemctl
	if exe == "" {
		exe = systemctlPath
	}
	if !path.IsAbs(exe) {
		return "", errors.New("systemctl path is not absolute")
	}
	if s.expired() {
		return "", errDeadline
	}
	deadline := now().Add(systemd.MaxCall)
	if !s.Deadline.IsZero() && s.Deadline.Before(deadline) {
		deadline = s.Deadline
	}
	args := []string{"--system", "show", "--property=" + properties, "--", name}
	return systemd.Run(exe, args, deadline, []string{"LANG=C", "LC_ALL=C"}, MaxShow)
}

// maxProcCgroup bounds the /proc/PID/cgroup text read.
const maxProcCgroup = 4096

// ProcCgroup reads /proc/PID/cgroup, at most maxProcCgroup bytes.
func (System) ProcCgroup(pid int) (string, error) {
	f, err := os.Open("/proc/" + strconv.Itoa(pid) + "/cgroup")
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxProcCgroup+1))
	if err != nil {
		return "", err
	}
	if len(b) > maxProcCgroup {
		return "", errors.New("cgroup file excessive")
	}
	return string(b), nil
}

// Query asks the kernel for the programs attached to the control group's
// directory under the cgroup2 mount.
func (s System) Query(controlGroup string) (Cgroup, error) {
	if !cleanCgroup(controlGroup) {
		return Cgroup{}, refuse("the ControlGroup %s is not a plain cgroup path", field(controlGroup))
	}
	if s.expired() {
		return Cgroup{}, errDeadline
	}
	return query(kernel{}, cgroupMount+controlGroup)
}
