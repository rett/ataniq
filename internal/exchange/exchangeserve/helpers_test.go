//go:build linux

package exchangeserve

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"ataniq/internal/exchange/gitenv"
)

// helperWord, as the first argument, makes the test binary the serving side
// of TestServeOnABlockingSocket instead of a test run.
const helperWord = "exchangeserve-blocking-helper"

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == helperWord {
		os.Exit(blockingHelper(os.Args[2:]))
	}
	os.Exit(m.Run())
}

// blockingHelper runs Run on descriptors 0 and 1 with the view, network and
// mount facts replaced and every other fact real, the final step included.
// Its arguments are the view's root folder, the project and the role, and
// optionally a file that the real final step starts in place of
// git-upload-pack.
func blockingHelper(args []string) int {
	if len(args) != 3 && len(args) != 4 {
		return 3
	}
	var final func(argv, env []string, socket *os.File) error
	if len(args) == 4 {
		final = func(argv, env []string, socket *os.File) error {
			argv = append([]string{args[3]}, argv[1:]...)
			return execFinal(argv, env, socket)
		}
	}
	return Run(Config{
		Exec:    final,
		Project: args[1], Role: args[2], Clone: filepath.Join(args[0], "ataniq", "clone", args[1]), MaxSource: 1 << 30,
		ViewRoot:   args[0],
		ReadOnly:   func(string) (bool, error) { return true, nil },
		Interfaces: loopbackOnly,
	}, os.Stdin, os.Stdout, os.Stderr)
}

func loopbackOnly() ([]net.Interface, error) {
	return []net.Interface{{Index: 1, Name: "lo", Flags: net.FlagUp | net.FlagLoopback}}, nil
}

// socketpair returns the two ends of a connected Unix stream socket, in
// blocking mode, as the unit hands them over.
func socketpair(t *testing.T) (srv, cli *os.File) {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	srv, cli = os.NewFile(uintptr(fds[0]), "srv"), os.NewFile(uintptr(fds[1]), "cli")
	t.Cleanup(func() { srv.Close(); cli.Close() })
	return srv, cli
}

// gitPath is the git of the fixtures.
func gitPath(t *testing.T) string {
	t.Helper()
	g, err := gitenv.Find()
	if err != nil {
		t.Skipf("no git: %v", err)
	}
	return g.Path
}

// gitIn runs a fixture git command in dir with an environment of its own
// and returns its trimmed output. Git starts no maintenance of its own after
// the command: that goes on in the background, and its lock file comes and goes
// in the object folder while a test walks it.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(gitPath(t), append([]string{"-c", "gc.auto=0", "-c", "maintenance.auto=false"}, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{
		"HOME=" + dir, "PATH=/usr/bin:/bin", "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid",
		"GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid",
		"GIT_AUTHOR_DATE=1767225600 +0000", "GIT_COMMITTER_DATE=1767225600 +0000",
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %q: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// makeView makes a view root with exactly the expected entries and a clone
// with one commit at ROOT/ataniq/clone/PROJECT. It returns the root and the
// clone.
func makeView(t *testing.T, project string) (root, clone string) {
	t.Helper()
	root = t.TempDir()
	for _, d := range []string{"usr", "bin", "lib", "lib64", "dev"} {
		if err := os.Mkdir(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	clone = filepath.Join(root, "ataniq", "clone", project)
	if err := os.MkdirAll(clone, 0o700); err != nil {
		t.Fatal(err)
	}
	gitIn(t, clone, "init", "--quiet", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(clone, "file.txt"), []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, clone, "add", "file.txt")
	gitIn(t, clone, "commit", "--quiet", "--no-gpg-sign", "-m", "one")
	return root, clone
}

// swapForLink moves the folder p to a place outside the clone and puts a
// symlink to it in its place.
func swapForLink(t *testing.T, p string) {
	t.Helper()
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.Rename(p, elsewhere); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, p); err != nil {
		t.Fatal(err)
	}
}

// recorder is a final step that records what it got.
type recorder struct {
	calls      int
	argv, env  []string
	afterHello []byte
	err        error
}

func (r *recorder) exec(argv, env []string, socket *os.File) error {
	r.calls++
	r.argv, r.env = argv, env
	// What the caller sent after the hello is still there for git.
	buf := make([]byte, 64)
	rc, err := socket.SyscallConn()
	if err == nil {
		rc.Control(func(fd uintptr) {
			if n, _, err := unix.Recvfrom(int(fd), buf, unix.MSG_DONTWAIT); err == nil {
				r.afterHello = buf[:n]
			}
		})
	}
	return r.err
}

// passing returns a Config for the view that passes every check, with the
// final step a recorder, and the recorder.
func passing(t *testing.T, root, project, role string) (Config, *recorder) {
	t.Helper()
	rec := &recorder{}
	return Config{
		Project: project, Role: role, Clone: filepath.Join(root, "ataniq", "clone", project), MaxSource: 1 << 30,
		ViewRoot:   root,
		ReadOnly:   func(string) (bool, error) { return true, nil },
		Interfaces: loopbackOnly,
		Exec:       rec.exec,
	}, rec
}

// served is what one Run did.
type served struct {
	status int
	socket string // all that the caller's end read
	errw   string
	trace  []string
}

// serve runs Run on a fresh socket pair after the caller wrote send.
func serve(t *testing.T, cfg Config, send string) served {
	t.Helper()
	srv, cli := socketpair(t)
	if send != "" {
		if _, err := cli.Write([]byte(send)); err != nil {
			t.Fatal(err)
		}
	}
	var got served
	cfg.trace = func(step string) { got.trace = append(got.trace, step) }
	var errw bytes.Buffer
	got.status = Run(cfg, srv, srv, &errw)
	srv.Close()
	// A serving side that refused before it read the hello closes with
	// bytes unread, and the kernel then ends the caller's reading with a
	// reset after the bytes that were sent: the reset is an end here.
	data, err := io.ReadAll(cli)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, unix.ECONNRESET) {
		t.Fatal(err)
	}
	got.socket, got.errw = string(data), errw.String()
	return got
}
