package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/sandboxfilter"
	"ataniq/internal/terminalconsole/deskgrid"

	"github.com/charmbracelet/x/vt"
	"golang.org/x/sys/unix"
)

func init() {
	// A renderer, as the broker starts it: this test binary with the one
	// argument render.
	childModes[renderArg] = renderMain
	// What a renderer started now holds: its descriptors, its folder and its
	// environment, listed before anything else runs.
	childModes["fds"] = func() int {
		ents, _ := os.ReadDir("/proc/self/fd")
		for _, e := range ents {
			if target, err := os.Readlink("/proc/self/fd/" + e.Name()); err == nil && !strings.HasPrefix(target, "/proc/") {
				fmt.Printf("fd=%s %s\n", e.Name(), strings.SplitN(target, ":", 2)[0])
			}
		}
		wd, _ := os.Getwd()
		fmt.Printf("cwd=%s\nenv=%d\n", wd, len(os.Environ()))
		return 0
	}
	// What the confined process can still do. Each line is a call and the
	// error it gets, or ok.
	childModes["confined"] = func() int {
		if err := confine(); err != nil {
			fmt.Println("UNAVAILABLE", err)
			return 77
		}
		report := func(name string, err error) {
			e := "ok"
			var errno syscall.Errno
			if errors.As(err, &errno) {
				e = map[syscall.Errno]string{unix.EPERM: "EPERM", unix.EACCES: "EACCES", unix.ENOSYS: "ENOSYS"}[errno]
				if e == "" {
					e = errno.Error()
				}
			}
			fmt.Printf("%s=%s\n", name, e)
		}
		for _, d := range []int{unix.AF_UNIX, unix.AF_INET, unix.AF_INET6, unix.AF_NETLINK} {
			fd, err := unix.Socket(d, unix.SOCK_STREAM, 0)
			if err == nil {
				unix.Close(fd)
			}
			report(fmt.Sprintf("socket-%d", d), err)
		}
		_, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
		report("socketpair", err)
		report("connect", unix.Connect(0, &unix.SockaddrUnix{Name: "/run/x"}))
		report("exec", syscall.Exec("/bin/true", []string{"true"}, nil))
		report("exec-sh", syscall.Exec("/bin/sh", []string{"sh", "-c", "echo pwned"}, nil))
		_, _, e := unix.RawSyscall6(unix.SYS_EXECVEAT, ^uintptr(99), 0, 0, 0, 0, 0)
		report("execveat", e)
		pid, _, e := unix.RawSyscall(unix.SYS_FORK, 0, 0, 0)
		if e == 0 && pid == 0 {
			unix.Exit(9)
		}
		report("fork", e)
		_, _, e = unix.RawSyscall(unix.SYS_VFORK, 0, 0, 0)
		report("vfork", e)
		report("kill-parent", unix.Kill(os.Getppid(), 0))
		report("ptrace", unix.PtraceAttach(os.Getppid()))
		for _, p := range []string{"/etc/passwd", "/proc/self/status", "/proc/self/fd", "/", "/dev/null", "/tmp"} {
			fd, err := unix.Open(p, unix.O_RDONLY, 0)
			if err == nil {
				unix.Close(fd)
			}
			report("open-"+p, err)
		}
		fd, err := unix.Open("/tmp/ataniq-desk-probe", unix.O_WRONLY|unix.O_CREAT, 0o600)
		if err == nil {
			unix.Close(fd)
			unix.Unlink("/tmp/ataniq-desk-probe")
		}
		report("create", err)
		report("mkdir", unix.Mkdir("/tmp/ataniq-desk-probe-dir", 0o700))
		report("unlink", unix.Unlink("/etc/passwd"))
		report("chdir", unix.Chdir("/tmp"))
		report("dumpable", unix.Prctl(unix.PR_SET_DUMPABLE, 1, 0, 0, 0))
		// A descriptor already held keeps working.
		var b [4]byte
		_, err = os.Stdin.Read(b[:])
		report("read-held", err)
		_, err = os.Stdout.Write([]byte(""))
		return 0
	}
	// Landlock alone, with the ABI the build requires: the file rights go.
	childModes["landlock"] = func() int {
		abi, err := sandboxfilter.RestrictFiles(minLandlockABI)
		if err != nil {
			fmt.Println("UNAVAILABLE", err)
			return 77
		}
		fmt.Printf("abi=%d\n", abi)
		for _, p := range []string{"/etc/passwd", "/", "/proc/self/status"} {
			fd, err := unix.Open(p, unix.O_RDONLY, 0)
			if err == nil {
				unix.Close(fd)
			}
			fmt.Printf("open-%s=%v\n", p, err)
		}
		return 0
	}

	n4Case("RendererSocketRefused", func(t *testing.T) {
		got := confinedProbe(t)
		for _, k := range []string{"socket-1", "socket-2", "socket-10", "socket-16", "socketpair", "connect"} {
			if got[k] != "EPERM" {
				t.Errorf("%s = %q, want EPERM", k, got[k])
			}
		}
	})
	n4Case("RendererExecRefused", func(t *testing.T) {
		got := confinedProbe(t)
		for _, k := range []string{"exec", "exec-sh", "execveat", "fork", "vfork", "kill-parent", "ptrace", "dumpable"} {
			if got[k] != "EPERM" {
				t.Errorf("%s = %q, want EPERM", k, got[k])
			}
		}
	})
	n4Case("RendererNoFiles", func(t *testing.T) {
		got := confinedProbe(t)
		for _, k := range []string{"open-/etc/passwd", "open-/proc/self/status", "open-/proc/self/fd", "open-/", "open-/dev/null", "open-/tmp", "create", "mkdir", "unlink", "chdir"} {
			if got[k] != "EPERM" && got[k] != "EACCES" {
				t.Errorf("%s = %q, want a refusal", k, got[k])
			}
		}
		// What it was handed keeps working, so it can do its one job.
		if got["read-held"] != "ok" {
			t.Errorf("read of a held pipe = %q", got["read-held"])
		}
		// The file rights are Landlock's, whatever seccomp does.
		out, code := runBin(t, "landlock", nil)
		if code == 77 {
			unavailable(t, out)
		}
		for _, p := range []string{"/etc/passwd", "/", "/proc/self/status"} {
			if !strings.Contains(out, "open-"+p+"=permission denied") {
				t.Errorf("landlock alone, %s: %q", p, out)
			}
		}
	})
	n4Case("RendererFailsClosed", func(t *testing.T) {
		// A confinement that cannot be installed ends the renderer before it
		// reads a byte.
		in := readerFunc(func([]byte) (int, error) { t.Error("the renderer read before it was confined"); return 0, io.EOF })
		var logw bytes.Buffer
		code := runRenderer(in, io.Discard, &logw, renderDeps{checkFDs: func() error { return nil }, confine: func() error { return sandboxfilter.ErrLandlockMissing }})
		if code != renderNoConfine || !strings.Contains(logw.String(), "confinement missing") {
			t.Fatalf("exit %d, log %q", code, logw.String())
		}
		code = runRenderer(in, io.Discard, &logw, renderDeps{checkFDs: func() error { return errors.New("descriptor 7 is open") }, confine: func() error { t.Error("confined after a descriptor check failed"); return nil }})
		if code != renderBadDescrip {
			t.Fatalf("exit %d", code)
		}
		// The real kernel: a renderer that cannot be confined has the state
		// the pane shows. Landlock below the required ABI is the sandboxfilter
		// package's case; here the program is the real one.
		abi, err := sandboxfilter.RestrictFiles(1 << 20) // no kernel has it; nothing is applied
		if !errors.Is(err, sandboxfilter.ErrLandlockABI) && !errors.Is(err, sandboxfilter.ErrLandlockMissing) {
			t.Fatalf("an ABI no kernel has: %d %v", abi, err)
		}
	})
	n4Case("IsRenderer", func(t *testing.T) {
		for args, want := range map[string]bool{
			"ataniq-desk render": true, "-ataniq-desk render": true,
			"ataniq-desk": false, "ataniq-desk -c render": false, "ataniq-desk render x": false,
			"ataniq-desk Render": false, "ataniq-desk -c /usr/lib/ataniq/ataniq-desk": false,
		} {
			if got := isRenderer(strings.Fields(args)); got != want {
				t.Errorf("%q: %v", args, got)
			}
		}
	})
	n4Case("LateRendererInheritsThreeFDs", func(t *testing.T) {
		// The broker holds a connection, files, another lead's renderer and
		// raw pipes: all close-on-exec, as Go opens them.
		stub := newDaemonStub(t)
		conn, err := net.Dial("unix", stub.path)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		f, _ := os.Open("/proc/self/exe")
		defer f.Close()
		pr, pw, _ := os.Pipe()
		defer pr.Close()
		defer pw.Close()
		vs := testViews()
		defer vs.Close()
		if _, err := vs.Open("lead-a", 24, 80); err != nil {
			t.Fatal(err)
		}
		cmd, in, out, logr, err := spawn(os.Args[0], []string{"fds"})
		if err != nil {
			t.Fatal(err)
		}
		defer in.Close()
		defer out.Close()
		defer logr.Close()
		text, _ := io.ReadAll(out)
		if err := cmd.Wait(); err != nil {
			t.Fatal(err)
		}
		var fds []string
		for _, l := range strings.Split(strings.TrimSpace(string(text)), "\n") {
			if strings.HasPrefix(l, "fd=") {
				fds = append(fds, l)
			}
		}
		slices.Sort(fds)
		if want := []string{"fd=0 pipe", "fd=1 pipe", "fd=2 pipe"}; !slices.Equal(fds, want) {
			t.Fatalf("descriptors of a late renderer = %q, want %q (output %q)", fds, want, text)
		}
		if !strings.Contains(string(text), "cwd=/\n") || !strings.Contains(string(text), "env=0\n") {
			t.Errorf("folder or environment: %q", text)
		}
		// The renderer checks that itself, and refuses one that leaks.
		leak, err := unix.Open("/dev/null", unix.O_RDONLY, 0) // no O_CLOEXEC: a broker bug
		if err != nil {
			t.Fatal(err)
		}
		defer unix.Close(leak)
		cmd, in, out, logr, err = spawn(os.Args[0], []string{renderArg})
		if err != nil {
			t.Fatal(err)
		}
		defer in.Close()
		defer out.Close()
		io.Copy(io.Discard, out)
		logText, _ := io.ReadAll(logr)
		err = cmd.Wait()
		if exitCode(err) != renderBadDescrip || !strings.Contains(string(logText), "descriptor") {
			t.Fatalf("a renderer with a leaked descriptor: %v, log %q", err, logText)
		}
	})
	n4Case("InheritedDescriptorNotPassedOn", func(t *testing.T) {
		// A descriptor the broker's starter left open without close-on-exec
		// does not reach a renderer once the broker has cleared it.
		inherited, err := unix.Open("/dev/null", unix.O_RDONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer unix.Close(inherited)
		if err := closeInheritedOnExec(); err != nil {
			t.Fatal(err)
		}
		cmd, in, out, logr, err := spawn(os.Args[0], []string{"fds"})
		if err != nil {
			t.Fatal(err)
		}
		defer in.Close()
		defer out.Close()
		defer logr.Close()
		text, _ := io.ReadAll(out)
		if err := cmd.Wait(); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(text), fmt.Sprintf("fd=%d ", inherited)) {
			t.Fatalf("the renderer inherited descriptor %d: %q", inherited, text)
		}
	})
	n4Case("OneRendererPerLead", func(t *testing.T) {
		vs := NewViews()
		vs.exe = staticTestRenderer(t)
		t.Cleanup(func() {
			closed := make(chan struct{})
			go func() {
				vs.Close()
				close(closed)
			}()
			select {
			case <-closed:
			case <-time.After(30 * time.Second):
				t.Error("timed out closing the lead renderers")
			}
		})
		a, err := vs.Open("lead-a", 5, 20)
		if err != nil {
			t.Fatal(err)
		}
		a2, err := vs.Open("lead-a", 5, 20)
		if err != nil || a2 != a {
			t.Fatalf("a second open of lead-a: %p %p %v", a, a2, err)
		}
		b, err := vs.Open("lead-b", 5, 20)
		if err != nil || b == a || b.cmd.Process.Pid == a.cmd.Process.Pid {
			t.Fatalf("lead-b shares lead-a's renderer: %v", err)
		}
		if err := a.Feed([]byte("alpha secret\r\n")); err != nil {
			t.Fatal(err)
		}
		if err := b.Feed([]byte("bravo\x1b[2;1Hsecond")); err != nil {
			t.Fatal(err)
		}
		waitGrid(t, a, "alpha secret")
		waitGrid(t, b, "second")
		if strings.Contains(gridText(a.Grid()), "bravo") || strings.Contains(gridText(b.Grid()), "alpha") {
			t.Fatalf("one lead's bytes reached the other's picture:\n%s\n%s", gridText(a.Grid()), gridText(b.Grid()))
		}
		// Both run confined: seccomp in filter mode, no new privileges.
		for _, v := range []*View{a, b} {
			status, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", v.cmd.Process.Pid))
			if err != nil {
				t.Fatalf("read live renderer status: %v (state %q, log %q)", err, v.State(), v.Log())
			}
			for _, want := range []string{"Seccomp:\t2", "NoNewPrivs:\t1"} {
				if !strings.Contains(string(status), want) {
					t.Errorf("renderer %d: no %q in its status", v.cmd.Process.Pid, want)
				}
			}
		}
		// A renderer that ended is restarted, three times in ten minutes, and
		// then it is not.
		now := time.Unix(1000, 0)
		vs.now = func() time.Time { return now }
		var previous *View
		for i := 0; i < maxRestarts+1; i++ {
			v, err := vs.Open("lead-c", 5, 20)
			if err != nil {
				t.Fatalf("start %d: %v", i, err)
			}
			if v == previous {
				t.Fatalf("start %d returned the reaped view", i)
			}
			previous = v
			if err := v.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) && !errors.Is(err, syscall.ESRCH) {
				t.Fatalf("kill renderer %d: %v", i, err)
			}
			select {
			case <-v.Done(): // the old process was reaped before the next Open
			case <-time.After(30 * time.Second):
				t.Fatalf("renderer %d was not reaped after kill (log %q)", i, v.Log())
			}
			if v.State() != StateFailed {
				t.Errorf("a killed renderer's state: %q", v.State())
			}
			now = now.Add(time.Minute)
		}
		if _, err := vs.Open("lead-c", 5, 20); !errors.Is(err, ErrRestartCap) {
			t.Fatalf("the fifth start in ten minutes: %v", err)
		}
		now = now.Add(11 * time.Minute)
		if _, err := vs.Open("lead-c", 5, 20); err != nil {
			t.Fatalf("after the window: %v", err)
		}
	})
	n4Case("HostileBytesNoEscapeOut", func(t *testing.T) {
		vs := testViews()
		defer vs.Close()
		v, err := vs.Open("lead-h", 6, 30)
		if err != nil {
			t.Fatal(err)
		}
		hostile := "\x1b]52;c;QUFBQQ==\x07" + // clipboard write
			"\x1b]0;TITLE-SPOOF\x07\x1b]8;;https://evil.example/\x07LINK\x1b]8;;\x07" +
			"\x1bP1$r0m\x1b\\\x1bPq#0;2;0;0;0#0~-\x1b\\" + // DCS, sixel
			"\x1b_Gf=24,s=1,v=1,a=T;AAAA\x1b\\" + // kitty graphics
			"\x1b[6n\x1b[c\x1b[?1049h\x1b[?25l\x1b[?1000h\x1b[2J\x1b[999;999H\x1b[2;1H" +
			"\x9b31m\x9d0;C1TITLE\x9c\x90x\x9c" + // C1 controls
			"\x07\x08\x0b\x0c\x00\x7f" + // C0
			"\xff\xfe\xc3\x28" + // invalid UTF-8
			"a‍b‮c de" + // joiner, bidi override, separator, private use
			"\x1b[31;1;4mRED\x1b[0m\x1b[38;2;1;2;3mRGB\x1b[48;5;200mIDX\x1b[0m" +
			strings.Repeat("W", 100) + "\r\nvisible"
		if err := v.Feed([]byte(hostile)); err != nil {
			t.Fatal(err)
		}
		waitGrid(t, v, "visible")
		g := v.Grid()
		text := gridText(g)
		for _, bad := range []string{"QUFBQQ", "TITLE", "SPOOF", "evil.example", "C1TITLE", "AAAA"} {
			if strings.Contains(text, bad) {
				t.Errorf("a control string's payload %q was drawn:\n%s", bad, text)
			}
		}
		if len(g.Rows) != 6 {
			t.Errorf("%d rows in a pane of 6", len(g.Rows))
		}
		// What the broker writes for it, into a pane of a larger screen.
		pane := deskgrid.Rect{Row: 3, Col: 4, Rows: 6, Cols: 30}
		var fill []byte
		for y := 1; y <= 12; y++ {
			fill = deskgrid.MoveTo(fill, y, 1)
			fill = append(fill, strings.Repeat("#", 40)...)
		}
		out := deskgrid.Draw(nil, pane, g)
		rest := regexp.MustCompile(`\x1b\[[0-9;]*[Hm]`).ReplaceAll(out, nil)
		for _, r := range string(rest) {
			if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || !deskgrid.Printable(r) {
				t.Fatalf("the drawn bytes hold %#x: %q", r, out)
			}
		}
		if bytes.Count(out, []byte{0x1b}) != bytes.Count(out, []byte("\x1b[")) {
			t.Error("an ESC that is not a sequence of the broker's own")
		}
		e := vt.NewEmulator(40, 12)
		defer e.Close()
		go io.Copy(io.Discard, e)
		e.Write([]byte("\x1b[?7l"))
		e.Write(fill)
		e.Write(out)
		for y := range 12 {
			for x := range 40 {
				in := y >= 2 && y < 8 && x >= 3 && x < 33
				c := e.CellAt(x, y)
				if !in && (c == nil || c.Content != "#") {
					t.Fatalf("cell (%d,%d) outside the pane was changed to %+v", x, y, c)
				}
			}
		}
	})
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(b []byte) (int, error) { return f(b) }

// Match the shipped renderer. A cgo test child can abort when glibc
// tries to register rseq on a new thread after confinement.
func staticTestRenderer(t *testing.T) string {
	t.Helper()
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "CGO_ENABLED" && setting.Value == "0" {
				return os.Args[0]
			}
		}
	}
	exe := filepath.Join(t.TempDir(), "renderer.test")
	build := exec.CommandContext(t.Context(), "sh", "../../scripts/go-tool.sh", "test", "-c", "-o", exe, "./cmd/ataniq-desk/")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build static renderer test child: %v\n%s", err, out)
	}
	return exe
}

// testViews is a renderer manager that starts this test binary as the renderer.
func testViews() *Views {
	vs := NewViews()
	vs.exe, vs.args = os.Args[0], []string{renderArg}
	return vs
}

func gridText(g *deskgrid.Grid) string {
	if g == nil {
		return ""
	}
	var lines []string
	for _, row := range g.Rows {
		var b strings.Builder
		for _, c := range row {
			b.WriteRune(c.Rune)
		}
		lines = append(lines, strings.TrimRight(b.String(), " "))
	}
	return strings.Join(lines, "\n")
}

func waitGrid(t *testing.T, v *View, want string) {
	t.Helper()
	timeout := time.NewTimer(30 * time.Second)
	defer timeout.Stop()
	for {
		// Once Done closes, the last grid and exit status are final.
		ended := v.ended()
		if strings.Contains(gridText(v.Grid()), want) {
			return
		}
		if ended {
			t.Fatalf("the renderer ended (%s, %s, log %q) before %q appeared", v.State(), v.cmd.ProcessState, v.Log(), want)
		}
		select {
		case <-v.Updated():
		case <-v.Done():
		case <-timeout.C:
			t.Fatalf("timed out waiting for %q in\n%s", want, gridText(v.Grid()))
		}
	}
}

// unavailable skips a case the host cannot confine, unless the run requires
// confinement.
func unavailable(t *testing.T, reason string) {
	t.Helper()
	if os.Getenv("ATANIQ_REQUIRE_SECCOMP") == "1" {
		t.Fatal(reason)
	}
	t.Skip(reason)
}

// runBin runs a test child with a pipe on stdin that holds bytes and
// returns its output and exit code.
func runBin(t *testing.T, mode string, env []string) (string, int) {
	t.Helper()
	exe := os.Args[0]
	if mode == "confined" {
		exe = staticTestRenderer(t)
	}
	cmd := exec.Command(exe, mode)
	cmd.Env = env
	cmd.Dir = t.TempDir()
	cmd.Stdin = strings.NewReader("data")
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatal(err)
		}
		code = ee.ExitCode()
	}
	if code != 0 && code != 77 {
		t.Fatalf("child %s: exit %d (%s)\n%s%s", mode, code, cmd.ProcessState, out.String(), stderr.String())
	}
	return out.String(), code
}

// confinedProbe runs the confined child once for the cases that read it.
func confinedProbe(t *testing.T) map[string]string {
	t.Helper()
	out, code := runBin(t, "confined", []string{})
	if code == 77 {
		unavailable(t, out)
	}
	got := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		k, v, _ := strings.Cut(l, "=")
		got[k] = v
	}
	if len(got) < 20 {
		t.Fatalf("the confined child printed %q", out)
	}
	return got
}
