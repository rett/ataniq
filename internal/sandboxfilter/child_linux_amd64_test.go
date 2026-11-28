package sandboxfilter

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Filters and rulesets are irreversible, so every case that installs one runs
// in a copy of the test binary that runs only TestN4Child, as the holder's
// cases do with TestHP8Child. The parent never restricts itself.
const childEnv = "ATANIQ_SANDBOXFILTER_CHILD"

var childModes = map[string]func(){}

func TestN4Child(t *testing.T) {
	mode := os.Getenv(childEnv)
	if mode == "" {
		return
	}
	run, ok := childModes[mode]
	if !ok {
		childError("mode", errors.New(mode), false)
	}
	run()
	os.Exit(0)
}

// childError ends the child. A kernel that refuses the confinement itself
// (a container's filter, a kernel without the feature) exits 77 and the
// parent skips, unless ATANIQ_REQUIRE_SECCOMP=1.
func childError(stage string, err error, canSkip bool) {
	if canSkip && kernelRefusal(err) {
		fmt.Printf("UNAVAILABLE %s: %s\n", stage, err)
		os.Exit(77)
	}
	fmt.Fprintf(os.Stderr, "%s: %v\n", stage, err)
	os.Exit(1)
}

func kernelRefusal(err error) bool {
	for _, e := range []syscall.Errno{unix.EACCES, unix.EPERM, unix.ENOSYS, unix.EOPNOTSUPP, unix.ENOPROTOOPT} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

func unavailable(t *testing.T, reason string) {
	t.Helper()
	if os.Getenv("ATANIQ_REQUIRE_SECCOMP") == "1" {
		t.Fatal(reason)
	}
	t.Skip(reason)
}

// runChild runs mode in a fresh child and returns its stdout lines. A child
// that reports the host cannot confine it skips the case.
func runChild(t *testing.T, mode string) map[string]string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestN4Child$", "-test.count=1")
	cmd.Env = append(os.Environ(), childEnv+"="+mode)
	cmd.Dir = t.TempDir()
	cmd.WaitDelay = time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if ctx.Err() != nil {
		t.Fatalf("child timed out: %s %s", out, stderr.Bytes())
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 77 && bytes.Contains(out, []byte("UNAVAILABLE ")) {
		unavailable(t, strings.TrimSpace(string(out)))
	}
	if err != nil {
		t.Fatalf("child failed: %v\n%s%s", err, out, stderr.Bytes())
	}
	lines := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		k, v, _ := strings.Cut(l, " ")
		lines[k] = v
	}
	return lines
}

// errName makes a result line comparable: the errno's name, or "ok".
func errName(e syscall.Errno) string {
	switch e {
	case 0:
		return "ok"
	case unix.EPERM:
		return "EPERM"
	case unix.EACCES:
		return "EACCES"
	case unix.ENOSYS:
		return "ENOSYS"
	}
	return e.Error()
}
