package boundedexec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const sh = "/bin/sh"

func tool(t *testing.T, name string) string {
	t.Helper()
	p, err := exec.LookPath(name)
	if err != nil {
		t.Fatalf("the test needs %s: %v", name, err)
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

func script(body string) Cmd {
	return Cmd{
		Argv:      []string{sh, "-c", body},
		Env:       []string{"PATH=/usr/bin:/bin"},
		Timeout:   10 * time.Second,
		MaxStdout: 1 << 20,
		MaxStderr: 1 << 20,
	}
}

func gone(pid int) bool {
	for i := 0; i < 100; i++ {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

func pids(t *testing.T, out []byte) []int {
	t.Helper()
	var ps []int
	for _, f := range strings.Fields(string(out)) {
		n, err := strconv.Atoi(f)
		if err != nil {
			t.Fatalf("bad pid %q in %q", f, out)
		}
		ps = append(ps, n)
	}
	return ps
}

// holderBody is a script prefix that starts a process outside the leader's
// group (setsid) which holds the output pipes for six seconds and prints its
// pid on the first line. A process group kill cannot reach it, so only the
// bounded wait for the pipes ends a run that has it. The script must pause
// before it ends, so that the holder has called setsid by then.
func holderBody(t *testing.T) string {
	t.Helper()
	return tool(t, "setsid") + " " + tool(t, "sleep") + " 6 & echo $!; "
}

// reapHolder kills the process holderBody started, whose pid is the first
// field of out.
func reapHolder(t *testing.T, out []byte) {
	t.Helper()
	f := strings.Fields(string(out))
	if len(f) == 0 {
		t.Errorf("no pid from the holder in %q", out)
		return
	}
	pid, err := strconv.Atoi(f[0])
	if err != nil {
		t.Errorf("bad holder pid in %q", out)
		return
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
}

func TestSuccessWithOutput(t *testing.T) {
	res, err := Run(context.Background(), script("echo out; echo err >&2"))
	if err != nil {
		t.Fatal(err)
	}
	if string(res.Stdout) != "out\n" || string(res.Stderr) != "err\n" {
		t.Errorf("stdout %q stderr %q", res.Stdout, res.Stderr)
	}
	if res.Exit != 0 || res.StderrCut {
		t.Errorf("Exit %d StderrCut %v", res.Exit, res.StderrCut)
	}
}

func TestNonZeroExit(t *testing.T) {
	res, err := Run(context.Background(), script("echo partial; echo oops >&2; exit 3"))
	var xe *ExitError
	if !errors.As(err, &xe) {
		t.Fatalf("error %v is not an *ExitError", err)
	}
	if xe.Exit != 3 || string(xe.Stderr) != "oops\n" {
		t.Errorf("ExitError = %+v", xe)
	}
	if res.Exit != 3 || string(res.Stdout) != "partial\n" {
		t.Errorf("Result = %+v", res)
	}
}

func TestKilledBySignalIsExitErrorMinusOne(t *testing.T) {
	res, err := Run(context.Background(), script("kill -9 $$"))
	var xe *ExitError
	if !errors.As(err, &xe) || xe.Exit != -1 || res.Exit != -1 {
		t.Fatalf("res %+v err %v", res, err)
	}
}

func TestStartFailure(t *testing.T) {
	c := script("")
	c.Argv = []string{"/nonexistent/binary"}
	res, err := Run(context.Background(), c)
	if err == nil || res.Exit != -1 {
		t.Fatalf("res %+v err %v", res, err)
	}
}

func TestArgv0IsNotSearched(t *testing.T) {
	// "sh" is refused as relative even though PATH would find it.
	c := script("")
	c.Argv = []string{"sh", "-c", "true"}
	if _, err := Run(context.Background(), c); err == nil {
		t.Fatal("relative Argv[0] ran")
	}
}

func TestEnvironmentIsExactlyWhatWasGiven(t *testing.T) {
	t.Setenv("BOUNDEDEXEC_LEAK", "yes")
	env := tool(t, "env")
	c := script("")
	c.Argv = []string{env}
	c.Env = []string{"B=two words", "A=1", "EMPTY="}
	res, err := Run(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(res.Stdout), "B=two words\nA=1\nEMPTY=\n"; got != want {
		t.Errorf("env = %q, want %q", got, want)
	}
}

func TestNilEnvironmentIsEmpty(t *testing.T) {
	t.Setenv("BOUNDEDEXEC_LEAK", "yes")
	c := script("")
	c.Argv = []string{tool(t, "env")}
	c.Env = nil
	c.Dir = t.TempDir()
	res, err := Run(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Stdout) != 0 {
		t.Errorf("a nil Env gave %q", res.Stdout)
	}
}

func TestWorkingFolder(t *testing.T) {
	res, err := Run(context.Background(), script("pwd -P"))
	if err != nil || string(res.Stdout) != "/\n" {
		t.Fatalf("default dir: %q, %v", res.Stdout, err)
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c := script("pwd -P")
	c.Dir = dir
	res, err = Run(context.Background(), c)
	if err != nil || string(res.Stdout) != dir+"\n" {
		t.Fatalf("given dir: %q, %v", res.Stdout, err)
	}
}

func TestStdin(t *testing.T) {
	c := script("read a; read b; echo \"$b $a\"")
	c.Stdin = strings.NewReader("one\ntwo\n")
	res, err := Run(context.Background(), c)
	if err != nil || string(res.Stdout) != "two one\n" {
		t.Fatalf("%q, %v", res.Stdout, err)
	}
}

func TestNilStdinIsEmpty(t *testing.T) {
	res, err := Run(context.Background(), script("read x; echo status=$?"))
	if err != nil || string(res.Stdout) != "status=1\n" {
		t.Fatalf("%q, %v", res.Stdout, err)
	}
}

// openDescriptors lists the descriptors below 64 that a command run by Run has
// open, found without opening one: a glob would open a directory of its own.
func openDescriptors(t *testing.T) string {
	t.Helper()
	res, err := Run(context.Background(), script(`i=0; while [ $i -lt 64 ]; do [ -e /proc/$$/fd/$i ] && echo $i; i=$((i+1)); done`))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(strings.Fields(string(res.Stdout)), " ")
}

// inheritedDescriptors lists, in ascending order, the descriptors from 3 to 63
// that the test process holds without close-on-exec when it is called. The
// process that started the tests may have passed such descriptors on (a shell
// holding a lock file, for example), and doc.go says that they stay open in
// the command. They are found with F_GETFD on each number, which opens
// nothing; an error means the number is not open.
func inheritedDescriptors(t *testing.T) []int {
	t.Helper()
	var fds []int
	for fd := 3; fd < 64; fd++ {
		flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
		if err != nil {
			continue
		}
		if flags&unix.FD_CLOEXEC == 0 {
			fds = append(fds, fd)
		}
	}
	return fds
}

// descriptorList gives 0, 1, 2 and the descriptors in extra in ascending
// order, written as openDescriptors writes its list.
func descriptorList(extra ...int) string {
	all := []int{0, 1, 2}
	all = append(all, extra...)
	slices.Sort(all)
	words := make([]string, len(all))
	for i, fd := range all {
		words[i] = strconv.Itoa(fd)
	}
	return strings.Join(words, " ")
}

func TestInheritedDescriptorsAreListed(t *testing.T) {
	fd, err := syscall.Open("/dev/null", syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fd)
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, 0); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(inheritedDescriptors(t), fd) {
		t.Errorf("descriptor %d without close-on-exec is not listed: %v", fd, inheritedDescriptors(t))
	}
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, unix.FD_CLOEXEC); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(inheritedDescriptors(t), fd) {
		t.Errorf("descriptor %d with close-on-exec is listed: %v", fd, inheritedDescriptors(t))
	}
}

func TestOnlyStandardDescriptorsArePassedOn(t *testing.T) {
	// The descriptors the test process was given without close-on-exec stay
	// open in the command, as doc.go says. Take them before the test opens
	// anything.
	inherited := inheritedDescriptors(t)
	// Descriptors that the test process holds, all close-on-exec as every
	// descriptor that Go opens is. None may reach the command.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	f, err := os.Open("/dev/null")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fd, err := syscall.Open("/dev/null", syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fd)
	// If one of the test's own descriptors had the number of an inherited
	// one, the command's list could not show whether it was passed on.
	for _, own := range []int{int(r.Fd()), int(w.Fd()), int(f.Fd()), fd} {
		if slices.Contains(inherited, own) {
			t.Fatalf("the test's descriptor %d has the number of an inherited one %v; the check cannot tell them apart", own, inherited)
		}
	}
	want := descriptorList(inherited...)
	if got := openDescriptors(t); got != want {
		t.Errorf("open descriptors in the command: %q, want %q", got, want)
	}
}

// This test pins the limit that doc.go states: the package does not close a
// descriptor that the calling process holds without close-on-exec. If the
// package ever closes them, this test must change with the package comment.
func TestDescriptorWithoutCloseOnExecIsInherited(t *testing.T) {
	// Descriptors the test process was itself given without close-on-exec
	// stay open in the command too.
	inherited := inheritedDescriptors(t)
	fd, err := syscall.Open("/dev/null", syscall.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fd)
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, 0); err != nil {
		t.Fatal(err)
	}
	if flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err != nil || flags&unix.FD_CLOEXEC != 0 {
		t.Fatalf("descriptor %d is close-on-exec (flags %d, err %v)", fd, flags, err)
	}
	want := descriptorList(append(inherited, fd)...)
	if got := openDescriptors(t); got != want {
		t.Errorf("open descriptors in the command: %q, want %q", got, want)
	}
}

func TestTimeoutKillsCommandAndGrandchild(t *testing.T) {
	late := filepath.Join(t.TempDir(), "late")
	// The background subshell keeps stdout open and would write the file
	// after one second. The leader sleeps on.
	body := fmt.Sprintf("(sleep 1; echo x > %s) & echo $! ; echo $$; sleep 30", late)
	c := script(body)
	c.Timeout = 300 * time.Millisecond
	start := time.Now()
	res, err := Run(context.Background(), c)
	elapsed := time.Since(start)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v, want ErrTimeout", err)
	}
	if elapsed > 1500*time.Millisecond {
		t.Errorf("Run took %v after a 300ms time-out", elapsed)
	}
	if res.Exit != -1 {
		t.Errorf("Exit = %d, want -1", res.Exit)
	}
	ps := pids(t, res.Stdout)
	if len(ps) != 2 {
		t.Fatalf("pids %q", res.Stdout)
	}
	for _, p := range ps {
		if !gone(p) {
			t.Errorf("process %d is still there", p)
		}
	}
	time.Sleep(1500 * time.Millisecond)
	if _, err := os.Stat(late); err == nil {
		t.Error("the grandchild survived and wrote its file")
	}
}

func TestTimeoutKillsSleep(t *testing.T) {
	c := script("")
	c.Argv = []string{tool(t, "sleep"), "30"}
	c.Timeout = 200 * time.Millisecond
	start := time.Now()
	_, err := Run(context.Background(), c)
	if !errors.Is(err, ErrTimeout) || time.Since(start) > time.Second {
		t.Fatalf("err %v after %v", err, time.Since(start))
	}
}

func TestBackgroundProcessDoesNotOutliveAnOrdinaryExit(t *testing.T) {
	late := filepath.Join(t.TempDir(), "late")
	body := fmt.Sprintf("(sleep 1; echo x > %s) & echo done", late)
	start := time.Now()
	res, err := Run(context.Background(), script(body))
	if err != nil || string(res.Stdout) != "done\n" {
		t.Fatalf("%q, %v", res.Stdout, err)
	}
	if time.Since(start) > time.Second {
		t.Errorf("Run waited %v for the background process", time.Since(start))
	}
	time.Sleep(1500 * time.Millisecond)
	if _, err := os.Stat(late); err == nil {
		t.Error("the background process survived the run")
	}
}

func TestOutputOverTheCap(t *testing.T) {
	c := script("while :; do echo yyyyyyyyy; done")
	c.MaxStdout = 1000
	start := time.Now()
	res, err := Run(context.Background(), c)
	if !errors.Is(err, ErrOutputLimit) {
		t.Fatalf("err = %v, want ErrOutputLimit", err)
	}
	if len(res.Stdout) != 1000 {
		t.Errorf("kept %d bytes, want 1000", len(res.Stdout))
	}
	if time.Since(start) > 3*time.Second {
		t.Errorf("Run took %v", time.Since(start))
	}
}

func TestOutputOverTheCapAfterTheCommandEnded(t *testing.T) {
	c := script("echo 0123456789")
	c.MaxStdout = 5
	res, err := Run(context.Background(), c)
	if !errors.Is(err, ErrOutputLimit) || string(res.Stdout) != "01234" {
		t.Fatalf("%q, %v", res.Stdout, err)
	}
}

func TestOutputExactlyAtTheCap(t *testing.T) {
	c := script("printf 01234")
	c.MaxStdout = 5
	res, err := Run(context.Background(), c)
	if err != nil || string(res.Stdout) != "01234" {
		t.Fatalf("%q, %v", res.Stdout, err)
	}
}

func TestStderrIsCutAndDrained(t *testing.T) {
	// Far more than a pipe holds: the command would block if it were not
	// drained.
	c := script("head -c 1000000 /dev/zero | tr '\\0' e >&2; echo ok")
	c.MaxStderr = 100
	res, err := Run(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Stderr) != 100 || !res.StderrCut {
		t.Errorf("kept %d bytes, cut %v", len(res.Stderr), res.StderrCut)
	}
	if string(res.Stdout) != "ok\n" {
		t.Errorf("stdout %q", res.Stdout)
	}
}

func TestStderrAtTheCapIsNotCut(t *testing.T) {
	c := script("printf 01234 >&2")
	c.MaxStderr = 5
	res, err := Run(context.Background(), c)
	if err != nil || string(res.Stderr) != "01234" || res.StderrCut {
		t.Fatalf("%q cut %v err %v", res.Stderr, res.StderrCut, err)
	}
}

func TestWatchdogStopsTheCommand(t *testing.T) {
	stop := errors.New("lease lost")
	var calls atomic.Int32
	c := script("echo started; sleep 30")
	c.WatchInterval = 20 * time.Millisecond
	c.Watch = func() error {
		if calls.Add(1) == 3 {
			return stop
		}
		return nil
	}
	start := time.Now()
	res, err := Run(context.Background(), c)
	var we *WatchError
	if !errors.As(err, &we) || !errors.Is(err, stop) {
		t.Fatalf("err = %v, want a *WatchError around %v", err, stop)
	}
	if time.Since(start) > 3*time.Second {
		t.Errorf("Run took %v", time.Since(start))
	}
	if string(res.Stdout) != "started\n" || res.Exit != -1 {
		t.Errorf("Result = %+v", res)
	}
	if n := calls.Load(); n != 3 {
		t.Errorf("watchdog called %d times, want 3", n)
	}
}

func TestWatchdogIsQuietWhenFine(t *testing.T) {
	var calls atomic.Int32
	c := script("sleep 0.3")
	c.WatchInterval = 20 * time.Millisecond
	c.Watch = func() error { calls.Add(1); return nil }
	if _, err := Run(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if calls.Load() == 0 {
		t.Error("the watchdog never ran")
	}
}

func TestWatchdogDefaultInterval(t *testing.T) {
	calls := make(chan struct{}, 8)
	c := script("sleep 0.7")
	c.Watch = func() error { calls <- struct{}{}; return nil }
	if _, err := Run(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if n := len(calls); n < 1 || n > 3 {
		t.Errorf("%d calls in 0.7s at the default interval", n)
	}
}

func TestWatchdogStopsAfterTheRun(t *testing.T) {
	var calls atomic.Int32
	c := script("sleep 0.2")
	c.WatchInterval = 10 * time.Millisecond
	c.Watch = func() error { calls.Add(1); return nil }
	if _, err := Run(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	// Allow a call that was already running when Run returned.
	time.Sleep(50 * time.Millisecond)
	seen := calls.Load()
	time.Sleep(150 * time.Millisecond)
	if calls.Load() != seen {
		t.Error("the watchdog kept running after Run returned")
	}
}

func TestContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(150*time.Millisecond, cancel)
	c := script("echo up; sleep 30")
	start := time.Now()
	res, err := Run(ctx, c)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Errorf("Run took %v", time.Since(start))
	}
	if string(res.Stdout) != "up\n" {
		t.Errorf("stdout %q", res.Stdout)
	}
}

func TestContextDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	_, err := Run(ctx, script("sleep 30"))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
}

func TestContextAlreadyDone(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "marker")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := Run(ctx, script("echo x > "+marker))
	if !errors.Is(err, context.Canceled) || res.Exit != -1 {
		t.Fatalf("res %+v err %v", res, err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the command ran with a finished context")
	}
}

func TestStreamedStdout(t *testing.T) {
	var sink bytes.Buffer
	c := script("echo one; echo two; echo err >&2")
	c.Stdout = &sink
	res, err := Run(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if sink.String() != "one\ntwo\n" || len(res.Stdout) != 0 {
		t.Errorf("sink %q, Result.Stdout %q", sink.String(), res.Stdout)
	}
	if string(res.Stderr) != "err\n" {
		t.Errorf("stderr %q", res.Stderr)
	}
}

func TestStreamedStdoutStillHasTheCap(t *testing.T) {
	var sink bytes.Buffer
	c := script("while :; do echo yyyyyyyyy; done")
	c.Stdout = &sink
	c.MaxStdout = 500
	res, err := Run(context.Background(), c)
	if !errors.Is(err, ErrOutputLimit) {
		t.Fatalf("err = %v", err)
	}
	if sink.Len() != 500 || len(res.Stdout) != 0 {
		t.Errorf("sink %d bytes, Result.Stdout %d bytes", sink.Len(), len(res.Stdout))
	}
}

type failWriter struct{ err error }

func (f failWriter) Write([]byte) (int, error) { return 0, f.err }

func TestStreamedStdoutSinkFailureStopsTheCommand(t *testing.T) {
	boom := errors.New("disk full")
	c := script("echo x; sleep 30")
	c.Stdout = failWriter{boom}
	start := time.Now()
	_, err := Run(context.Background(), c)
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Errorf("Run took %v", time.Since(start))
	}
}

func TestFirstStopWins(t *testing.T) {
	// A time-out and a cancel at nearly the same moment still give one
	// definite answer.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := script("sleep 30")
	c.Timeout = 100 * time.Millisecond
	_, err := Run(ctx, c)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v", err)
	}
}

func TestWatchdogErrorAfterTheCommandEndedDoesNotReplaceTheOutcome(t *testing.T) {
	t.Parallel()
	// The command exits 0 after 0.2s. A process outside its group holds the
	// pipe, so Run is still draining for two seconds. The watchdog fails
	// from 0.5s on; it must not be asked, and must not win, after the exit.
	started := time.Now()
	var late atomic.Int32
	c := script(holderBody(t) + "sleep 0.2; echo done")
	c.WatchInterval = 50 * time.Millisecond
	c.Watch = func() error {
		if time.Since(started) < 500*time.Millisecond {
			return nil
		}
		late.Add(1)
		return errors.New("lease lost")
	}
	res, err := Run(context.Background(), c)
	reapHolder(t, res.Stdout)
	var we *WatchError
	if errors.As(err, &we) {
		t.Fatalf("a watchdog error after the exit replaced the outcome: %v", err)
	}
	if !errors.Is(err, ErrPipeHeld) {
		t.Fatalf("err = %v, want ErrPipeHeld", err)
	}
	if res.Exit != 0 {
		t.Errorf("Exit = %d, want 0", res.Exit)
	}
	if n := late.Load(); n != 0 {
		t.Errorf("the watchdog was called %d times after the command ended", n)
	}
}

func TestWatchdogCallRunningAtTheExitCannotWin(t *testing.T) {
	t.Parallel()
	// A call that began before the exit and returns an error after it, while
	// Run drains the pipes, does not count.
	var calls atomic.Int32
	c := script(holderBody(t) + "sleep 0.3; echo done")
	c.WatchInterval = 50 * time.Millisecond
	c.Watch = func() error {
		if calls.Add(1) > 1 {
			return nil
		}
		time.Sleep(900 * time.Millisecond) // past the exit, inside the drain
		return errors.New("lease lost")
	}
	res, err := Run(context.Background(), c)
	reapHolder(t, res.Stdout)
	if !errors.Is(err, ErrPipeHeld) {
		t.Fatalf("err = %v, want ErrPipeHeld", err)
	}
	if res.Exit != 0 {
		t.Errorf("Exit = %d, want 0", res.Exit)
	}
}

// within runs Run in a goroutine and fails the test if it has not returned
// after limit. A Run that hangs is left behind; the test still ends.
func within(t *testing.T, limit time.Duration, c Cmd) (Result, error, time.Duration) {
	t.Helper()
	type outcome struct {
		res Result
		err error
	}
	ch := make(chan outcome, 1)
	start := time.Now()
	go func() {
		res, err := Run(context.Background(), c)
		ch <- outcome{res, err}
	}()
	select {
	case o := <-ch:
		return o.res, o.err, time.Since(start)
	case <-time.After(limit):
		t.Fatalf("Run had not returned after %v (Timeout %v)", limit, c.Timeout)
		return Result{}, nil, 0
	}
}

// hardLimit is far past Timeout plus the pipe wait; only a hang reaches it.
const hardLimit = 8 * time.Second

// blockingReader blocks in Read until release is closed, then reports EOF.
type blockingReader struct{ release chan struct{} }

func (b blockingReader) Read([]byte) (int, error) {
	<-b.release
	return 0, io.EOF
}

// blockingSink blocks in Write until release is closed.
type blockingSink struct {
	release chan struct{}
	entered chan struct{}
}

func (b *blockingSink) Write(p []byte) (int, error) {
	select {
	case b.entered <- struct{}{}:
	default:
	}
	<-b.release
	return len(p), nil
}

func newBlockingSink(t *testing.T) *blockingSink {
	b := &blockingSink{release: make(chan struct{}), entered: make(chan struct{}, 1)}
	t.Cleanup(func() { close(b.release) })
	return b
}

func TestBlockedStdinDoesNotHoldRunPastTheTimeout(t *testing.T) {
	t.Parallel()
	rel := make(chan struct{})
	t.Cleanup(func() { close(rel) })
	c := script("echo up; sleep 30")
	c.Stdin = blockingReader{rel}
	c.Timeout = 200 * time.Millisecond
	res, err, took := within(t, hardLimit, c)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v, want ErrTimeout", err)
	}
	if took > c.Timeout+pipeWait+time.Second {
		t.Errorf("Run took %v", took)
	}
	if string(res.Stdout) != "up\n" || res.Exit != -1 {
		t.Errorf("Result = %+v", res)
	}
}

func TestBlockedStdinDoesNotHoldRunAfterAnOrdinaryExit(t *testing.T) {
	t.Parallel()
	rel := make(chan struct{})
	t.Cleanup(func() { close(rel) })
	c := script("echo hello")
	c.Stdin = blockingReader{rel}
	res, err, took := within(t, hardLimit, c)
	if err != nil || string(res.Stdout) != "hello\n" {
		t.Fatalf("%q, %v", res.Stdout, err)
	}
	if took > time.Second {
		t.Errorf("Run took %v for a command that ended at once", took)
	}
}

func TestStdinFromAnIOPipeThatNeverEnds(t *testing.T) {
	t.Parallel()
	// An io.Pipe whose writer never writes or closes: the usual way a
	// producer goes missing.
	pr, pw := io.Pipe()
	t.Cleanup(func() { pw.Close() })
	c := script("sleep 30")
	c.Stdin = pr
	c.Timeout = 200 * time.Millisecond
	_, err, took := within(t, hardLimit, c)
	if !errors.Is(err, ErrTimeout) || took > c.Timeout+pipeWait+time.Second {
		t.Fatalf("err %v after %v", err, took)
	}
}

func TestBlockedStdoutSinkDoesNotHoldRunPastTheTimeout(t *testing.T) {
	t.Parallel()
	sink := newBlockingSink(t)
	c := script("echo x; sleep 30")
	c.Stdout = sink
	c.Timeout = 200 * time.Millisecond
	res, err, took := within(t, hardLimit, c)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v, want ErrTimeout", err)
	}
	if took > c.Timeout+pipeWait+time.Second {
		t.Errorf("Run took %v", took)
	}
	if len(res.Stdout) != 0 || res.Exit != -1 {
		t.Errorf("Result = %+v", res)
	}
	select {
	case <-sink.entered:
	default:
		t.Error("the sink was never written to")
	}
}

func TestBlockedStdoutSinkAfterAnOrdinaryExitIsPipeHeld(t *testing.T) {
	t.Parallel()
	sink := newBlockingSink(t)
	c := script("echo x")
	c.Stdout = sink
	res, err, took := within(t, hardLimit, c)
	if !errors.Is(err, ErrPipeHeld) {
		t.Fatalf("err = %v, want ErrPipeHeld", err)
	}
	if took < pipeWait-200*time.Millisecond || took > pipeWait+time.Second {
		t.Errorf("Run took %v, want about the pipe wait %v", took, pipeWait)
	}
	if res.Exit != 0 {
		t.Errorf("Exit = %d, want 0", res.Exit)
	}
}

func TestCommandEndsWhenTheStdinFeedStopsReading(t *testing.T) {
	t.Parallel()
	// The command never reads its input and ends; a large input must not
	// keep Run waiting for the feed.
	c := script("echo done")
	c.Stdin = strings.NewReader(strings.Repeat("z", 1<<20))
	res, err, took := within(t, hardLimit, c)
	if err != nil || string(res.Stdout) != "done\n" || took > 2*time.Second {
		t.Fatalf("%q, %v after %v", res.Stdout, err, took)
	}
}

func TestStdinFileIsHandedOn(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "in")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString("from file\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	c := script("read x; echo \"$x\"")
	c.Stdin = f
	res, err := Run(context.Background(), c)
	if err != nil || string(res.Stdout) != "from file\n" {
		t.Fatalf("%q, %v", res.Stdout, err)
	}
}

func TestPipeHeldByAProcessOutsideTheGroup(t *testing.T) {
	t.Parallel()
	// The leader prints and exits 0. A process that left the group holds the
	// pipes for six seconds; a group kill cannot reach it, so only the bound
	// on the pipe wait ends Run.
	c := script(holderBody(t) + "sleep 0.2; echo x")
	res, err, took := within(t, hardLimit, c)
	reapHolder(t, res.Stdout)
	if !errors.Is(err, ErrPipeHeld) {
		t.Fatalf("err = %v, want ErrPipeHeld", err)
	}
	if took < pipeWait-200*time.Millisecond || took > pipeWait+time.Second {
		t.Errorf("Run took %v, want about the pipe wait %v", took, pipeWait)
	}
	if res.Exit != 0 {
		t.Errorf("Exit = %d, want 0", res.Exit)
	}
	f := strings.Fields(string(res.Stdout))
	if len(f) != 2 || f[1] != "x" {
		t.Errorf("Stdout = %q, want the holder's pid and x", res.Stdout)
	}
}

func TestPipeHeldAfterATimeoutKeepsTheTimeout(t *testing.T) {
	t.Parallel()
	c := script(holderBody(t) + "echo x; sleep 30")
	c.Timeout = 200 * time.Millisecond
	res, err, took := within(t, hardLimit, c)
	reapHolder(t, res.Stdout)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v, want ErrTimeout", err)
	}
	if took > c.Timeout+pipeWait+time.Second {
		t.Errorf("Run took %v, want at most Timeout plus the pipe wait", took)
	}
	if res.Exit != -1 || !strings.HasSuffix(string(res.Stdout), "x\n") {
		t.Errorf("Result = %+v, stdout %q", res, res.Stdout)
	}
}

func TestPipeHeldAfterANonZeroExitStaysAnExitError(t *testing.T) {
	t.Parallel()
	// The pause lets the holder leave the group before the leader exits; the
	// group kill would reach it otherwise.
	c := script(holderBody(t) + "echo bad >&2; sleep 0.2; exit 3")
	res, err, took := within(t, hardLimit, c)
	reapHolder(t, res.Stdout)
	var xe *ExitError
	if !errors.As(err, &xe) || xe.Exit != 3 {
		t.Fatalf("err = %v, want an *ExitError with status 3", err)
	}
	if took < pipeWait-200*time.Millisecond || took > pipeWait+time.Second {
		t.Errorf("Run took %v, want about the pipe wait %v", took, pipeWait)
	}
	if string(res.Stderr) != "bad\n" {
		t.Errorf("stderr %q", res.Stderr)
	}
}

// failingReader gives its data, then fails with err.
type failingReader struct {
	data string
	err  error
	read bool
}

func (r *failingReader) Read(p []byte) (int, error) {
	if r.read {
		return 0, r.err
	}
	r.read = true
	return copy(p, r.data), nil
}

func TestStdinReadErrorStopsTheCommandAndIsReturned(t *testing.T) {
	t.Parallel()
	// The command would succeed: it prints "ok" when it reaches EOF. It must
	// not reach it, and the error must come back.
	broke := errors.New("source broke")
	c := script("cat >/dev/null; echo ok")
	c.Stdin = &failingReader{data: "line one\n", err: broke}
	res, err, took := within(t, hardLimit, c)
	if !errors.Is(err, broke) {
		t.Fatalf("err = %v, want it to wrap %v", err, broke)
	}
	if !strings.Contains(err.Error(), "boundedexec: read standard input: ") {
		t.Errorf("err = %q", err)
	}
	if strings.Contains(string(res.Stdout), "ok") {
		t.Errorf("the command was given EOF: stdout %q", res.Stdout)
	}
	if took > 2*time.Second {
		t.Errorf("Run took %v", took)
	}
}

func TestStdinReadErrorWithNoDataBeforeIt(t *testing.T) {
	t.Parallel()
	broke := errors.New("source broke")
	c := script("cat; echo exit-by-itself")
	c.Stdin = &failingReader{err: broke}
	res, err, _ := within(t, hardLimit, c)
	if !errors.Is(err, broke) {
		t.Fatalf("err = %v, stdout %q", err, res.Stdout)
	}
}

func TestStdinWriteErrorIsNotAnError(t *testing.T) {
	t.Parallel()
	// The command closes its input at once and ends well; the large input
	// that cannot be written (EPIPE) is no error.
	c := script("exec <&-; sleep 0.2; echo done")
	c.Stdin = strings.NewReader(strings.Repeat("z", 1<<20))
	res, err, _ := within(t, hardLimit, c)
	if err != nil || string(res.Stdout) != "done\n" {
		t.Fatalf("%q, %v", res.Stdout, err)
	}
}

func TestWatchdogErrorWhileTheLoopIsSlowAfterTheExitCannotWin(t *testing.T) {
	t.Parallel()
	// The command ends by itself. Run's loop is held up right after it saw
	// the exit, and the watchdog fails in that gap. The leader had ended
	// already, so the watchdog must not be the cause.
	var failing, returned = make(chan struct{}), make(chan struct{})
	var once sync.Once
	c := script("echo done")
	c.WatchInterval = 10 * time.Millisecond
	c.Watch = func() error {
		select {
		case <-failing:
			defer once.Do(func() { close(returned) })
			return errors.New("lease lost")
		default:
			return nil
		}
	}
	c.testAfterExit = func() {
		close(failing)
		select {
		case <-returned:
		case <-time.After(2 * time.Second):
		}
		time.Sleep(50 * time.Millisecond) // let stopWatch run
	}
	res, err, _ := within(t, hardLimit, c)
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if string(res.Stdout) != "done\n" || res.Exit != 0 {
		t.Errorf("%q exit %d", res.Stdout, res.Exit)
	}
}
