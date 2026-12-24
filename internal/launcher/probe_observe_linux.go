package launcher

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/peercred"
	"ataniq/internal/pidfd"
	"ataniq/internal/systemd"
)

// The supervisor must supply these independently of the probe and connector.
// Both files are borrowed for the call. The executable must already have
// passed the launcher's trust root and build checks.
type probeTarget struct {
	process, executable *os.File
	pid                 int
	startTicks          uint64
	digest              string
}

type probeCredentials struct {
	uid, gid uint32 // real, effective, saved and filesystem IDs must agree
	groups   string // supplementary IDs in kernel order
}

type probeNamespaces struct {
	user, mount, pid, ipc, uts, cgroup, net, time uint64
}

type probeSample struct {
	pid         int
	startTicks  uint64
	boot        string
	executable  systemd.FileIdentity
	credentials probeCredentials
	namespaces  probeNamespaces
	groupPath   string
	group       systemd.FileIdentity
}

type probeObservation struct {
	probeSample
	digest string
}

var errProbeObservation = errors.New("launcher: incomplete or inconsistent probe identity")

// observeProbe samples the leader in the launcher's view of procfs and the
// unified hierarchy. It assumes trusted host mounts and namespace mappings.
// Matching samples cannot exclude changes between reads or after return.
// Each sample shows that no tracer was attached and that the process was not
// stopped at the moment of that sample. This says nothing about the time
// between the samples or after the return.
// In particular a pidfd survives exec. This establishes no child lineage,
// exec generation, inside path, pasta binding, unit invocation, confinement
// or continuous supervision. It issues no pin and authorizes no handoff.
// IDs and cgroup membership describe the leader only. No thread walk
// or check of the workload policy is performed here.
func observeProbe(ctx context.Context, target probeTarget) (probeObservation, error) {
	var zero probeObservation
	if ctx == nil || target.process == nil || target.executable == nil ||
		target.pid <= 0 || target.pid >= 1<<22 || target.startTicks == 0 ||
		!isLowerHex(target.digest, 64) || strings.Trim(target.digest, "0") == "" {
		return zero, errProbeObservation
	}
	if err := probeContext(ctx); err != nil {
		return zero, err
	}
	pin, err := duplicateProbeProcess(target.process)
	if err != nil {
		return zero, err
	}
	defer pin.Close()
	if !liveProbe(pin, target.pid) {
		return zero, errProbeObservation
	}

	// Resolve the number once. A stale proc directory must fail the reads
	// even if the same numeric PID is allocated again.
	dir, err := probeDirectory("/proc/"+strconv.Itoa(target.pid), unix.PROC_SUPER_MAGIC)
	if err != nil {
		return zero, err
	}
	defer unix.Close(dir)
	if !liveProbe(pin, target.pid) {
		return zero, errProbeObservation
	}
	first, err := target.sample(dir)
	if err != nil {
		return zero, err
	}
	got, err := target.measure(ctx, dir, first)
	if err != nil {
		return zero, err
	}
	if !liveProbe(pin, target.pid) {
		return zero, errProbeObservation
	}
	if err := probeContext(ctx); err != nil {
		return zero, err
	}
	return got, nil
}

// Bracket the potentially long image read with complete samples, including
// fresh lookups of exe. Hash the process image through its own descriptor.
// hashExe bounds the read and uses ReadAt, leaving borrowed offsets alone.
// Cancellation cannot interrupt a kernel read, so discard any late result.
func (t probeTarget) measure(ctx context.Context, dir int, first probeSample) (probeObservation, error) {
	var zero probeObservation
	if err := probeContext(ctx); err != nil {
		return zero, err
	}
	fd, err := unix.Openat(dir, "exe", unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return zero, err
	}
	exe := os.NewFile(uintptr(fd), "probe-exe")
	defer exe.Close()
	actual, err := exe.Stat()
	if err != nil || systemd.IdentityOf(actual) != first.executable {
		return zero, errProbeObservation
	}
	digest, err := hashExe(exe)
	if err != nil || digest != t.digest {
		return zero, errProbeObservation
	}
	if err := probeContext(ctx); err != nil {
		return zero, err
	}
	pinned, err := hashExe(t.executable)
	if err != nil || pinned != digest {
		return zero, errProbeObservation
	}
	last, err := t.sample(dir)
	if err != nil || first != last {
		return zero, errProbeObservation
	}
	return probeObservation{last, digest}, nil
}

func probeContext(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	return nil
}

// Duplicate under Control so a concurrent Close cannot recycle the number
// under the fdinfo lookup or poll. Leave the shared file status flags alone.
func duplicateProbeProcess(f *os.File) (*os.File, error) {
	raw, err := f.SyscallConn()
	if err != nil {
		return nil, err
	}
	var fd int
	var dupErr error
	if err := raw.Control(func(n uintptr) {
		fd, dupErr = unix.FcntlInt(n, unix.F_DUPFD_CLOEXEC, 3)
	}); err != nil {
		return nil, err
	}
	if dupErr != nil {
		return nil, dupErr
	}
	return os.NewFile(uintptr(fd), "probe-pidfd"), nil
}

func liveProbe(pin *os.File, pid int) bool {
	fd := pin.Fd()
	var fs unix.Statfs_t
	flags, err := unix.FcntlInt(fd, unix.F_GETFL, 0)
	if err != nil || flags&unix.PIDFD_THREAD != 0 ||
		unix.Fstatfs(int(fd), &fs) != nil || fs.Type != unix.PID_FS_MAGIC {
		return false
	}
	got, err := peercred.PidfdPID(int(fd))
	if err != nil || got != pid {
		return false
	}
	exited, err := pidfd.Exited(pin)
	return err == nil && !exited
}

func probeDirectory(name string, magic int64) (int, error) {
	fd, err := unix.Openat2(unix.AT_FDCWD, name, &unix.OpenHow{
		Flags:   unix.O_DIRECTORY | unix.O_PATH | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_NO_SYMLINKS,
	})
	if err != nil {
		return -1, err
	}
	var fs unix.Statfs_t
	if unix.Fstatfs(fd, &fs) != nil || int64(fs.Type) != magic {
		unix.Close(fd)
		return -1, errProbeObservation
	}
	return fd, nil
}

func probeRecord(dir int, name string, limit int64) (string, error) {
	fd, err := unix.Openat(dir, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return "", err
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(b) == 0 || int64(len(b)) > limit || b[len(b)-1] != '\n' {
		return "", errProbeObservation
	}
	return string(b), nil
}

func (t probeTarget) sample(dir int) (probeSample, error) {
	var zero, got probeSample
	stat, err := probeRecord(dir, "stat", 8192)
	number, _, ok := strings.Cut(stat, " (")
	if err != nil || !ok {
		return zero, errProbeObservation
	}
	got.pid, err = strconv.Atoi(number)
	if err != nil || got.pid != t.pid {
		return zero, errProbeObservation
	}
	s, err := pidfd.ParseStat(stat)
	if err != nil || s.Start != t.startTicks || !probeStateOK(s.State) {
		return zero, errProbeObservation
	}
	got.startTicks = s.Start
	got.boot, err = pidfd.BootID()
	if err != nil || got.boot == "00000000-0000-0000-0000-000000000000" {
		return zero, errProbeObservation
	}

	// Only exe and the fixed namespace entries are proc magic links.
	fd, err := unix.Openat(dir, "exe", unix.O_PATH|unix.O_CLOEXEC, 0)
	if err != nil {
		return zero, err
	}
	exe := os.NewFile(uintptr(fd), "probe-exe")
	defer exe.Close()
	trusted, err := t.executable.Stat()
	if err != nil || !trusted.Mode().IsRegular() || trusted.Mode().Perm()&0111 == 0 ||
		trusted.Size() <= 0 || trusted.Size() > maxExeBytes {
		return zero, errProbeObservation
	}
	actual, err := exe.Stat()
	if err != nil || !os.SameFile(trusted, actual) || actual.Size() != trusted.Size() {
		return zero, errProbeObservation
	}
	got.executable = systemd.IdentityOf(actual)
	if got.executable.Device == 0 || got.executable.Inode == 0 {
		return zero, errProbeObservation
	}

	status, err := probeRecord(dir, "status", 1<<20)
	if err != nil {
		return zero, err
	}
	got.credentials, err = probeStatus(status, t.pid)
	if err != nil {
		return zero, err
	}
	got.namespaces, err = readProbeNamespaces(dir)
	if err != nil {
		return zero, err
	}
	record, err := probeRecord(dir, "cgroup", 4096)
	if err != nil {
		return zero, err
	}
	got.groupPath, err = probeCgroup(record)
	if err != nil {
		return zero, err
	}
	group, err := probeDirectory("/sys/fs/cgroup"+got.groupPath, unix.CGROUP2_SUPER_MAGIC)
	if err != nil {
		return zero, err
	}
	f := os.NewFile(uintptr(group), "probe-cgroup")
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return zero, err
	}
	got.group = systemd.IdentityOf(info)
	if got.group.Device == 0 || got.group.Inode == 0 || got.group.UID == ^uint32(0) {
		return zero, errProbeObservation
	}
	return got, nil
}

// probeStateOK reports whether the process state of a stat record is one of a
// running or sleeping task: R, S or D. A stopped (T), traced (t), dying (X, Z),
// parked (P) or idle (I) task is not one an observation accepts.
func probeStateOK(state string) bool {
	return state == "R" || state == "S" || state == "D"
}

func probeCgroup(record string) (string, error) {
	p, err := peercred.ParseCgroup(record)
	if err != nil || record != "0::"+p+"\n" || path.Clean(p) != p ||
		strings.IndexFunc(p, func(r rune) bool { return r < ' ' || r == 127 }) >= 0 {
		return "", errProbeObservation
	}
	return p, nil
}

func probeStatus(status string, pid int) (probeCredentials, error) {
	var zero, got probeCredentials
	seen := make(map[string]bool)
	for line := range strings.SplitSeq(status, "\n") {
		key, value, _ := strings.Cut(line, ":")
		switch key {
		case "Pid", "Tgid", "TracerPid", "Uid", "Gid", "Groups":
		default:
			continue
		}
		if seen[key] || !strings.HasPrefix(value, "\t") {
			return zero, errProbeObservation
		}
		seen[key] = true
		if key == "TracerPid" {
			// Zero is the one value that says no process traces this one.
			if value != "\t0" {
				return zero, errProbeObservation
			}
			continue
		}
		fields := strings.Fields(value)
		if key == "Pid" || key == "Tgid" {
			if len(fields) != 1 || fields[0] != strconv.Itoa(pid) {
				return zero, errProbeObservation
			}
			continue
		}
		if key == "Groups" {
			for _, field := range fields {
				if _, err := probeID(field); err != nil {
					return zero, err
				}
			}
			got.groups = strings.Join(fields, " ")
			continue
		}
		if len(fields) != 4 {
			return zero, errProbeObservation
		}
		for _, field := range fields[1:] {
			if field != fields[0] {
				return zero, errProbeObservation
			}
		}
		id, err := probeID(fields[0])
		if err != nil {
			return zero, err
		}
		if key == "Uid" {
			got.uid = id
		} else {
			got.gid = id
		}
	}
	if len(seen) != 6 {
		return zero, errProbeObservation
	}
	return got, nil
}

func probeID(field string) (uint32, error) {
	id, err := strconv.ParseUint(field, 10, 32)
	if err != nil || id == 1<<32-1 || strconv.FormatUint(id, 10) != field {
		return 0, errProbeObservation
	}
	return uint32(id), nil
}

func readProbeNamespaces(dir int) (probeNamespaces, error) {
	var ns probeNamespaces
	nsDir, err := unix.Openat(dir, "ns", unix.O_DIRECTORY|unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return ns, err
	}
	defer unix.Close(nsDir)
	seen := make(map[uint64]bool)
	for name, dst := range map[string]*uint64{
		"user": &ns.user, "mnt": &ns.mount, "pid": &ns.pid, "ipc": &ns.ipc,
		"uts": &ns.uts, "cgroup": &ns.cgroup, "net": &ns.net, "time": &ns.time,
	} {
		fd, err := unix.Openat(nsDir, name, unix.O_PATH|unix.O_CLOEXEC, 0)
		if err != nil {
			return probeNamespaces{}, err
		}
		// Keep all eight namespaces pinned until their identities are read.
		defer unix.Close(fd)
		var fs unix.Statfs_t
		var st unix.Stat_t
		if unix.Fstatfs(fd, &fs) != nil || fs.Type != unix.NSFS_MAGIC ||
			unix.Fstat(fd, &st) != nil || st.Ino == 0 || seen[st.Ino] {
			return probeNamespaces{}, errProbeObservation
		}
		seen[st.Ino] = true
		*dst = st.Ino
	}
	return ns, nil
}
