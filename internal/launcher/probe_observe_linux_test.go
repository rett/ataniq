package launcher

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/pidfd"
	"ataniq/internal/systemd"
)

// Only this test process supplies real process records. No child or socket.
func ownProbeTarget(t *testing.T) probeTarget {
	t.Helper()
	pid := os.Getpid()
	process, err := pidfd.Open(pid)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { process.Close() })
	stat, err := pidfd.ReadStat(pid)
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Open("/proc/self/exe")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { exe.Close() })
	h := sha256.New()
	if _, err := io.Copy(h, exe); err != nil {
		t.Fatal(err)
	}
	if _, err := exe.Seek(17, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	return probeTarget{process, exe, pid, stat.Start, fmt.Sprintf("%x", h.Sum(nil))}
}

func checkProbeFiles(t *testing.T, target probeTarget) {
	t.Helper()
	if _, err := target.process.Stat(); err != nil {
		t.Fatal("closed borrowed pidfd", err)
	}
	if gone, err := pidfd.Exited(target.process); gone || err != nil {
		t.Fatal("lost borrowed pidfd", err)
	}
	if pos, err := target.executable.Seek(0, io.SeekCurrent); err != nil || pos != 17 {
		t.Fatal("lost or moved borrowed executable", pos, err)
	}
}

func TestProbeObservation(t *testing.T) {
	target := ownProbeTarget(t)
	got, err := observeProbe(t.Context(), target)
	if err != nil {
		t.Fatal(err)
	}
	checkProbeFiles(t, target)
	boot, err := pidfd.BootID()
	if err != nil {
		t.Fatal(err)
	}
	exe, err := target.executable.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if got.pid != os.Getpid() || got.startTicks != target.startTicks || got.boot != boot ||
		got.executable != systemd.IdentityOf(exe) || got.digest != target.digest {
		t.Fatal("process or image identity differs")
	}
	groups, err := os.Getgroups()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, id := range groups {
		ids = append(ids, strconv.Itoa(id))
	}
	if got.credentials != (probeCredentials{uint32(os.Geteuid()), uint32(os.Getegid()), strings.Join(ids, " ")}) {
		t.Fatal("credentials differ")
	}
	ns := got.namespaces
	for name, inode := range map[string]uint64{
		"user": ns.user, "mnt": ns.mount, "pid": ns.pid, "ipc": ns.ipc,
		"uts": ns.uts, "cgroup": ns.cgroup, "net": ns.net, "time": ns.time,
	} {
		link, err := os.Readlink("/proc/self/ns/" + name)
		if err != nil || link != fmt.Sprintf("%s:[%d]", name, inode) {
			t.Errorf("namespace %s differs: %v", name, err)
		}
	}
	record, err := os.ReadFile("/proc/self/cgroup")
	if err != nil || string(record) != "0::"+got.groupPath+"\n" {
		t.Fatal("group membership differs", err)
	}
	group, err := os.Stat("/sys/fs/cgroup" + got.groupPath)
	if err != nil || got.group != systemd.IdentityOf(group) {
		t.Fatal("group identity differs", err)
	}
}

func TestProbeObservationRefuses(t *testing.T) {
	target := ownProbeTarget(t)
	// A byte-for-byte copy satisfies the digest but has a different inode.
	other, err := os.CreateTemp(t.TempDir(), "copy")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if _, err := io.Copy(other, io.NewSectionReader(target.executable, 0, maxExeBytes)); err != nil {
		t.Fatal(err)
	}
	if err := other.Chmod(0700); err != nil {
		t.Fatal(err)
	}
	closed, err := os.Open("/proc/self/exe")
	if err != nil {
		t.Fatal(err)
	}
	closed.Close()
	threadFD, err := unix.PidfdOpen(target.pid, unix.PIDFD_THREAD)
	if err != nil {
		t.Fatal(err)
	}
	thread := os.NewFile(uintptr(threadFD), "leader-thread")
	defer thread.Close()
	for name, change := range map[string]func(*probeTarget){
		"missing pidfd":      func(p *probeTarget) { p.process = nil },
		"closed pidfd":       func(p *probeTarget) { p.process = closed },
		"ordinary fd":        func(p *probeTarget) { p.process = target.executable },
		"thread pidfd":       func(p *probeTarget) { p.process = thread },
		"missing executable": func(p *probeTarget) { p.executable = nil },
		"closed executable":  func(p *probeTarget) { p.executable = closed },
		"wrong inode":        func(p *probeTarget) { p.executable = other },
		"wrong pid":          func(p *probeTarget) { p.pid++ },
		"missing pid":        func(p *probeTarget) { p.pid = 0 },
		"wrong start":        func(p *probeTarget) { p.startTicks++ },
		"missing start":      func(p *probeTarget) { p.startTicks = 0 },
		"wrong digest":       func(p *probeTarget) { p.digest = strings.Repeat("a", 64) },
		"missing digest":     func(p *probeTarget) { p.digest = "" },
	} {
		t.Run(name, func(t *testing.T) {
			bad := target
			change(&bad)
			if got, err := observeProbe(t.Context(), bad); err == nil || got != (probeObservation{}) {
				t.Fatal("invalid target produced evidence")
			}
			checkProbeFiles(t, target)
		})
	}
}

func TestProbeObservationUnstable(t *testing.T) {
	target := ownProbeTarget(t)
	dir, err := probeDirectory("/proc/"+strconv.Itoa(target.pid), unix.PROC_SUPER_MAGIC)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(dir)
	first, err := target.sample(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Change only the saved first sample. The recheck must read the real
	// records again, without changing any property of the test process.
	for name, change := range map[string]func(*probeSample){
		"credential": func(s *probeSample) { s.credentials.uid++ },
		"namespace":  func(s *probeSample) { s.namespaces.net++ },
		"group":      func(s *probeSample) { s.group.Inode++ },
		"image":      func(s *probeSample) { s.executable.Inode++ },
	} {
		t.Run(name, func(t *testing.T) {
			stale := first
			change(&stale)
			if got, err := target.measure(t.Context(), dir, stale); err == nil || got != (probeObservation{}) {
				t.Fatal("accepted inconsistent samples")
			}
			checkProbeFiles(t, target)
		})
	}
}

// Cancel synchronously at a checkpoint after entry, without a timer race.
type probeCancelContext struct {
	context.Context
	cancel context.CancelFunc
	checks int
}

func (c *probeCancelContext) Err() error {
	c.checks++
	if c.checks == 3 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestProbeObservationCancellation(t *testing.T) {
	target := ownProbeTarget(t)
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	expired, stop := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer stop()
	parent, abort := context.WithCancel(t.Context())
	defer abort()
	during := &probeCancelContext{Context: parent, cancel: abort}
	for _, ctx := range []context.Context{cancelled, expired, during} {
		if got, err := observeProbe(ctx, target); !errors.Is(err, ctx.Err()) || got != (probeObservation{}) {
			t.Fatal("unexpected result after cancellation", err)
		}
		checkProbeFiles(t, target)
	}
}

// An observed process runs or sleeps. A stopped, traced, dying, parked or idle
// task is refused, and so is a state that is not one letter.
func TestProbeObservationStates(t *testing.T) {
	for _, state := range []string{"R", "S", "D"} {
		if !probeStateOK(state) {
			t.Errorf("refused state %q", state)
		}
	}
	for _, state := range []string{"T", "t", "P", "I", "X", "Z", "", "RS", "SS", "R ", "r"} {
		if probeStateOK(state) {
			t.Errorf("accepted state %q", state)
		}
	}
}

func TestProbeObservationRecords(t *testing.T) {
	const status = "Pid:\t7\nTgid:\t7\nTracerPid:\t0\nUid:\t1\t1\t1\t1\nGid:\t2\t2\t2\t2\nGroups:\t3 4 \n"
	if got, err := probeStatus(status, 7); err != nil || got != (probeCredentials{1, 2, "3 4"}) {
		t.Fatal(got, err)
	}
	for _, bad := range []string{
		status + "Uid:\t1\t1\t1\t1\n",
		strings.Replace(status, "Tgid:\t7", "Tgid:\t8", 1),
		strings.Replace(status, "Uid:", "Absent:", 1),
		strings.Replace(status, "1\t1", "1\t3", 1),
		strings.Replace(status, "2\t2", "2", 1),
		strings.Replace(status, "3 4", "4294967296", 1),
		// A tracer's pid, the line missing, the line twice, an empty value,
		// two values, a value that is not the plain zero, a space for the tab.
		strings.Replace(status, "TracerPid:\t0", "TracerPid:\t4242", 1),
		strings.Replace(status, "TracerPid:\t0\n", "", 1),
		status + "TracerPid:\t0\n",
		strings.Replace(status, "TracerPid:\t0", "TracerPid:\t", 1),
		strings.Replace(status, "TracerPid:\t0", "TracerPid:\t0 0", 1),
		strings.Replace(status, "TracerPid:\t0", "TracerPid:\t00", 1),
		strings.Replace(status, "TracerPid:\t0", "TracerPid: 0", 1),
	} {
		if _, err := probeStatus(bad, 7); err == nil {
			t.Error("accepted inconsistent credentials")
		}
	}
	for _, bad := range []string{"", "0::/a", "0::/a\n0::/b\n", "0::/a/../b\n", "0::/a (deleted)\n", "1:x:/a\n", "0::/a\x00\n"} {
		if _, err := probeCgroup(bad); err == nil {
			t.Errorf("accepted cgroup %q", bad)
		}
	}
	fd, err := unix.Open("/proc/self", unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	if _, err := probeRecord(fd, "status", 8); err == nil {
		t.Fatal("accepted truncated status")
	}
}
