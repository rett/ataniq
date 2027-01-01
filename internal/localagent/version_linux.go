package localagent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// oldestVersion is the first version of the client that an agent can run.
const oldestVersion = "2.1.351"

// The version that Ataniq was tested with, and the SHA-256 of its program. They
// are plain variables so that the linker can set another client for a test
// program (-X).
var (
	pinVersion = "2.1.351"
	pinSHA256  = "cfd667c3c11e5d8678bc2230a69553bd3941332fb163b201dca7187584440850"
)

// pin is one build of the client.
type pin struct{ version, sha256 string }

// testedClients are the builds that Ataniq was tested with. A file of one of these
// versions must have its SHA-256.
func testedClients() []pin { return []pin{{pinVersion, pinSHA256}} }

// versionName is a version in the one form that each has: "2.1.0351" would else be
// a second name of 2.1.351, and pass by the table.
var versionName = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)

// compareVersions compares by the three numbers. What is no version is older than
// every version.
func compareVersions(a, b string) int {
	x, y := versionName.FindStringSubmatch(a), versionName.FindStringSubmatch(b)
	if x == nil || y == nil {
		return cmp.Compare(len(x), len(y))
	}
	for i := 1; i <= 3; i++ {
		n, _ := strconv.Atoi(x[i])
		m, _ := strconv.Atoi(y[i])
		if n != m {
			return cmp.Compare(n, m)
		}
	}
	return 0
}

// known is p with the version that the table has for its SHA-256, if it has one.
func (s *Store) known(p pin) pin {
	if i := slices.IndexFunc(s.tested, func(k pin) bool { return k.sha256 == p.sha256 }); i >= 0 {
		return s.tested[i]
	}
	return p
}

// expected is the SHA-256 that the table has for the version, or "".
func (s *Store) expected(version string) string {
	if i := slices.IndexFunc(s.tested, func(k pin) bool { return k.version == version }); i >= 0 {
		return s.tested[i].sha256
	}
	return ""
}

// unfit says why no agent may go on with its copy p, or gives nil. The table and
// the oldest version can be other ones than when the copy was made.
func (s *Store) unfit(p pin) error {
	if compareVersions(p.version, oldestVersion) < 0 {
		return fmt.Errorf("it is version %s, and Ataniq needs version %s or newer", p.version, oldestVersion)
	}
	if k := s.known(p); k != p {
		return fmt.Errorf("by its SHA-256 it is version %s and not %s", k.version, p.version)
	}
	if want := s.expected(p.version); want != "" && want != p.sha256 {
		return fmt.Errorf("the SHA-256 of version %s is %s, and that of the copy is %s", p.version, want, p.sha256)
	}
	return nil
}

// Tested says that Ataniq was tested with the client that the agent has.
func (s *Store) Tested(a Agent) bool { return slices.Contains(s.tested, a.client()) }

func (a Agent) client() pin { return pin{a.ClientVersion, a.ClientSHA256} }

const (
	// askLimit is the time that a program has to say its version.
	askLimit = 5 * time.Second
	// maxAnswer bounds what is kept of its answer.
	maxAnswer = 256
)

// errNotAsked is a file whose version only the program itself could say, when
// there is no bubblewrap to run it in.
var errNotAsked = errors.New("the program was not asked for its version")

// noAnswer says in words why a program did not give its version. It is sure when
// the program ran to its end and said something else. A failure can be one of
// bubblewrap or of a busy computer, so the next look asks again.
type noAnswer struct {
	words string
	sure  bool
}

func (n noAnswer) Error() string { return n.words }

// ask runs the program f with --version in a sandbox that is thrown away, and
// returns the version that its answer begins with. This is the only place where
// this package runs anything. f is not trusted: it is any file that has the
// client's name in the user's PATH.
func (s *Store) ask(f *os.File, tools Tools) (string, error) {
	if tools.Bwrap == "" {
		return "", errNotAsked
	}
	filter, err := filterPipe()
	if err != nil {
		return "", err
	}
	defer filter.Close()
	ctx, cancel := context.WithTimeout(context.Background(), s.askLimit)
	defer cancel()
	cmd := exec.CommandContext(ctx, tools.Bwrap, s.askArgs()...)
	cmd.Env = []string{} // nil would be the environment of this process
	cmd.ExtraFiles = []*os.File{f, filter}
	var out, errout answer
	cmd.Stdout, cmd.Stderr = &out, &errout
	cmd.WaitDelay = time.Second
	// Ctrl-C is for this process. It must not make the program look like one that
	// has no answer.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	err = cmd.Run()
	switch {
	case ctx.Err() != nil:
		return "", noAnswer{fmt.Sprintf("it did not answer within %v", s.askLimit), false}
	case err != nil:
		return "", noAnswer{fmt.Sprintf("it failed, or bubblewrap did (%v, %q)", err, errout.line()), false}
	}
	first, _, _ := strings.Cut(out.line(), " ")
	if !versionName.MatchString(first) {
		return "", noAnswer{fmt.Sprintf("it answered %q, which does not begin with a version", out.line()), true}
	}
	return first, nil
}

// askArgs is the sandbox of ask: the system's programs read-only, as an agent sees
// them, no network, no variables, Ataniq's system call filter, and an empty home.
// Nothing else of the computer is there, because a program could reach a socket in
// a folder that is read-only too. The file f is the descriptor 3 and the filter 4.
//
// The client's usual places are hidden: a program that only starts the client from
// there must not pass for it.
func (s *Store) askArgs() []string {
	args := []string{
		"--unshare-all", "--die-with-parent", "--new-session", "--cap-drop", "ALL", "--clearenv",
		"--ro-bind", "/usr", "/usr",
		"--symlink", "usr/bin", "/bin", "--symlink", "usr/lib", "/lib",
		"--symlink", "usr/lib64", "/lib64", "--symlink", "usr/sbin", "/sbin",
		"--proc", "/proc", "--dev", "/dev",
	}
	for _, p := range s.client.Places {
		// A mount point has to be there, and may not be a link.
		if real, err := filepath.EvalSymlinks(path.Dir(p)); err == nil && strings.HasPrefix(real, "/usr/") {
			args = append(args, "--tmpfs", real)
		}
	}
	const home = "/ask/home"
	exe := "/ask/client/" + s.client.Program
	return append(args,
		"--dir", home, "--ro-bind-fd", "3", exe, "--seccomp", "4",
		"--setenv", "HOME", home, "--setenv", "PATH", "/usr/bin:/bin", "--chdir", home,
		"--", exe, "--version")
}

// filterPipe is a pipe that holds the system call filter.
func filterPipe() (*os.File, error) {
	filter, err := filterBytes()
	if err != nil {
		return nil, err
	}
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	// The kernel takes a filter of 32 KiB at most, and so much fits into a pipe
	// before anybody reads it.
	_, err = w.Write(filter)
	if err = errors.Join(err, w.Close()); err != nil {
		r.Close()
		return nil, err
	}
	return r, nil
}

// answer keeps the first bytes that a program writes, and drops the rest.
type answer []byte

func (a *answer) Write(p []byte) (int, error) {
	*a = append(*a, p[:min(len(p), maxAnswer-len(*a))]...)
	return len(p), nil
}

func (a answer) line() string {
	line, _, _ := strings.Cut(string(a), "\n")
	return line
}
