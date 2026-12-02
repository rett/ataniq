//go:build linux

package main

// The launcher's handoff on the holder's side (N7 5.3, "The holder, first thing
// in managed mode", and 5.4): the dumpable flag, the ptrace floor, the ready
// message and the handoff message, on the carrier the launcher gave as the
// holder unit's standard input. The order is fixed: the process is made
// non-dumpable first of all; the floor is read before anything is sent; the
// ready message goes only after both; the secret and the terminal come only
// after the ready. The secret is then in one array of the command and nowhere
// else: not in a file, the environment, an argument, an event, an error or a
// refusal.

import (
	"io"
	"os"
	"path"

	"golang.org/x/sys/unix"

	"ataniq/internal/launchhandoff"
)

const (
	// ptraceScopeFile is the ptrace floor's sysctl below the proc root.
	ptraceScopeFile = "sys/kernel/yama/ptrace_scope"
	// maxPtraceScope bounds the read of the floor.
	maxPtraceScope = 16
	// ptraceFloor is the least ptrace scope a managed holder accepts: attach
	// is root's alone (N4 1.3).
	ptraceFloor = 2
	// nullDevice is what descriptor 0 holds once the carrier is taken.
	nullDevice = "/dev/null"
)

// makeNotDumpable makes the process non-dumpable through the seam, or through
// prctl(PR_SET_DUMPABLE, 0). It writes nothing. A failure is launch-handoff.
func makeNotDumpable(m managedDeps) *managedFault {
	set := m.dumpable
	if set == nil {
		set = func(on bool) error {
			v := 0
			if on {
				v = 1
			}
			return unix.Prctl(unix.PR_SET_DUMPABLE, uintptr(v), 0, 0, 0)
		}
	}
	if err := set(false); err != nil {
		return fault(codeLaunchHandoff, "the process cannot be made non-dumpable; no ready message was sent")
	}
	return nil
}

// parsePtraceScope reads the floor in the launcher's form: one ASCII digit 0
// to 3, an optional LF, nothing else.
func parsePtraceScope(b []byte) (int, bool) {
	if len(b) == 2 && b[1] == '\n' {
		b = b[:1]
	}
	if len(b) != 1 || b[0] < '0' || b[0] > '3' {
		return 0, false
	}
	return int(b[0] - '0'), true
}

// readPtraceScope reads the ptrace floor below procRoot ("/proc" when empty),
// at most maxPtraceScope bytes.
func readPtraceScope(procRoot string) (int, bool) {
	if procRoot == "" {
		procRoot = "/proc"
	}
	fd, err := unix.Open(path.Join(procRoot, ptraceScopeFile), unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return 0, false
	}
	f := os.NewFile(uintptr(fd), "ptrace_scope")
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxPtraceScope+1))
	if err != nil || len(b) > maxPtraceScope {
		return 0, false
	}
	return parsePtraceScope(b)
}

// takeCarrier is the real carrier: a close-on-exec duplicate of descriptor 0,
// and the null device on descriptor 0 at once (N7 lead question 10).
func takeCarrier() (int, error) {
	fd, err := unix.FcntlInt(0, unix.F_DUPFD_CLOEXEC, 3)
	if err != nil {
		return -1, err
	}
	null, err := unix.Open(nullDevice, unix.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		unix.Close(fd)
		return -1, err
	}
	err = unix.Dup3(null, 0, 0)
	unix.Close(null)
	if err != nil {
		unix.Close(fd)
		return -1, err
	}
	return fd, nil
}

// handoff is what the launcher handed: the per-launch secret, in the one
// array the command keeps, and the terminal's master.
type handoff struct {
	secret [launchhandoff.SecretSize]byte
	master *os.File
}

// drop clears the secret and closes the master, if the handoff still owns it.
// It is the end of every refusal after the handoff.
func (h *handoff) drop() {
	clear(h.secret[:])
	if h.master != nil {
		h.master.Close()
		h.master = nil
	}
}

// takeHandoff is the handoff after the dumpable step (N7 5.3 steps 2 to 5): it
// reads the floor, takes the carrier, makes it non-blocking so that it takes a
// deadline, sends the ready message, and receives one handoff message within
// the wait. The carrier is closed when it returns, whatever the outcome. Every
// fault is launch-handoff, and its reason holds no byte of the messages.
func takeHandoff(d deps) (*handoff, *managedFault) {
	bad := func(rule string) (*handoff, *managedFault) {
		return nil, fault(codeLaunchHandoff, "%s", rule)
	}
	if scope, ok := readPtraceScope(d.procRoot); !ok || scope < ptraceFloor {
		return bad("the ptrace floor (kernel.yama.ptrace_scope) is below 2 or cannot be read; no ready message was sent")
	}
	take := d.managed.carrier
	if take == nil {
		take = takeCarrier
	}
	fd, err := take()
	if err != nil {
		return bad("the launcher's carrier cannot be taken; no ready message was sent")
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		unix.Close(fd)
		return bad("the launcher's carrier cannot take a deadline; no ready message was sent")
	}
	carrier := os.NewFile(uintptr(fd), "carrier")
	defer carrier.Close()
	if err := launchhandoff.SendReady(carrier); err != nil {
		return bad("the ready message could not be sent (the launcher is gone)")
	}
	wait := d.managed.handoffWait
	if wait <= 0 {
		wait = launchhandoff.HandoffTimeout
	}
	h := &handoff{}
	if h.secret, h.master, err = launchhandoff.ReceiveHandoff(carrier, wait); err != nil {
		h.drop()
		return bad("no well-formed handoff of the secret and the terminal came within its wait")
	}
	return h, nil
}
