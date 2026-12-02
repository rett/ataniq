//go:build linux

package ptyhost

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// TreeMethodNone is the TreeMethod of an adopted host: it has no method,
// because it proves nothing about a process tree.
const TreeMethodNone = "none"

// AdoptedTreeProof is the proof string TreeGone gives for an adopted host,
// always with gone false: this holder started no process and proves nothing
// about a process tree. It starts with neither "cgroup" nor "session", so that
// no caller reads it as either proof.
const AdoptedTreeProof = "none: an adopted terminal: this holder started no process and proves nothing about a process tree"

// The Err of the Exit of an adopted host (see Adopt).
var (
	// ErrHungUp: Read saw the terminal hang up (the last holder of the slave
	// closed it, and the output was drained).
	ErrHungUp = errors.New("ptyhost: the adopted terminal hung up")
	// ErrEndedByCaller: Stop or Close ended the host before any hangup was seen.
	ErrEndedByCaller = errors.New("ptyhost: the adopted terminal was ended by the caller")
)

// Adopted reports whether the host was made by Adopt: it has no child, signals
// nothing and proves nothing about a process tree.
func (h *Host) Adopted() bool { return h.adopted }

// Adopt makes a host over a pseudo-terminal master the caller gives, with no
// child: nothing is started, signalled or waited for, no /proc or control group
// is read, and no tree proof is claimed (see "An adopted terminal" in the
// package comment). Only Argv, Env, Dir, Inherit and NoControllingTerminal
// describe a child, and Adopt refuses a cfg that sets any of them; Cols and
// Rows (inside the size limits) and WriteTimeout are used, and the other
// members are accepted and never read, so that one Config serves both entries.
//
// Adopt owns master from the call on. On every refusal it closes it. On success
// the caller's file is closed and the host holds exactly one descriptor on the
// terminal: a close-on-exec, non-blocking duplicate, so that the runtime poller
// serves it whatever mode the caller's file had, and closing the host is the
// only thing that hangs the terminal up. A nil or closed master, and any file
// that is not a pseudo-terminal master (a regular file, a null device, a pipe
// end, the slave of a pair), is refused before anything of the terminal is
// changed. An error never names the descriptor's target.
//
// The adopted host ends once, for good, and the first end wins: Read sees the
// hangup (the kernel's EIO, as io.EOF) and the host ends with ErrHungUp, or
// Stop or Close ends it with ErrEndedByCaller. Its Exit is Pid 0, How
// "unknown", Code -1. A slave opened again afterwards does not revive it.
func Adopt(master *os.File, cfg Config) (*Host, error) {
	h, err := adopt(master, cfg)
	if err != nil {
		_ = master.Close() // a nil file answers os.ErrInvalid, which is fine
		return nil, err
	}
	_ = master.Close() // the host has its own duplicate
	return h, nil
}

func adopt(master *os.File, cfg Config) (*Host, error) {
	if master == nil {
		return nil, errors.New("ptyhost: adopt: no master given")
	}
	switch {
	case len(cfg.Argv) > 0:
		return nil, errors.New("ptyhost: adopt: Argv describes a child, and an adopted terminal has none")
	case len(cfg.Env) > 0:
		return nil, errors.New("ptyhost: adopt: Env describes a child, and an adopted terminal has none")
	case cfg.Dir != "":
		return nil, errors.New("ptyhost: adopt: Dir describes a child, and an adopted terminal has none")
	case len(cfg.Inherit) > 0:
		return nil, errors.New("ptyhost: adopt: Inherit describes a child, and an adopted terminal has none")
	case cfg.NoControllingTerminal:
		return nil, errors.New("ptyhost: adopt: NoControllingTerminal describes a child, and an adopted terminal has none")
	}
	if err := checkSize(cfg.Cols, cfg.Rows); err != nil {
		return nil, err
	}
	rc, err := master.SyscallConn()
	if err != nil {
		return nil, fmt.Errorf("ptyhost: adopt: the master is not usable: %w", err)
	}
	dup, rule := -1, ""
	var ferr error
	if err := rc.Control(func(fd uintptr) {
		var st unix.Stat_t
		if ferr = unix.Fstat(int(fd), &st); ferr != nil {
			rule = "the master cannot be examined"
			return
		}
		if st.Mode&unix.S_IFMT != unix.S_IFCHR {
			rule = "the file is not a character device, so it is not a pseudo-terminal master"
			return
		}
		if _, ferr = unix.IoctlGetInt(int(fd), unix.TIOCGPTN); ferr != nil {
			rule = "the file does not answer as a pseudo-terminal master (no pty number)"
			return
		}
		// Never master.Fd(): it puts the file in blocking mode.
		dup, ferr = unix.FcntlInt(fd, unix.F_DUPFD_CLOEXEC, 3)
		if ferr != nil {
			rule = "the master cannot be duplicated"
		}
	}); err != nil {
		return nil, fmt.Errorf("ptyhost: adopt: the master is not usable: %w", err)
	}
	if rule != "" {
		if ferr != nil {
			return nil, fmt.Errorf("ptyhost: adopt: %s: %w", rule, ferr)
		}
		return nil, fmt.Errorf("ptyhost: adopt: %s", rule)
	}
	// Non-blocking so that the runtime poller serves the file: a Close unblocks
	// a Read and a write deadline works, whatever mode the caller's file had.
	if err := unix.SetNonblock(dup, true); err != nil {
		_ = unix.Close(dup)
		return nil, fmt.Errorf("ptyhost: adopt: set the master non-blocking: %w", err)
	}
	h := &Host{
		cfg:      cfg,
		adopted:  true,
		master:   os.NewFile(uintptr(dup), "ptmx"),
		writeTmo: cfg.WriteTimeout,
		done:     make(chan struct{}),
	}
	if h.writeTmo <= 0 {
		h.writeTmo = DefaultWriteTimeout
	}
	if err := h.ctl(func(fd int) error { return setWinsize(fd, cfg.Cols, cfg.Rows) }); err != nil {
		_ = h.master.Close()
		return nil, fmt.Errorf("ptyhost: adopt: set size: %w", err)
	}
	return h, nil
}

// endAdopted ends an adopted host, once: the first call sets the Exit and
// closes done, and a later one changes nothing. Wait reads the Exit only after
// done is closed, so the write is visible to it.
func (h *Host) endAdopted(why error) {
	h.endOnce.Do(func() {
		h.exit = Exit{Pid: 0, How: "unknown", Code: -1, Err: why}
		close(h.done)
	})
}
