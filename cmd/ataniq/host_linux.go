package main

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadholder/sandboxstart"
)

// host is what the command asks of the machine besides systemd. Tests give a
// fake.
type host interface {
	// Program is the path of one of Ataniq's own programs.
	Program(name string) (string, error)
	// Bwrap is the path of bubblewrap.
	Bwrap() (string, error)
	// TrySandbox makes a sandbox with nothing in it and ends it.
	TrySandbox(bwrap string) error
	// Setting is a setting of the kernel by its sysctl name, or "".
	Setting(name string) string
	// Exists says that there is an ordinary file at the path.
	Exists(file string) bool
	// Terminal is the size of the window, and whether there is one.
	Terminal() (cols, rows int, ok bool)
	// HideTyping keeps the terminal of the input from showing what is typed, until
	// restore. When the input is no terminal it does nothing.
	HideTyping() (restore func() error, terminal bool, err error)
	// Lingers says that the user's units go on after a logout.
	Lingers() bool
	// Handover replaces this process. It returns only when it fails.
	Handover(argv []string) error
}

type realHost struct{}

// Program looks beside this program and then in ../libexec/ataniq-local, where the
// package puts what the user does not call.
func (realHost) Program(name string) (string, error) {
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return "", err
	}
	return programOf(filepath.Dir(exe), name)
}

// programOf does not look in ../lib/ataniq: the managed installation of this
// project has programs of the same names there.
func programOf(dir, name string) (string, error) {
	return executable(filepath.Join(dir, name), filepath.Join(dir, "../libexec/ataniq-local", name))
}

// Bwrap looks in the system's folders only. A bwrap elsewhere in the PATH can be
// anything, and it is the wall around the agent.
func (realHost) Bwrap() (string, error) {
	return executable("/usr/bin/bwrap", "/bin/bwrap", "/usr/local/bin/bwrap")
}

// executable is the real path of the first of paths that is a program.
func executable(paths ...string) (string, error) {
	for _, p := range paths {
		st, err := os.Stat(p)
		if err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 {
			return filepath.EvalSymlinks(p)
		}
	}
	return "", errors.New("not found in " + strings.Join(paths, ", "))
}

func (realHost) TrySandbox(bwrap string) error {
	r, err := runProgram(bwrap, "--unshare-all", "--die-with-parent", "--ro-bind", "/", "/",
		"--proc", "/proc", "--dev", "/dev", "--", "/bin/true")
	if err == nil && r.code != 0 {
		err = fmt.Errorf("%s", printable(firstLine(r.errout)))
	}
	return err
}

func (realHost) Setting(name string) string {
	b, err := os.ReadFile("/proc/sys/" + strings.ReplaceAll(name, ".", "/"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func (realHost) Exists(file string) bool {
	st, err := os.Stat(file)
	return err == nil && st.Mode().IsRegular()
}

func (realHost) Terminal() (cols, rows int, ok bool) {
	for _, f := range []*os.File{os.Stdin, os.Stdout} {
		ws, err := unix.IoctlGetWinsize(int(f.Fd()), unix.TIOCGWINSZ)
		if err != nil {
			return 0, 0, false
		}
		cols, rows = int(ws.Col), int(ws.Row)
	}
	return cols, rows, true
}

func (realHost) Lingers() bool {
	u, err := user.Current()
	if err != nil {
		return false
	}
	_, err = os.Stat(filepath.Join(sandboxstart.DefaultLingerDir, u.Username))
	return err == nil
}

func (realHost) Handover(argv []string) error { return unix.Exec(argv[0], argv, os.Environ()) }
