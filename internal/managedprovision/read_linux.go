//go:build linux

package managedprovision

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"golang.org/x/sys/unix"
)

// Rule is the root-owned read rule: the folder paths are below, judged like
// every folder on the way, and the owner every folder and file must have.
// Production code uses RootRule only; a test gives a temporary root and its own
// uid.
type Rule struct {
	Root  string
	Owner uint32
}

// RootRule is the rule of a real host: the root folder, owned by root.
func RootRule() Rule { return Rule{Root: "/", Owner: 0} }

func ruleErr(rule string) error { return fmt.Errorf("%w: %s", ErrRule, rule) }

// OpenTrusted opens the file abs, a clean absolute path below r.Root, for the
// caller to judge on its descriptor. It walks from a descriptor of the root with
// O_NOFOLLOW at every step: the root and every folder on the way must be owned
// by r.Owner and not writable by group or others, and a link anywhere is refused.
// A fault is ErrRule.
func OpenTrusted(r Rule, abs string) (*os.File, error) {
	f, absent, err := openTrusted(r, abs)
	if err == nil && absent {
		err = ruleErr("the file does not exist")
	}
	return f, err
}

// openTrusted is OpenTrusted that also tells a last component that is not there,
// every folder on the way passing, from every other fault.
func openTrusted(r Rule, abs string) (f *os.File, absent bool, err error) {
	if !path.IsAbs(r.Root) || path.Clean(r.Root) != r.Root || !path.IsAbs(abs) || path.Clean(abs) != abs || abs == "/" {
		return nil, false, invalid("the rule's root or the path is not an absolute, clean path")
	}
	const folder = unix.O_PATH | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	fd, err := unix.Open(r.Root, folder, 0)
	comps := strings.Split(abs[1:], "/")
	for i := -1; err == nil && i < len(comps)-1; i++ {
		if i >= 0 {
			var next int
			next, err = unix.Openat(fd, comps[i], folder, 0)
			unix.Close(fd)
			fd = next
			if err != nil {
				break
			}
		}
		var st unix.Stat_t
		if unix.Fstat(fd, &st) != nil || judgeFolder(&st, r.Owner) != "" {
			unix.Close(fd)
			return nil, false, ruleErr("the root or a folder on the way is not the trusted owner's, or can be written by its group or others")
		}
	}
	if err != nil {
		return nil, false, ruleErr("a folder on the way is missing, is a symbolic link or cannot be opened")
	}
	file, err := unix.Openat(fd, comps[len(comps)-1], unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	unix.Close(fd)
	switch {
	case errors.Is(err, unix.ENOENT):
		return nil, true, nil
	case err != nil:
		return nil, false, ruleErr("the file cannot be opened, or is a symbolic link")
	}
	return os.NewFile(uintptr(file), "trusted"), false, nil
}

// The judges are pure (a test gives them any owner) and return the rule broken, or "".
func judgeFolder(st *unix.Stat_t, owner uint32) string {
	switch {
	case st.Mode&unix.S_IFMT != unix.S_IFDIR:
		return "is not a folder"
	case st.Uid != owner:
		return "is not owned by the trusted owner"
	case st.Mode&0o022 != 0:
		return "can be written by its group or others"
	}
	return ""
}

// judgeFile judges a regular file of the owner with one link, at most size
// bytes, whose mode is mode (exactly, or mode or stricter when exact is false).
func judgeFile(st *unix.Stat_t, owner uint32, mode uint32, exact bool, size int64) string {
	switch {
	case st.Mode&unix.S_IFMT != unix.S_IFREG:
		return "a file is not a regular file"
	case st.Uid != owner:
		return "a file is not owned by the trusted owner"
	case st.Nlink != 1:
		return "a file has more than one link"
	case exact && st.Mode&0o7777 != mode, !exact && st.Mode&0o7777&^mode != 0:
		return "a file's mode is not the one its rule allows, or it has a setuid, setgid or sticky bit"
	case st.Size > size:
		return "a file is over its size bound"
	}
	return ""
}

// openJudged opens abs through the trusted open and judges its descriptor; a
// name that is not there is an error unless absentOK.
func openJudged(r Rule, abs string, absentOK bool, judge func(*unix.Stat_t) string) (f *os.File, absent bool, err error) {
	f, absent, err = openTrusted(r, abs)
	if err == nil && absent && !absentOK {
		err = ruleErr("the file does not exist")
	}
	if err != nil || absent {
		return nil, absent, err
	}
	var st unix.Stat_t
	rule := "a file cannot be inspected"
	if unix.Fstat(int(f.Fd()), &st) == nil {
		rule = judge(&st)
	}
	if rule != "" {
		f.Close()
		return nil, false, ruleErr(rule)
	}
	return f, false, nil
}

// Read reads the inputs file at inputsPath through the trusted open, judges the
// descriptor (mode 0644 or stricter, at most MaxBytes), decodes it strictly and
// requires the file's project to be the path's (ErrKey). It returns the exact
// bytes too, for Digest. The caller checks the workspace and the stamp.
func Read(r Rule, inputsPath string) (Managed, []byte, error) {
	_, project, err := ParsePath(inputsPath)
	if err != nil {
		return Managed{}, nil, err
	}
	f, _, err := openJudged(r, inputsPath, false, func(st *unix.Stat_t) string { return judgeFile(st, r.Owner, 0o644, false, MaxBytes) })
	if err != nil {
		return Managed{}, nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err != nil || len(raw) > MaxBytes {
		return Managed{}, nil, ruleErr("the inputs file cannot be read within its size bound")
	}
	m, err := Decode(raw)
	if err == nil && m.Skills != nil && m.Skills.ManifestPath != path.Join(path.Dir(inputsPath), "lead.d/skills", m.Skills.InstructionSHA256, "sets", m.Skills.ManifestSHA256, "lead.skills.json") {
		err = invalid("skills manifest is outside the pinned generation of the inputs file")
	}
	if err == nil && m.Project != project {
		err = ErrKey
	}
	if err != nil {
		return Managed{}, nil, err
	}
	return m, raw, nil
}

// checkSibling checks that p is the place of the file name beside an inputs file.
func checkSibling(p, name string) error {
	if path.Base(p) != name {
		return invalid("the path is not the %s of an inputs file", name)
	}
	_, _, err := ParsePath(path.Join(path.Dir(p), fileName))
	return err
}

// Lock is the project's lock: a read-only open of the lock file, with an
// exclusive flock once it is taken.
type Lock struct{ f *os.File }

// OpenLock opens the lock file lockPath (LockPath of an inputs file) read-only
// through the trusted open and judges it: empty, in the group gid, mode exactly
// 0640. So only root and the project's workload group can hold it.
func OpenLock(r Rule, lockPath string, gid uint32) (*Lock, error) {
	if err := checkSibling(lockPath, lockName); err != nil {
		return nil, err
	}
	f, _, err := openJudged(r, lockPath, false, func(st *unix.Stat_t) string {
		if st.Gid != gid {
			return "the lock is not in the project's group"
		}
		return judgeFile(st, r.Owner, 0o640, true, 0)
	})
	if err != nil {
		return nil, err
	}
	return &Lock{f: f}, nil
}

// Take takes the lock exclusively without blocking: ErrLockHeld when it is held
// elsewhere. It lasts until Close or the end of the process.
func (l *Lock) Take() error {
	if l == nil || l.f == nil {
		return ruleErr("the lock is not open")
	}
	for {
		switch err := unix.Flock(int(l.f.Fd()), unix.LOCK_EX|unix.LOCK_NB); {
		case err == nil:
			return nil
		case errors.Is(err, unix.EINTR):
		case errors.Is(err, unix.EWOULDBLOCK):
			return ErrLockHeld
		default:
			return ruleErr("the lock cannot be taken")
		}
	}
}

// Close releases the lock, if it was taken, and closes the file.
func (l *Lock) Close() error {
	if l == nil || l.f == nil {
		return nil
	}
	f := l.f
	l.f = nil
	return f.Close()
}

// CheckStamp reports whether the stamp stampPath (StampPath of an inputs file) is
// there: false, nil for a name that does not exist (the folders on the way
// passing); true for an empty file of mode 0644 or stricter. Anything else at
// the name and any fault on the way is ErrRule: a damaged stamp is neither
// present nor absent.
func CheckStamp(r Rule, stampPath string) (bool, error) {
	return checkEmpty(r, stampPath, stampName)
}

// CheckRemoved reports whether the removed mark removedPath (RemovedPath of an
// inputs file) is there, by the rule of CheckStamp. The mark alone does not say
// that the project is removed: one provisioned again keeps its old mark, so the
// caller asks InputsAbsent too.
func CheckRemoved(r Rule, removedPath string) (bool, error) {
	return checkEmpty(r, removedPath, removedName)
}

// checkEmpty judges the empty file p, which must be the place of the file name
// beside an inputs file.
func checkEmpty(r Rule, p, name string) (bool, error) {
	if err := checkSibling(p, name); err != nil {
		return false, err
	}
	f, absent, err := openJudged(r, p, true, func(st *unix.Stat_t) string { return judgeFile(st, r.Owner, 0o644, false, 0) })
	if err != nil || absent {
		return false, err
	}
	f.Close()
	return true, nil
}

// InputsAbsent reports whether no inputs file is at inputsPath: true only when
// every folder on the way passes its rule and the last name is not there. It is
// false for anything there that can be opened, which is neither read nor judged.
// A fault on the way, a link as the last name and a name that cannot be opened
// are ErrRule.
func InputsAbsent(r Rule, inputsPath string) (bool, error) {
	if _, _, err := ParsePath(inputsPath); err != nil {
		return false, err
	}
	f, absent, err := openTrusted(r, inputsPath)
	if err != nil || absent {
		return absent, err
	}
	f.Close()
	return false, nil
}
