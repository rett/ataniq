//go:build linux

package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadsandbox/assert"
)

// relRig runs runInside in this process with a report pipe and a release
// pipe, a fake system and a fake launch, so that nothing is executed. The
// probe gets a close-on-exec copy of each pipe end it takes (rep, rel), so
// that the test can tell whether the probe closed that number; the test keeps
// the other ends. No case runs in parallel: a number the probe closed must not
// be reused by another test before it is looked at.
type relRig struct {
	t    *testing.T
	h    *insideHarness
	spec string
	// repR is the test's read end of the report pipe; rep is the probe's
	// copy of its write end (the test's own copy is closed at once).
	repR, rep int
	// relR and relW are the test's ends of the release pipe; rel is the
	// probe's copy of its read end. relW is -1 once closed.
	relR, relW, rel int
	// launchFDs are the report descriptor numbers launch was called with.
	launchFDs []int
	// inLaunch runs inside the fake launch, before it returns 0.
	inLaunch func()
}

// rigPipe makes a pipe with unix.Pipe2, both ends close-on-exec.
func rigPipe(t *testing.T) (r, w int) {
	t.Helper()
	var p [2]int
	if err := unix.Pipe2(p[:], unix.O_CLOEXEC); err != nil {
		t.Fatal(err)
	}
	return p[0], p[1]
}

// dupCloexec is a close-on-exec copy of fd, at 3 or above.
func dupCloexec(t *testing.T, fd int) int {
	t.Helper()
	n, err := unix.FcntlInt(uintptr(fd), unix.F_DUPFD_CLOEXEC, 3)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// isOpen says the descriptor number is open in this process.
func isOpen(fd int) bool {
	_, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
	return !errors.Is(err, unix.EBADF)
}

func newRelRig(t *testing.T) *relRig {
	t.Helper()
	g := &relRig{t: t, h: newHarness(t)}
	g.spec = writeSpec(t, g.h.spec)
	var w int
	g.repR, w = rigPipe(t)
	g.rep = dupCloexec(t, w)
	unix.Close(w)
	g.relR, g.relW = rigPipe(t)
	g.rel = dupCloexec(t, g.relR)
	t.Cleanup(func() {
		unix.Close(g.repR)
		unix.Close(g.relR)
		g.closeW()
	})
	return g
}

// closeW closes the test's write end of the release pipe, once.
func (g *relRig) closeW() {
	if g.relW >= 0 {
		unix.Close(g.relW)
		g.relW = -1
	}
}

// write writes b to the release pipe in full.
func (g *relRig) write(b []byte) {
	if err := writeAll(func(p []byte) (int, error) { return unix.Write(g.relW, p) }, b); err != nil {
		g.t.Errorf("writing the release pipe: %v", err)
	}
}

// holder plays the holder: it reads the report line one byte at a time to its
// newline and gives it to send, which writes what the case writes to the
// release pipe. It returns the line it read on the channel. It opens no
// descriptor.
func (g *relRig) holder(send func(line []byte)) <-chan []byte {
	done := make(chan []byte, 1)
	go func() {
		var line []byte
		var one [1]byte
		for {
			n, err := unix.Read(g.repR, one[:])
			if err == unix.EINTR {
				continue
			}
			if err != nil || n == 0 {
				break
			}
			line = append(line, one[0])
			if one[0] == '\n' {
				break
			}
		}
		if bytes.HasSuffix(line, []byte("\n")) {
			send(line)
		}
		done <- line
	}()
	return done
}

// frame is the frame a holder makes from the line it read.
func (g *relRig) frame(line []byte) []byte {
	f, err := assert.ReleaseFrame(g.h.spec.Digest, line)
	if err != nil {
		g.t.Fatal(err)
	}
	return f
}

// runArgs runs runInside with the arguments before "--" and returns the exit
// status and standard error. A probe that does not return is a failure.
func (g *relRig) runArgs(opts ...string) (int, string) {
	g.t.Helper()
	var buf bytes.Buffer
	d := insideDeps{
		system:  func(assert.Spec) assert.System { return g.h.system },
		environ: func() []string { return []string{"A=1", "B=2"} },
		launch: func(agent, env []string, fd int, _ io.Writer) int {
			g.h.launchN++
			g.launchFDs = append(g.launchFDs, fd)
			if g.inLaunch != nil {
				g.inLaunch()
			}
			return 0
		},
	}
	args := append(append([]string(nil), opts...), "--", testExe(g.t), "-x")
	done := make(chan int, 1)
	go func() { done <- runInside(args, &buf, d) }()
	select {
	case code := <-done:
		return code, buf.String()
	case <-time.After(guard):
		g.t.Fatal("runInside did not return")
		return 0, ""
	}
}

// run runs the probe with the rig's report pipe, and its release pipe when
// release is true.
func (g *relRig) run(release bool) (int, string) {
	opts := []string{"--spec", g.spec, "--report-fd", strconv.Itoa(g.rep)}
	if release {
		opts = append(opts, "--release-fd", strconv.Itoa(g.rel))
	}
	return g.runArgs(opts...)
}

// closedByProbe says the probe closed its copies of the report and release
// descriptors.
func (g *relRig) closedByProbe() {
	g.t.Helper()
	if isOpen(g.rep) || isOpen(g.rel) {
		g.t.Errorf("the probe left a descriptor open: report %v release %v", isOpen(g.rep), isOpen(g.rel))
	}
}

// readAvailable reads what the test's read end of fd holds now, without
// waiting.
func readAvailable(t *testing.T, fd int) []byte {
	t.Helper()
	if err := unix.SetNonblock(fd, true); err != nil {
		t.Fatal(err)
	}
	var out []byte
	buf := make([]byte, 4096)
	for {
		n, err := unix.Read(fd, buf)
		if err == unix.EINTR {
			continue
		}
		if n <= 0 || err != nil {
			return out
		}
		out = append(out, buf[:n]...)
	}
}

func TestProbeRelease(t *testing.T) {
	t.Run("NoDescriptorUnchanged", func(t *testing.T) {
		g := newRelRig(t)
		g.inLaunch = func() {
			fl, err := unix.FcntlInt(uintptr(g.rep), unix.F_GETFD, 0)
			if err != nil || fl&unix.FD_CLOEXEC == 0 {
				t.Errorf("the report descriptor at launch: flags %#x %v", fl, err)
			}
		}
		done := g.holder(func([]byte) {})
		code, stderr := g.run(false)
		if code != 0 || stderr != "" || g.h.launchN != 1 || !slices.Equal(g.launchFDs, []int{g.rep}) {
			t.Fatalf("code %d stderr %q launched %d with %v", code, stderr, g.h.launchN, g.launchFDs)
		}
		if !isOpen(g.rep) {
			t.Fatal("the report descriptor was closed")
		}
		unix.Close(g.rep)
		if _, err := assert.ParseProbeLine(<-done); err != nil {
			t.Error(err)
		}
		if !isOpen(g.rel) {
			t.Error("a descriptor that was not given was closed")
		}
		unix.Close(g.rel)
	})

	t.Run("CompleteFrameReleasesOnce", func(t *testing.T) {
		g := newRelRig(t)
		g.inLaunch = func() {
			for _, fd := range []int{g.rel, g.rep} {
				if _, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); !errors.Is(err, unix.EBADF) {
					t.Errorf("descriptor %d at launch: %v, want EBADF", fd, err)
				}
			}
		}
		done := g.holder(func(line []byte) { g.write(g.frame(line)) })
		code, stderr := g.run(true)
		if code != 0 || stderr != "" || g.h.launchN != 1 || !slices.Equal(g.launchFDs, []int{-1}) {
			t.Fatalf("code %d stderr %q launched %d with %v", code, stderr, g.h.launchN, g.launchFDs)
		}
		if _, err := assert.ParseProbeLine(<-done); err != nil {
			t.Error(err)
		}
		g.closedByProbe()
	})

	t.Run("FrameInPiecesReleasesOnce", func(t *testing.T) {
		g := newRelRig(t)
		done := g.holder(func(line []byte) {
			f := g.frame(line)
			for _, n := range []int{1, 7, 100} {
				g.write(f[:n])
				f = f[n:]
				time.Sleep(10 * time.Millisecond)
			}
			g.write(f)
		})
		code, stderr := g.run(true)
		<-done
		if code != 0 || stderr != "" || g.h.launchN != 1 || !slices.Equal(g.launchFDs, []int{-1}) {
			t.Fatalf("code %d stderr %q launched %d with %v", code, stderr, g.h.launchN, g.launchFDs)
		}
		g.closedByProbe()
	})

	t.Run("PartialFrameReleasesNothing", func(t *testing.T) {
		for _, n := range []int{0, 1, 93, 165} {
			t.Run(strconv.Itoa(n), func(t *testing.T) {
				g := newRelRig(t)
				done := g.holder(func(line []byte) {
					g.write(g.frame(line)[:n])
					g.closeW()
				})
				code, stderr := g.run(true)
				<-done
				if code != exitNotReleased || g.h.launchN != 0 {
					t.Fatalf("code %d launched %d stderr %q", code, g.h.launchN, stderr)
				}
				oneLine(t, stderr)
				want := fmt.Sprintf("ataniq-probe: not released: end of file after %d of %d bytes; the agent is not started\n", n, assert.ReleaseFrameBytes)
				if stderr != want {
					t.Errorf("stderr %q, want %q", stderr, want)
				}
				g.closedByProbe()
			})
		}
	})

	t.Run("WrongFrameReleasesNothing", func(t *testing.T) {
		upper := func(f []byte) []byte {
			i := bytes.Index(f, []byte("report=")) + len("report=")
			return append(append(bytes.Clone(f[:i]), bytes.ToUpper(f[i:len(f)-1])...), '\n')
		}
		for name, wrong := range map[string]func(g *relRig, line []byte) []byte{
			"another spec digest": func(g *relRig, line []byte) []byte {
				f, _ := assert.ReleaseFrame(strings.Repeat("cd", 32), line)
				return f
			},
			"another report digest": func(g *relRig, line []byte) []byte {
				other := bytes.Replace(line, []byte(`"version"`), []byte(`"version" `), 1)
				return g.frame(other)
			},
			"another prefix": func(g *relRig, line []byte) []byte {
				return bytes.Replace(g.frame(line), []byte("ATANIQ-PROBE-RELEASE"), []byte("ATANIQ-PROBE-RELEASX"), 1)
			},
			"v2": func(g *relRig, line []byte) []byte {
				return bytes.Replace(g.frame(line), []byte(" v1 "), []byte(" v2 "), 1)
			},
			"upper-case hex": func(g *relRig, line []byte) []byte { return upper(g.frame(line)) },
			"CRLF": func(g *relRig, line []byte) []byte {
				f := g.frame(line)
				return append(bytes.Clone(f[:len(f)-1]), '\r', '\n')
			},
			"an extra space": func(g *relRig, line []byte) []byte {
				return bytes.Replace(g.frame(line), []byte(" spec="), []byte("  spec="), 1)
			},
			"an early newline": func(g *relRig, line []byte) []byte { return append(bytes.Clone(g.frame(line)[:100]), '\n') },
		} {
			t.Run(name, func(t *testing.T) {
				g := newRelRig(t)
				done := g.holder(func(line []byte) {
					f := wrong(g, line)
					if bytes.Equal(f, g.frame(line)) {
						t.Errorf("the wrong frame is the right one: %q", f)
					}
					g.write(f)
					g.closeW()
				})
				code, stderr := g.run(true)
				<-done
				if code != exitNotReleased || g.h.launchN != 0 {
					t.Fatalf("code %d launched %d stderr %q", code, g.h.launchN, stderr)
				}
				oneLine(t, stderr)
				if !strings.HasPrefix(stderr, "ataniq-probe: not released: ") || !strings.HasSuffix(stderr, "; the agent is not started\n") {
					t.Errorf("stderr %q", stderr)
				}
				g.closedByProbe()
			})
		}
	})

	t.Run("ReplayReleasesOnce", func(t *testing.T) {
		g := newRelRig(t)
		var f []byte
		done := g.holder(func(line []byte) {
			f = g.frame(line)
			g.write(append(bytes.Clone(f), f...))
			g.closeW()
		})
		code, stderr := g.run(true)
		<-done
		if code != 0 || stderr != "" || g.h.launchN != 1 {
			t.Fatalf("code %d stderr %q launched %d", code, stderr, g.h.launchN)
		}
		g.closedByProbe()
		if rest := readAvailable(t, g.relR); !bytes.Equal(rest, f) {
			t.Errorf("the pipe holds %d bytes after the release, want the second frame's %d: %q", len(rest), len(f), rest)
		}
	})

	t.Run("FailedChecksReadNoRelease", func(t *testing.T) {
		g := newRelRig(t)
		g.h.system.env = []string{"HOME=/home/lead", "EXTRA=1"} // assertion 2 fails
		f := g.frame(assert.EncodeLine(assert.RunInside(g.h.spec, g.h.system)))
		g.write(f)
		done := g.holder(func([]byte) {})
		code, _ := g.run(true)
		if code != exitFailed || g.h.launchN != 0 {
			t.Fatalf("code %d launched %d", code, g.h.launchN)
		}
		if isOpen(g.rel) {
			t.Error("the release descriptor is still open")
		}
		if !isOpen(g.rep) {
			t.Fatal("the report descriptor was closed after a failed report")
		}
		unix.Close(g.rep)
		if rep, err := assert.ParseProbeLine(<-done); err != nil || !assert.Failed(rep, g.h.spec) {
			t.Errorf("report: %v", err)
		}
		if rest := readAvailable(t, g.relR); !bytes.Equal(rest, f) {
			t.Errorf("the pipe holds %q, want the whole frame", rest)
		}
	})

	t.Run("DescriptorRefusedBeforeReport", func(t *testing.T) {
		dir := t.TempDir()
		file := filepath.Join(dir, "file")
		if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		fifo := filepath.Join(dir, "fifo")
		if err := unix.Mkfifo(fifo, 0o600); err != nil {
			t.Fatal(err)
		}
		open := func(path string, flags int) func(*testing.T, *relRig) int {
			return func(t *testing.T, _ *relRig) int {
				fd, err := unix.Open(path, flags|unix.O_CLOEXEC, 0)
				if err != nil {
					t.Fatal(err)
				}
				return fd
			}
		}
		for _, c := range []struct {
			name string
			fd   func(*testing.T, *relRig) int
			want string
		}{
			{"not open", func(*testing.T, *relRig) int { return 777 }, "cannot use the release descriptor 777: bad file descriptor"},
			{"the report's own number", func(_ *testing.T, g *relRig) int { return g.rep }, "usage: the release descriptor must differ from the report descriptor"},
			{"a regular file", open(file, unix.O_RDONLY), "not a pipe or a FIFO"},
			{"a pipe's write end", func(t *testing.T, g *relRig) int { return dupCloexec(t, g.relW) }, "not open read-only"},
			{"a FIFO opened O_RDWR", open(fifo, unix.O_RDWR), "not open read-only"},
			{"a FIFO opened O_PATH", open(fifo, unix.O_PATH), "O_PATH"},
		} {
			t.Run(c.name, func(t *testing.T) {
				g := newRelRig(t)
				fd := c.fd(t, g)
				wasOpen := isOpen(fd)
				code, stderr := g.runArgs("--spec", g.spec, "--report-fd", strconv.Itoa(g.rep), "--release-fd", strconv.Itoa(fd))
				if code != exitSetup || g.h.launchN != 0 {
					t.Fatalf("code %d launched %d stderr %q", code, g.h.launchN, stderr)
				}
				oneLine(t, stderr)
				if !strings.Contains(stderr, c.want) {
					t.Errorf("stderr %q does not contain %q", stderr, c.want)
				}
				if wasOpen && !isOpen(fd) {
					t.Errorf("the probe closed descriptor %d", fd)
				}
				if !isOpen(g.rep) {
					t.Fatal("the report descriptor was closed")
				}
				unix.Close(g.rep)
				if report := readAvailable(t, g.repR); len(report) != 0 {
					t.Errorf("a report was written: %q", report)
				}
				if fd != g.rep && wasOpen {
					unix.Close(fd)
				}
				unix.Close(g.rel)
			})
		}
	})

	t.Run("RuntimeDescriptorRefused", func(t *testing.T) {
		pr, pw, err := os.Pipe() // so that the runtime's poller exists
		if err != nil {
			t.Fatal(err)
		}
		defer pr.Close()
		defer pw.Close()
		entries, err := os.ReadDir("/proc/self/fd")
		if err != nil {
			t.Fatal(err)
		}
		epoll := -1
		for _, e := range entries {
			n, err := strconv.Atoi(e.Name())
			if err != nil {
				continue
			}
			if link, err := os.Readlink("/proc/self/fd/" + e.Name()); err == nil && link == "anon_inode:[eventpoll]" {
				epoll = n
				break
			}
		}
		if epoll < minFD {
			t.Fatalf("no eventpoll descriptor of the runtime in /proc/self/fd (found %d)", epoll)
		}
		g := newRelRig(t)
		code, stderr := g.runArgs("--spec", g.spec, "--report-fd", strconv.Itoa(g.rep), "--release-fd", strconv.Itoa(epoll))
		if code != exitSetup || g.h.launchN != 0 || !strings.Contains(stderr, "Go runtime's own") {
			t.Fatalf("code %d launched %d stderr %q", code, g.h.launchN, stderr)
		}
		oneLine(t, stderr)
		if !isOpen(epoll) {
			t.Fatal("the probe closed the runtime's descriptor")
		}
		unix.Close(g.rep)
		if report := readAvailable(t, g.repR); len(report) != 0 {
			t.Errorf("a report was written: %q", report)
		}
		unix.Close(g.rel)
	})

	t.Run("NonBlockingDescriptorWaits", func(t *testing.T) {
		g := newRelRig(t)
		if err := unix.SetNonblock(g.rel, true); err != nil {
			t.Fatal(err)
		}
		done := g.holder(func(line []byte) {
			time.Sleep(50 * time.Millisecond)
			g.write(g.frame(line))
		})
		code, stderr := g.run(true)
		<-done
		if code != 0 || stderr != "" || g.h.launchN != 1 || !slices.Equal(g.launchFDs, []int{-1}) {
			t.Fatalf("code %d stderr %q launched %d with %v", code, stderr, g.h.launchN, g.launchFDs)
		}
		g.closedByProbe()
	})

	t.Run("ParseReleaseFD", func(t *testing.T) {
		for _, c := range []struct {
			args    []string
			release int
			agent   string
		}{
			{[]string{"--spec", "/s", "--report-fd", "3", "--", "/a"}, 0, "/a"},
			{[]string{"--release-fd", "5", "--spec", "/s", "--report-fd", "3", "--", "/a"}, 5, "/a"},
			{[]string{"--spec", "/s", "--release-fd", "1023", "--report-fd", "3", "--", "/a"}, 1023, "/a"},
			{[]string{"--spec", "/s", "--report-fd", "4", "--release-fd", "3", "--", "/a"}, 3, "/a"},
			{[]string{"--spec", "/s", "--report-fd", "3", "--", "/a", "--release-fd", "5"}, 0, "/a --release-fd 5"},
		} {
			a, err := parseInside(c.args)
			if err != nil || a.ReleaseFD != c.release || strings.Join(a.Agent, " ") != c.agent {
				t.Errorf("%q: %+v %v", c.args, a, err)
			}
		}
		for _, c := range []struct {
			args []string
			want string
		}{
			{[]string{"--spec", "/s", "--report-fd", "3", "--release-fd", "4", "--release-fd", "5", "--", "/a"}, "--release-fd is given twice"},
			{[]string{"--spec", "/s", "--report-fd", "3", "--release-fd"}, "--release-fd needs a value"},
			{[]string{"--spec", "/s", "--report-fd", "3", "--release-fd", "--", "/a"}, "--release-fd needs a value"},
			{[]string{"--spec", "/s", "--report-fd", "3", "--release-fd", "0", "--", "/a"}, `--release-fd "0": is not a descriptor number from 3 to 1023`},
			{[]string{"--spec", "/s", "--report-fd", "3", "--release-fd", "03", "--", "/a"}, `--release-fd "03": is not a descriptor number from 3 to 1023`},
			{[]string{"--spec", "/s", "--report-fd", "3", "--release-fd", "1024", "--", "/a"}, `--release-fd "1024": is not a descriptor number from 3 to 1023`},
			{[]string{"--spec", "/s", "--report-fd", "3", "--release-fd", "x", "--", "/a"}, `--release-fd "x": is not a descriptor number from 3 to 1023`},
			{[]string{"--spec", "/s", "--report-fd", "7", "--release-fd", "7", "--", "/a"}, "the release descriptor must differ from the report descriptor"},
			{[]string{"--release-fd", "7", "--spec", "/s", "--report-fd", "7", "--", "/a"}, "the release descriptor must differ from the report descriptor"},
		} {
			_, err := parseInside(c.args)
			var ue *usageError
			if !errors.As(err, &ue) || err.Error() != c.want {
				t.Errorf("%q: got %v, want the usage error %q", c.args, err, c.want)
			}
		}
	})
}

// releaseWriter is the test's write end of the release pipe of a probe
// started with runOpts.withRelease.
func releaseWriter(t *testing.T, r *probeRun) *os.File {
	t.Helper()
	if r.relW == nil {
		t.Fatal("the probe was started without a release pipe")
	}
	return r.relW
}

func TestInsideRelease(t *testing.T) {
	t.Run("ReleasedAgentRuns", func(t *testing.T) {
		spec := testSpec(t)
		r := startInside(t, runOpts{mode: modeFake, leak: 2, exit: 7, withRelease: true}, writeSpec(t, spec), "3")
		// End-of-file after the one line: the probe closed its writer before
		// it waits, and the agent has not started.
		line := r.readReport()
		r.noAgent()
		w := releaseWriter(t, r)
		f, err := assert.ReleaseFrame(spec.Digest, line)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(f); err != nil {
			t.Fatal(err)
		}
		if code := r.wait(); code != 7 {
			t.Fatalf("exit %d, want the agent's 7 (stderr: %s)", code, r.stderr)
		}
		a := r.agent()
		if a.PID != r.cmd.Process.Pid {
			t.Errorf("the agent is pid %d, not the probe's %d", a.PID, r.cmd.Process.Pid)
		}
		if len(a.FDs) != 0 {
			t.Errorf("the agent has descriptors above 2: %+v", a.FDs)
		}
		if !slices.Equal(sorted(a.Env), sorted(r.env)) {
			t.Errorf("environment %q, want %q", a.Env, r.env)
		}
	})

	t.Run("EOFStartsNothing", func(t *testing.T) {
		r := startInside(t, runOpts{mode: modeFake, withRelease: true}, writeSpec(t, testSpec(t)), "3")
		r.readReport()
		releaseWriter(t, r).Close()
		if code := r.wait(); code != exitNotReleased {
			t.Fatalf("exit %d, want %d (stderr: %s)", code, exitNotReleased, r.stderr)
		}
		oneLine(t, r.stderr.String())
		if !strings.Contains(r.stderr.String(), "not released: end of file after 0 of 166 bytes") {
			t.Errorf("stderr %q", r.stderr)
		}
		r.noAgent()
	})

	t.Run("WrongFrameStartsNothing", func(t *testing.T) {
		spec := testSpec(t)
		r := startInside(t, runOpts{mode: modeFake, withRelease: true}, writeSpec(t, spec), "3")
		line := r.readReport()
		other := bytes.Replace(line, []byte(`"version"`), []byte(`"version" `), 1)
		f, err := assert.ReleaseFrame(spec.Digest, other)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := releaseWriter(t, r).Write(f); err != nil {
			t.Fatal(err)
		}
		if code := r.wait(); code != exitNotReleased {
			t.Fatalf("exit %d, want %d (stderr: %s)", code, exitNotReleased, r.stderr)
		}
		oneLine(t, r.stderr.String())
		if !strings.Contains(r.stderr.String(), "the frame differs from this attempt's at byte ") {
			t.Errorf("stderr %q", r.stderr)
		}
		r.noAgent()
	})

	t.Run("WaitingParentReleased", func(t *testing.T) {
		master, slave := openPTY(t)
		spec := testSpec(t)
		r := startInside(t, runOpts{mode: modeFake, tty: slave, hold: true, setpgid: true, exit: 5, leak: 1, withRelease: true}, writeSpec(t, spec), "3")
		slave.Close()
		line := r.readReport()
		r.noAgent()
		f, err := assert.ReleaseFrame(spec.Digest, line)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := releaseWriter(t, r).Write(f); err != nil {
			t.Fatal(err)
		}
		waitReady(t, master)
		a := r.agent()
		if a.PID == r.cmd.Process.Pid {
			t.Errorf("setsid is refused for a group leader, yet the agent is the probe")
		}
		checkNewSession(t, a)
		release(t, master)
		if code := r.wait(); code != 5 {
			t.Errorf("exit %d, want the agent's 5", code)
		}
	})
}
