//go:build linux

package main

// The parts of a sandboxed start that are not canary mode's alone: the check of
// a folder's real path, the answer about the held role lock, the launcher and
// the child over a session, the state of a start that succeeded, the mark
// lead-has-run, the wait for a start sequence, the control-group check and the
// bounded reads and reasons. Canary mode (canary_linux.go) and local mode
// (local_linux.go) use them. Nothing here starts a sandbox by itself.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadholder/session"
)

// leadHasRunMark is the durable mark in the holder's state folder that says a
// lead may have run in the lead's folders (the seams note, section 8,
// "Per-epoch inputs").
const leadHasRunMark = "lead-has-run"

// maxDiagnostic bounds a reason printed on stderr.
const maxDiagnostic = 2048

// realBelow says dir lies below root, both as given: dir is a clean path, no
// part of it is a symbolic link, and root is a proper prefix of it.
func realBelow(dir, root string) bool {
	if filepath.Clean(dir) != dir || !strings.HasPrefix(dir, root+"/") {
		return false
	}
	real, err := filepath.EvalSymlinks(dir)
	return err == nil && real == dir
}

// heldRoleLock answers assertion 9 for the lock this holder took: the role
// asked about is the layout role, the lock file at the path is still the file
// the holder has open, and the holder's open file description holds the lock
// (asking for a lock it holds changes nothing).
type heldRoleLock struct {
	fd         int
	path       string
	layoutRole string
}

func (l heldRoleLock) Held(role string) (bool, error) {
	if role != l.layoutRole {
		return false, nil
	}
	var mine, there unix.Stat_t
	if err := unix.Fstat(l.fd, &mine); err != nil {
		return false, err
	}
	if err := unix.Lstat(l.path, &there); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return false, nil
		}
		return false, err
	}
	if mine.Dev != there.Dev || mine.Ino != there.Ino {
		return false, nil
	}
	if err := unix.Flock(l.fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// sessionLauncher is the start sequence's launcher: it starts the plan's
// argument vector as the session's child. base is the session's configuration
// with the hook installed, no controlling terminal and an empty environment;
// the plan sets everything inside.
type sessionLauncher struct {
	base  session.Config
	start func(session.Config) (*session.Session, error)
	// mark makes the durable mark lead-has-run, exclusively and synced, right
	// before the session starts the plan's first process. A launch whose mark
	// cannot be made is refused, with nothing started.
	mark func() error

	// called is true once the session's start was called: it owns the role
	// lock from then on, whether it succeeded or not.
	called bool
	sess   *session.Session
}

func (l *sessionLauncher) Launch(argv []string) (sandboxstart.Child, error) {
	if l.called {
		return nil, errors.New("the holder launches one plan")
	}
	cfg := l.base
	cfg.Argv = argv
	if l.mark != nil {
		if err := l.mark(); err != nil {
			return nil, errors.New("the mark " + leadHasRunMark + " cannot be made: " + err.Error())
		}
	}
	l.called = true
	s, err := l.start(cfg)
	if err != nil {
		return nil, errors.New("the session of the plan did not start: " + startReason(err))
	}
	if s == nil {
		return nil, errors.New("the session of the plan did not start")
	}
	l.sess = s
	return sessionChild{s}, nil
}

// sessionChild is the start sequence's Child over the session that owns the
// first process (see the comment at the top of canary_linux.go).
type sessionChild struct{ s *session.Session }

// PID is the first process's id.
func (c sessionChild) PID() int { return c.s.Pid() }

func (c sessionChild) Exited() <-chan struct{} { return c.s.Done() }

// Stop stops the tree with the session's grace, which is the stop rule's, and
// waits for the session's lifetime path, so that TreeGone reads a concluded
// fact.
func (c sessionChild) Stop(time.Duration) {
	c.s.Stop()
	<-c.s.Done()
}

func (c sessionChild) TreeGone() (bool, string) {
	f := c.s.Facts()
	if f.TreeGone != session.Yes {
		if f.TreeProof == "" {
			return false, "the session does not know that the process tree is gone"
		}
		return false, f.TreeProof
	}
	return true, f.TreeProof
}

func (c sessionChild) Close() error { return c.s.Close() }

// startedState is the state file of a start that succeeded: the profile and
// the notes of the start, and the waiver only when one was applied.
func startedState(base stateFile, st sandboxstart.Started) stateFile {
	file := base
	file.SandboxStarted = true
	file.ProfileVersion = st.ProfileVersion
	file.ProfileDigest = st.ProfileDigest
	file.StartNotes = append([]string(nil), st.Notes...)
	if st.Waived {
		file.Waiver = st.Waiver
	}
	return file
}

// leadHasRunAbsent says nothing is at the mark's name in the state folder,
// asked by the folder's handle without following a link: a link, or anything
// else, at the name is the mark of an earlier start.
func leadHasRunAbsent(dir string) (bool, error) {
	dfd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return false, err
	}
	defer unix.Close(dfd)
	var st unix.Stat_t
	err = unix.Fstatat(dfd, leadHasRunMark, &st, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return true, nil
	}
	return false, err
}

// markLeadHasRun makes the mark lead-has-run in the state folder, by the
// folder's handle and exclusively. first is true when this call made it: no
// earlier start had. Anything already at the name, of any kind, is the mark of
// an earlier start.
func markLeadHasRun(dir string) (first bool, err error) {
	dfd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return false, err
	}
	defer unix.Close(dfd)
	fd, err := unix.Openat(dfd, leadHasRunMark, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if errors.Is(err, unix.EEXIST) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	err = unix.Fchmod(fd, 0o600)
	if err == nil {
		err = unix.Fsync(fd)
	}
	if cerr := unix.Close(fd); err == nil {
		err = cerr
	}
	if err == nil {
		err = unix.Fsync(dfd)
	}
	// The mark exists whatever the error: a lead may have run from now on.
	return true, err
}

// leadMark says whether this is the first start for the state folder, and
// returns the mark function of a sessionLauncher. Decide it before the start
// sequence: the role lock keeps another holder from racing this. The mark
// itself is made just before the plan's first process starts, so a start that
// fails before the launch leaves none and the next start prepares the folders
// again.
func leadMark(dir string) (first bool, mark func() error, err error) {
	first, err = leadHasRunAbsent(dir)
	if err != nil {
		return false, nil, err
	}
	return first, func() error {
		// The mark is made exclusively, so it exists when the plan starts. For
		// a first start, one that is there now appeared after the decision
		// above, which nothing should do: the launch is refused. A later start
		// made the decision with the mark there, and makes it again when it
		// has gone since.
		made, err := markLeadHasRun(dir)
		if err == nil && first && !made {
			err = errors.New("it appeared during the start")
		}
		return err
	}, nil
}

// awaitStart runs a start sequence to its end. The first stop signal from sigc
// ends the sequence's context, and the sequence then stops the child it
// launched; stop is that signal, or nil.
func awaitStart[T any](sigc <-chan os.Signal, sequence func(context.Context) (T, error)) (st T, stop *syscall.Signal, err error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		st, err = sequence(ctx)
	}()
	for {
		select {
		case s := <-sigc:
			if sg, ok := s.(syscall.Signal); ok && isStopSignal(sg) && stop == nil {
				stop = &sg
				cancel()
			}
		case <-done:
			return st, stop, err
		}
	}
}

// The bounds of the control-group reading.
const (
	maxCgroupFile    = 64 << 10
	maxCgroupProcs   = 1 << 20
	maxCgroupEntries = 4096
)

// aloneInControlGroup says this process's cgroup v2 group, named in
// procRoot/self/cgroup, holds no process but self and has no child group (a
// process of a child group is not listed in the parent's cgroup.procs). It is
// the holder's proof that no process of an earlier instance of the lead
// remains: the unit's name is fixed, so an earlier instance ran in this group.
// Anything that cannot be read is false: nothing is proven.
func aloneInControlGroup(procRoot, cgroupRoot string, self int) bool {
	if procRoot == "" {
		procRoot = "/proc"
	}
	if cgroupRoot == "" {
		cgroupRoot = "/sys/fs/cgroup"
	}
	b, ok := readBoundedFile(filepath.Join(procRoot, "self", "cgroup"), maxCgroupFile)
	if !ok {
		return false
	}
	group := ""
	for _, line := range strings.Split(string(b), "\n") {
		if rest, found := strings.CutPrefix(line, "0::"); found {
			group = rest
			break
		}
	}
	if !strings.HasPrefix(group, "/") || strings.HasSuffix(group, " (deleted)") {
		return false
	}
	dir := filepath.Join(cgroupRoot, filepath.Clean(group))
	procs, ok := readBoundedFile(filepath.Join(dir, "cgroup.procs"), maxCgroupProcs)
	if !ok {
		return false
	}
	seen := false
	for _, f := range strings.Fields(string(procs)) {
		if pid, err := strconv.Atoi(f); err != nil || pid != self {
			return false
		}
		seen = true
	}
	if !seen {
		return false
	}
	d, err := os.Open(dir)
	if err != nil {
		return false
	}
	defer d.Close()
	entries, err := d.ReadDir(maxCgroupEntries + 1)
	if (err != nil && len(entries) == 0) || len(entries) > maxCgroupEntries {
		return false
	}
	for _, e := range entries {
		if e.IsDir() {
			return false
		}
	}
	return true
}

// readBoundedFile reads a file of at most limit bytes; a longer one is not
// read.
func readBoundedFile(path string, limit int) ([]byte, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	buf := make([]byte, limit+1)
	n := 0
	for n < len(buf) {
		m, err := f.Read(buf[n:])
		n += m
		if err != nil {
			break
		}
	}
	if n > limit {
		return nil, false
	}
	return buf[:n], true
}

// diagnostic makes a reason fit for the holder's stderr: one line of plain
// text, bounded. The reasons of the start sequence name paths of the canary's
// own roots, which the owner needs to see to repair an attended run.
func diagnostic(s string) string {
	var b strings.Builder
	for _, r := range s {
		if b.Len()+utf8.UTFMax > maxDiagnostic {
			b.WriteString("...")
			break
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || r == utf8.RuneError {
			r = '?'
		}
		b.WriteRune(r)
	}
	return b.String()
}
