//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/hostlayout"
	"ataniq/internal/launchhandoff"
)

// testSecret is the marker secret of the handoff tests: 32 obvious bytes.
var testSecret = [launchhandoff.SecretSize]byte([]byte("marker secret of the holder test"))

// openPTY opens a pseudo-terminal pair of the test's own, from /dev/ptmx; both
// ends are closed by the cleanup if the test has not closed them.
func openPTY(t *testing.T) (master, slave *os.File) {
	t.Helper()
	mfd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatalf("open /dev/ptmx: %v", err)
	}
	if err := unix.IoctlSetPointerInt(mfd, unix.TIOCSPTLCK, 0); err != nil {
		unix.Close(mfd)
		t.Fatal(err)
	}
	n, err := unix.IoctlGetInt(mfd, unix.TIOCGPTN)
	if err != nil {
		unix.Close(mfd)
		t.Fatal(err)
	}
	sfd, err := unix.Open(fmt.Sprintf("/dev/pts/%d", n), unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		unix.Close(mfd)
		t.Fatal(err)
	}
	master, slave = os.NewFile(uintptr(mfd), "master"), os.NewFile(uintptr(sfd), "slave")
	t.Cleanup(func() { master.Close(); slave.Close() })
	return master, slave
}

// carrierRig is the launcher's side of the carrier, which a test plays: its
// end of a pair, and the carrier seam that gives the holder a duplicate of the
// other end. The test's own copy of the holder's end is closed when the rig is
// made, so the duplicate is the only one.
type carrierRig struct {
	t        *testing.T
	launcher *os.File
	holder   *os.File
	taken    int
}

func newCarrierRig(t *testing.T) *carrierRig {
	t.Helper()
	l, h, err := launchhandoff.Pair()
	if err != nil {
		t.Fatal(err)
	}
	r := &carrierRig{t: t, launcher: l, holder: h}
	t.Cleanup(func() { r.launcher.Close(); r.closeHolder() })
	return r
}

// closeHolder closes the test's copy of the holder's end.
func (r *carrierRig) closeHolder() {
	if r.holder != nil {
		r.holder.Close()
		r.holder = nil
	}
}

// carrier is the seam: a close-on-exec duplicate of the holder's end, after
// which the test's copy is closed.
func (r *carrierRig) carrier() (int, error) {
	r.taken++
	if r.holder == nil {
		return -1, errors.New("the carrier was taken twice")
	}
	fd, err := unix.FcntlInt(r.holder.Fd(), unix.F_DUPFD_CLOEXEC, 3)
	r.closeHolder()
	return fd, err
}

// sendRaw sends one message on the launcher's end: data and, when fds are
// given, one SCM_RIGHTS message carrying them.
func (r *carrierRig) sendRaw(data []byte, fds ...int) {
	r.t.Helper()
	var oob []byte
	if len(fds) > 0 {
		oob = unix.UnixRights(fds...)
	}
	rc, err := r.launcher.SyscallConn()
	if err != nil {
		r.t.Fatal(err)
	}
	var serr error
	if err := rc.Control(func(fd uintptr) { serr = unix.Sendmsg(int(fd), data, oob, nil, unix.MSG_NOSIGNAL) }); err != nil {
		r.t.Fatal(err)
	}
	if serr != nil {
		r.t.Fatal(serr)
	}
}

// awaitReady requires the ready message on the launcher's end.
func (r *carrierRig) awaitReady() {
	r.t.Helper()
	if err := launchhandoff.AwaitReady(r.launcher, 10*time.Second); err != nil {
		r.t.Fatalf("no ready message: %v", err)
	}
}

// noReady requires that no ready message was sent: once every copy of the
// holder's end is closed, the launcher's end reads end of file, or the ready
// that was queued.
func (r *carrierRig) noReady() {
	r.t.Helper()
	r.closeHolder()
	if err := launchhandoff.AwaitReady(r.launcher, 10*time.Second); err == nil {
		r.t.Error("the launcher's end received a ready message")
	}
}

// handoffDeps are deps whose carrier is the rig's and whose floor is in a proc
// root of the test's own, holding scope.
func handoffDeps(t *testing.T, r *carrierRig, scope []byte) deps {
	t.Helper()
	proc := t.TempDir()
	if scope != nil {
		dir := filepath.Join(proc, filepath.Dir(ptraceScopeFile))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(proc, ptraceScopeFile), scope, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return deps{procRoot: proc, managed: managedDeps{carrier: r.carrier, handoffWait: 10 * time.Second}}
}

// handoffResult is what a takeHandoff in a goroutine gave.
type handoffResult struct {
	h   *handoff
	bad *managedFault
}

func goHandoff(d deps) <-chan handoffResult {
	out := make(chan handoffResult, 1)
	go func() { h, bad := takeHandoff(d); out <- handoffResult{h, bad} }()
	return out
}

// TestManagedHandoff holds the cases of the handoff on the holder's side,
// called directly: its order, its floor and the refusal of every malformed
// message.
func TestManagedHandoff(t *testing.T) {
	t.Run("NotDumpableIsSetOff", func(t *testing.T) {
		var calls []bool
		if bad := makeNotDumpable(managedDeps{dumpable: func(on bool) error { calls = append(calls, on); return nil }}); bad != nil {
			t.Fatalf("refused: %v", bad)
		}
		if len(calls) != 1 || calls[0] {
			t.Errorf("dumpable calls %v, want one with false", calls)
		}
		bad := makeNotDumpable(managedDeps{dumpable: func(bool) error { return errors.New("no") }})
		if bad == nil || bad.code != codeLaunchHandoff {
			t.Errorf("a failing dumpable step gave %v, want %s", bad, codeLaunchHandoff)
		}
	})

	t.Run("PtraceScopeForm", func(t *testing.T) {
		for in, want := range map[string]int{"0": 0, "1\n": 1, "2": 2, "2\n": 2, "3": 3, "3\n": 3} {
			if got, ok := parsePtraceScope([]byte(in)); !ok || got != want {
				t.Errorf("%q gave %d %v, want %d", in, got, ok, want)
			}
		}
		for _, in := range []string{"", "\n", "4", "22", "2x", "2\n\n", " 2", "2 ", "-1", "02", "2\r\n"} {
			if _, ok := parsePtraceScope([]byte(in)); ok {
				t.Errorf("%q was read as a floor", in)
			}
		}
	})

	t.Run("FloorBelowTwoSendsNoReady", func(t *testing.T) {
		for _, scope := range []string{"0", "1", "1\n", "2x", "22", "", "missing"} {
			t.Run(fmt.Sprintf("%q", scope), func(t *testing.T) {
				r := newCarrierRig(t)
				var b []byte
				if scope != "missing" {
					b = []byte(scope)
				}
				h, bad := takeHandoff(handoffDeps(t, r, b))
				if h != nil || bad == nil || bad.code != codeLaunchHandoff {
					t.Fatalf("takeHandoff gave %v %v, want %s", h, bad, codeLaunchHandoff)
				}
				if r.taken != 0 {
					t.Error("the carrier was taken after the floor refused")
				}
				r.noReady()
			})
		}
	})

	t.Run("HandedOff", func(t *testing.T) {
		for _, scope := range []string{"2\n", "3"} {
			r := newCarrierRig(t)
			master, _ := openPTY(t)
			before := openFDs(t)
			res := goHandoff(handoffDeps(t, r, []byte(scope)))
			r.awaitReady()
			if err := launchhandoff.SendHandoff(r.launcher, &testSecret, master); err != nil {
				t.Fatal(err)
			}
			got := <-res
			if got.bad != nil {
				t.Fatalf("refused: %v", got.bad)
			}
			if got.h.secret != testSecret || got.h.master == nil {
				t.Fatalf("the handoff is not the secret and a master")
			}
			got.h.drop()
			if got.h.secret != ([launchhandoff.SecretSize]byte{}) || got.h.master != nil {
				t.Error("drop left the secret or the master")
			}
			// The carrier's duplicate and the received master are closed; the
			// test's copy of the holder's end went with the seam.
			if after := openFDs(t); after != before-1 {
				t.Errorf("descriptors: %d before, %d after, want %d", before, after, before-1)
			}
		}
	})

	t.Run("Refusals", func(t *testing.T) {
		cases := handoffFaults()
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				r := newCarrierRig(t)
				fds := c.descriptors(t)
				if c.closeFirst {
					r.launcher.Close()
				}
				before := openFDs(t)
				res := goHandoff(handoffDeps(t, r, []byte("2\n")))
				if !c.closeFirst {
					r.awaitReady()
					if c.closeAfter {
						r.launcher.Close()
						before--
					} else {
						r.sendRaw(c.data, fds...)
					}
				}
				got := <-res
				if got.h != nil || got.bad == nil || got.bad.code != codeLaunchHandoff {
					t.Fatalf("takeHandoff gave %v %v, want %s", got.h, got.bad, codeLaunchHandoff)
				}
				if s := got.bad.reason; strings.Contains(s, string(testSecret[:8])) || strings.Contains(s, fmt.Sprintf("%x", testSecret[:4])) {
					t.Errorf("the refusal holds the secret: %q", s)
				}
				// The test's copy of the holder's end went with the seam; the
				// rest of what the holder took or received is closed.
				if after := openFDs(t); after != before-1 {
					t.Errorf("descriptors: %d before, %d after, want %d", before, after, before-1)
				}
			})
		}
	})

	t.Run("NoHandoffInTime", func(t *testing.T) {
		r := newCarrierRig(t)
		d := handoffDeps(t, r, []byte("2\n"))
		d.managed.handoffWait = 20 * time.Millisecond
		res := goHandoff(d)
		r.awaitReady()
		// The test waits on the holder's return, not on a clock.
		if got := <-res; got.h != nil || got.bad == nil || got.bad.code != codeLaunchHandoff {
			t.Fatalf("takeHandoff gave %v %v, want %s", got.h, got.bad, codeLaunchHandoff)
		}
	})
}

// TestManagedStateFolder holds the rule of the state folder, checked directly:
// the launcher's empty state/ of the holder's own, mode 0700, and nothing else.
func TestManagedStateFolder(t *testing.T) {
	check := func(f *mfix) *managedFault {
		return checkStateFolder(f.root, hostlayout.Current(), launchPlace{inst16: f.inst16, stem: f.stem})
	}
	t.Run("EmptyAndPrivateAccepted", func(t *testing.T) {
		f := newMFix(t)
		if bad := check(f); bad != nil {
			t.Fatalf("refused: %v", bad)
		}
	})
	for _, c := range []struct {
		name string
		set  func(f *mfix)
	}{
		{"a file", func(f *mfix) { f.writeFile(filepath.Join(f.stateDir, "planted"), []byte("x"), 0o600) }},
		{"a folder", func(f *mfix) { mkdirMode(f.t, filepath.Join(f.stateDir, "planted"), 0o700) }},
		{"a symbolic link", func(f *mfix) {
			if err := os.Symlink("/nowhere", filepath.Join(f.stateDir, "planted")); err != nil {
				f.t.Fatal(err)
			}
		}},
		{"a role lock", func(f *mfix) { f.writeFile(filepath.Join(f.stateDir, "role.lock"), nil, 0o600) }},
		{"a state file", func(f *mfix) { f.writeFile(filepath.Join(f.stateDir, StateFileName), []byte("{}\n"), 0o600) }},
		{"mode 0750", func(f *mfix) { os.Chmod(f.stateDir, 0o750) }},
		{"mode 0500", func(f *mfix) { os.Chmod(f.stateDir, 0o500) }},
		{"a link to a folder", func(f *mfix) { f.linkInstead(f.stateDir) }},
		{"a file for the folder", func(f *mfix) {
			os.Remove(f.stateDir)
			f.writeFile(f.stateDir, nil, 0o600)
		}},
		{"missing", func(f *mfix) { os.Remove(f.stateDir) }},
		{"the launch folder group-writable", func(f *mfix) { os.Chmod(f.dir, 0o775) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newMFix(t)
			c.set(f)
			before := openFDs(t)
			bad := check(f)
			if bad == nil || bad.code != codeStateFolder {
				t.Fatalf("checkStateFolder gave %v, want %s", bad, codeStateFolder)
			}
			if strings.Contains(bad.reason, f.root) || strings.Contains(bad.reason, "planted") {
				t.Errorf("the refusal names a path: %q", bad.reason)
			}
			if after := openFDs(t); after != before {
				t.Errorf("descriptors: %d before, %d after", before, after)
			}
		})
	}
	t.Run("the judge", func(t *testing.T) {
		ok := unix.Stat_t{Mode: unix.S_IFDIR | 0o700, Uid: 5, Gid: 7}
		if rule := judgeStateFolder(&ok, 5, 7); rule != "" {
			t.Fatalf("a good state folder is refused: %s", rule)
		}
		for name, mod := range map[string]func(*unix.Stat_t){
			"another owner": func(s *unix.Stat_t) { s.Uid = 6 },
			"another group": func(s *unix.Stat_t) { s.Gid = 8 },
			"setgid":        func(s *unix.Stat_t) { s.Mode |= unix.S_ISGID },
			"a file":        func(s *unix.Stat_t) { s.Mode = unix.S_IFREG | 0o700 },
		} {
			st := ok
			mod(&st)
			if judgeStateFolder(&st, 5, 7) == "" {
				t.Errorf("%s is not refused", name)
			}
		}
	})
}

// handoffFault is one way the launcher's end of the carrier goes wrong.
type handoffFault struct {
	name string
	// closeFirst closes the launcher's end before the holder starts;
	// closeAfter closes it once the ready came, and sends nothing.
	closeFirst, closeAfter bool
	data                   []byte
	fds                    func(t *testing.T) []int
}

// descriptors are the descriptors the fault sends, made for the test.
func (c handoffFault) descriptors(t *testing.T) []int {
	if c.fds == nil {
		return nil
	}
	return c.fds(t)
}

// handoffFaults are the faults of the handoff every case refuses: an end
// closed before or after the ready, and every malformed message.
func handoffFaults() []handoffFault {
	msg := func(version byte, n int) []byte {
		b := make([]byte, n)
		b[0] = version
		copy(b[1:], testSecret[:])
		return b
	}
	pty := func(t *testing.T) int { m, _ := openPTY(t); return int(m.Fd()) }
	return []handoffFault{
		{name: "the launcher closed before the ready", closeFirst: true},
		{name: "the launcher read the ready and closed", closeAfter: true},
		{name: "32 data bytes", data: msg(1, 32), fds: func(t *testing.T) []int { return []int{pty(t)} }},
		{name: "34 data bytes", data: msg(1, 34), fds: func(t *testing.T) []int { return []int{pty(t)} }},
		{name: "version 2", data: msg(2, 33), fds: func(t *testing.T) []int { return []int{pty(t)} }},
		{name: "an all-zero secret", data: append([]byte{1}, make([]byte, 32)...), fds: func(t *testing.T) []int { return []int{pty(t)} }},
		{name: "two descriptors", data: msg(1, 33), fds: func(t *testing.T) []int { return []int{pty(t), pty(t)} }},
		{name: "a pipe for a master", data: msg(1, 33), fds: func(t *testing.T) []int {
			pr, pw, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { pr.Close(); pw.Close() })
			return []int{int(pr.Fd())}
		}},
		{name: "no descriptor", data: msg(1, 33), fds: func(*testing.T) []int { return nil }},
	}
}
