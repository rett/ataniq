package clientapi

import (
	"bufio"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// deskChildEnv names the socket's path to the child of
// testInheritedFromUnsearchableFolder; without it TestDeskInheritChild does
// nothing.
const deskChildEnv = "ATANIQ_TEST_DESK_INHERIT_CHILD"

// testInheritedFromUnsearchableFolder is the desk socket as the layout makes
// it: the daemon is not in the desk group, so it cannot search the socket's
// folder (root, the desk group, 0750) and cannot look up the socket's path.
// The test binds a real socket in a folder it then makes unsearchable to
// itself, and passes the descriptor to a child as the system manager would:
// descriptor 3, LISTEN_FDS=1, LISTEN_FDNAMES=ataniq-desk, and LISTEN_PID set
// to the child's own process ID before exec. The child takes it through the
// real seam (only the ownership answers are reported as root's, which a test
// cannot make) and accepts the connection the test queued before the folder
// was closed.
func testInheritedFromUnsearchableFolder(t *testing.T) {
	base, err := os.MkdirTemp("", "dk")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "desk")
	t.Cleanup(func() {
		os.Chmod(dir, 0o700)
		os.RemoveAll(base)
	})
	if err := os.Mkdir(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "desk.sock")
	if err := checkPathLen(path); err != nil {
		t.Skipf("the temporary folder's path is too long for a socket: %v", err)
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	l.SetUnlinkOnClose(false)
	t.Cleanup(func() { l.Close() })
	f, err := l.File()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	client, err := net.DialTimeout("unix", path, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })

	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrPermission) {
		t.Skipf("this user can still look up the socket's path (%v): the case needs a user without search on its folder", err)
	}

	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "LISTEN_") && !strings.HasPrefix(kv, deskChildEnv+"=") {
			env = append(env, kv)
		}
	}
	env = append(env, deskChildEnv+"="+path, "LISTEN_FDS=1", "LISTEN_FDNAMES="+deskFDName)
	// The shell's own process ID is the child's: exec keeps it.
	cmd := exec.Command("/bin/sh", "-c", `LISTEN_PID=$$; export LISTEN_PID; exec "$@"`, "sh",
		os.Args[0], "-test.run=^TestDeskInheritChild$", "-test.count=1", "-test.v")
	cmd.Env = env
	cmd.ExtraFiles = []*os.File{f}
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "--- PASS: TestDeskInheritChild") {
		t.Fatalf("the child did not take the inherited socket: %v\n%s", err, out)
	}
	client.SetReadDeadline(time.Now().Add(5 * time.Second))
	line, err := bufio.NewReader(client).ReadString('\n')
	if err != nil || line != "taken\n" {
		t.Fatalf("the queued connection got %q, %v", line, err)
	}
}

// inheritSys is the real system for the child, except that it reports what a
// test cannot make: the descriptor's socket and the folders above it as
// root's, and the socket's folder as the desk group's with mode 0750. A
// lookup of a path that the real system refuses is refused here too.
type inheritSys struct {
	*fakeDeskSys
}

func (s inheritSys) FstatFD(fd int) (statInfo, error) {
	st, err := s.fakeDeskSys.realSys.FstatFD(fd)
	st.UID = 0
	return st, err
}

// TestDeskInheritChild is the child of testInheritedFromUnsearchableFolder.
func TestDeskInheritChild(t *testing.T) {
	path := os.Getenv(deskChildEnv)
	if path == "" {
		t.Skip("run only as the child of TestN4/InheritedFromUnsearchableFolder")
	}
	sys := inheritSys{newFakeDeskSys(testDeskGID)}
	sys.fixes[filepath.Dir(path)] = modeFix(unix.S_IFDIR | 0o750)
	l, err := takeDeskSocket(sys, deskFDName, path, testDeskGID)
	if err != nil {
		t.Fatalf("takeDeskSocket: %v", err)
	}
	defer l.Close()
	ul, ok := l.(*net.UnixListener)
	if !ok {
		t.Fatalf("the listener is a %T", l)
	}
	ul.SetDeadline(time.Now().Add(5 * time.Second))
	c, err := ul.Accept()
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	defer c.Close()
	if _, err := c.Write([]byte("taken\n")); err != nil {
		t.Fatal(err)
	}
}
