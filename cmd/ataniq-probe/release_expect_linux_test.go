//go:build linux

package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/mountpoints"
	"ataniq/internal/leadsandbox/plan"
	"ataniq/internal/leadsandbox/profile"
)

// The tests of --release-expect. The release descriptor of the managed form is
// the gate connection: a unix stream socket the test makes with
// golang.org/x/sys/unix, one end the probe's (at the report number and at the
// release number, as the pass-through step places it) and the other the
// holder's, which the test plays. The in-process cases give the probe
// close-on-exec copies of its end and close the test's own, so that end of
// file at the holder's end means the probe closed both numbers; where a case
// must look at what the probe left unread it keeps one more copy. Nothing
// here waits to prove that something did not happen: "nothing was read" is a
// peek on the kept copy, "the agent did not run" is the launch count or
// noAgent, and "end of file" is a read that does not block and returns 0.

const (
	// gateIntent is obvious test bytes: 32 lower-case hex digits.
	gateIntent = "0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a"
	// gateEpoch is a role epoch of test bytes.
	gateEpoch = 7
)

// gateRig is the in-process rig: runInside with a fake system and a fake
// launch, a report line written to one socket and a frame read from it.
type gateRig struct {
	*relRig
	// hold is the holder's end of the connection.
	hold int
	// keep is the test's copy of the probe's end, or -1.
	keep int
	// ino is the inode of the connection, with which a cleanup tells whether a
	// number is still the probe's end.
	ino  uint64
	bind assert.ReleaseBinding
}

// newGateRig makes the connection. The probe gets rep and rel, two copies of
// its end; the test keeps a third when keep is true, and none else.
func newGateRig(t *testing.T, keep bool) *gateRig {
	t.Helper()
	h := newHarness(t)
	p, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	must(t, err)
	var st unix.Stat_t
	must(t, unix.Fstat(p[1], &st))
	g := &gateRig{
		relRig: &relRig{t: t, h: h, spec: writeSpec(t, h.spec)},
		hold:   p[0], keep: -1, ino: st.Ino,
		bind: assert.ReleaseBinding{RoleEpoch: gateEpoch, Intent: gateIntent, Digest: h.spec.Digest},
	}
	g.rep = dupCloexec(t, p[1])
	g.rel = dupCloexec(t, p[1])
	if keep {
		g.keep = p[1]
	} else {
		unix.Close(p[1])
	}
	t.Cleanup(func() {
		unix.Close(g.hold)
		for _, fd := range []int{g.keep, g.rep, g.rel} {
			g.closeIfMine(fd)
		}
	})
	return g
}

// closeIfMine closes fd when it is still an end of the connection: a number
// the probe closed may be another file's by now.
func (g *gateRig) closeIfMine(fd int) {
	var st unix.Stat_t
	if fd >= 0 && unix.Fstat(fd, &st) == nil && st.Mode&unix.S_IFMT == unix.S_IFSOCK && st.Ino == g.ino {
		unix.Close(fd)
	}
}

func (g *gateRig) arg() string {
	a, err := g.bind.Arg()
	must(g.t, err)
	return a
}

// run runs the probe with the connection at the report and release numbers.
func (g *gateRig) run() (int, string) {
	g.t.Helper()
	return g.runArgs("--spec", g.spec, "--report-fd", strconv.Itoa(g.rep),
		"--release-fd", strconv.Itoa(g.rel), optReleaseExpect, g.arg())
}

// bound is the frame of the binding and the line.
func (g *gateRig) bound(b assert.ReleaseBinding, line []byte) []byte {
	g.t.Helper()
	f, err := assert.BoundReleaseFrame(b, line)
	must(g.t, err)
	return f
}

// send writes b to the probe in full, never raising SIGPIPE.
func (g *gateRig) send(b []byte) {
	g.t.Helper()
	for len(b) > 0 {
		n, err := unix.SendmsgN(g.hold, b, nil, nil, unix.MSG_NOSIGNAL)
		if err == unix.EINTR {
			continue
		}
		must(g.t, err)
		b = b[n:]
	}
}

// holderRuns plays the holder: it reads the report line one byte at a time to
// its newline and gives it to act, then returns the line on the channel.
func (g *gateRig) holderRuns(act func(line []byte)) <-chan []byte {
	done := make(chan []byte, 1)
	go func() {
		var line []byte
		var one [1]byte
		for {
			n, err := unix.Read(g.hold, one[:])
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
			act(line)
		}
		done <- line
	}()
	return done
}

// peek is what fd holds now, without taking it and without waiting.
func peek(t *testing.T, fd int) []byte {
	t.Helper()
	buf := make([]byte, 512)
	for {
		n, _, err := unix.Recvfrom(fd, buf, unix.MSG_PEEK|unix.MSG_DONTWAIT)
		switch {
		case err == unix.EINTR:
			continue
		case err == unix.EAGAIN || (err == nil && n == 0):
			return nil
		}
		must(t, err)
		return buf[:n]
	}
}

// takeNow reads what fd holds now, without waiting.
func takeNow(t *testing.T, fd int) []byte {
	t.Helper()
	var out []byte
	buf := make([]byte, 4096)
	for {
		n, _, err := unix.Recvfrom(fd, buf, unix.MSG_DONTWAIT)
		if err == unix.EINTR {
			continue
		}
		if err != nil || n <= 0 {
			return out
		}
		out = append(out, buf[:n]...)
	}
}

// atEOF says a read at fd, which does not block, returns 0: the other end is
// closed everywhere.
func atEOF(t *testing.T, fd int) bool {
	t.Helper()
	buf := make([]byte, 1)
	for {
		n, _, err := unix.Recvfrom(fd, buf, unix.MSG_PEEK|unix.MSG_DONTWAIT)
		if err == unix.EINTR {
			continue
		}
		return err == nil && n == 0
	}
}

func TestProbeReleaseExpect(t *testing.T) {
	bind := assert.ReleaseBinding{RoleEpoch: gateEpoch, Intent: gateIntent, Digest: strings.Repeat("ab", 32)}
	value, err := bind.Arg()
	must(t, err)

	t.Run("ParseReleaseExpect", func(t *testing.T) {
		pairs := [][]string{{"--spec", "/s/spec.json"}, {"--report-fd", "3"}, {"--release-fd", "4"}, {"--release-expect", value}}
		var perm func(rest [][]string, done []string)
		n := 0
		perm = func(rest [][]string, done []string) {
			if len(rest) == 0 {
				a, err := parseInside(append(slices.Clone(done), "--", "/bin/agent", "x"))
				if err != nil || a.Expect == nil || *a.Expect != bind || a.ReleaseFD != 4 || a.ReportFD != 3 {
					t.Errorf("%q: %+v, %v", done, a, err)
				}
				n++
				return
			}
			for i := range rest {
				next := slices.Concat(rest[:i:i], rest[i+1:])
				perm(next, append(slices.Clone(done), rest[i]...))
			}
		}
		perm(pairs, nil)
		if n != 24 {
			t.Errorf("%d orders tried, want 24", n)
		}
		if a, err := parseInside([]string{"--spec", "/s", "--report-fd", "3", "--release-fd", "4", "--", "/bin/agent"}); err != nil || a.Expect != nil {
			t.Errorf("no option: %+v, %v", a, err)
		}
		// Whatever follows "--" is the agent's.
		a, err := parseInside([]string{"--spec", "/s", "--report-fd", "3", "--", "/bin/agent", optReleaseExpect, "X"})
		if err != nil || a.Expect != nil || !slices.Equal(a.Agent, []string{"/bin/agent", optReleaseExpect, "X"}) {
			t.Errorf("after --: %+v, %v", a, err)
		}

		base := []string{"--spec", "/s", "--report-fd", "3", "--release-fd", "4"}
		with := func(extra ...string) []string { return append(slices.Concat(base, extra), "--", "/bin/agent") }
		// A want that ends in ": " is the start of a message that goes on with a
		// reason; any other is the whole message.
		refuse := func(name, want string, args []string) {
			t.Helper()
			_, err := parseInside(args)
			ue, ok := err.(*usageError)
			switch {
			case !ok:
				t.Errorf("%s: %v, want a usage error", name, err)
			case strings.HasSuffix(want, ": ") && (!strings.HasPrefix(ue.msg, want) || len(ue.msg) == len(want)):
				t.Errorf("%s: %q, want %q and a reason", name, ue.msg, want)
			case !strings.HasSuffix(want, ": ") && ue.msg != want:
				t.Errorf("%s: %q, want %q", name, ue.msg, want)
			}
		}
		refuse("twice", "--release-expect is given twice", with(optReleaseExpect, value, optReleaseExpect, value))
		refuse("no value", "--release-expect needs a value", append(slices.Clone(base), optReleaseExpect))
		refuse("-- as the value", "--release-expect needs a value", append(slices.Clone(base), optReleaseExpect, "--", "/bin/agent"))
		refuse("without --release-fd", "--release-expect needs --release-fd",
			[]string{"--spec", "/s", "--report-fd", "3", optReleaseExpect, value, "--", "/bin/agent"})
		i, d := gateIntent, strings.Repeat("ab", 32)
		for name, v := range map[string]string{
			"epoch 0":           "0:" + i + ":" + d,
			"leading zero":      "01:" + i + ":" + d,
			"plus sign":         "+1:" + i + ":" + d,
			"upper-case intent": "1:" + strings.ToUpper(i) + ":" + d,
			"31-digit intent":   "1:" + i[1:] + ":" + d,
			"63-digit digest":   "1:" + i + ":" + d[1:],
			"two fields":        "1:" + i,
			"four fields":       "1:" + i + ":" + d + ":1",
			"a space":           "1: " + i[1:] + ":" + d,
		} {
			refuse(name, "--release-expect "+quote(v)+": ", with(optReleaseExpect, v))
		}
	})

	t.Run("SocketReleasesOnce", func(t *testing.T) {
		g := newGateRig(t, true)
		done := g.holderRuns(func(line []byte) { g.send(append(g.bound(g.bind, line), 'x')) })
		code, stderr := g.run()
		line := <-done
		if code != 0 || stderr != "" || g.h.launchN != 1 || !slices.Equal(g.launchFDs, []int{-1}) {
			t.Fatalf("code %d stderr %q launched %d with %v", code, stderr, g.h.launchN, g.launchFDs)
		}
		if _, err := assert.ParseProbeLine(line); err != nil {
			t.Error(err)
		}
		g.closedByProbe()
		if rest := peek(t, g.keep); string(rest) != "x" {
			t.Errorf("the connection holds %q after the release, want the one byte after the frame", rest)
		}
	})

	t.Run("BothDescriptorsClosedBeforeTheAgent", func(t *testing.T) {
		g := newGateRig(t, false)
		g.inLaunch = func() {
			if isOpen(g.rep) || isOpen(g.rel) {
				t.Errorf("at launch: report %v release %v still open", isOpen(g.rep), isOpen(g.rel))
			}
			if !atEOF(t, g.hold) {
				t.Error("the holder's end is not at end of file inside the launch")
			}
		}
		done := g.holderRuns(func(line []byte) { g.send(g.bound(g.bind, line)) })
		code, stderr := g.run()
		<-done
		if code != 0 || stderr != "" || g.h.launchN != 1 || !slices.Equal(g.launchFDs, []int{-1}) {
			t.Fatalf("code %d stderr %q launched %d with %v", code, stderr, g.h.launchN, g.launchFDs)
		}
	})

	t.Run("EveryMemberBound", func(t *testing.T) {
		other := func(b assert.ReleaseBinding, f func(*assert.ReleaseBinding)) assert.ReleaseBinding {
			f(&b)
			return b
		}
		for name, frame := range map[string]func(g *gateRig, line []byte) []byte{
			"another epoch": func(g *gateRig, line []byte) []byte {
				return g.bound(other(g.bind, func(b *assert.ReleaseBinding) { b.RoleEpoch++ }), line)
			},
			"another intent": func(g *gateRig, line []byte) []byte {
				return g.bound(other(g.bind, func(b *assert.ReleaseBinding) { b.Intent = strings.Repeat("0b", 16) }), line)
			},
			"another digest": func(g *gateRig, line []byte) []byte {
				return g.bound(other(g.bind, func(b *assert.ReleaseBinding) { b.Digest = strings.Repeat("cd", 32) }), line)
			},
			"a report line with one byte changed": func(g *gateRig, line []byte) []byte {
				changed := bytes.Clone(line)
				changed[len(changed)-2] ^= 1
				return g.bound(g.bind, changed)
			},
			"the version 1 frame": func(g *gateRig, line []byte) []byte {
				f, err := assert.ReleaseFrame(g.bind.Digest, line)
				must(t, err)
				return f
			},
		} {
			t.Run(name, func(t *testing.T) {
				g := newGateRig(t, false)
				done := g.holderRuns(func(line []byte) {
					f := frame(g, line)
					if bytes.Equal(f, g.bound(g.bind, line)) {
						t.Errorf("the wrong frame is the right one: %q", f)
					}
					g.send(f)
				})
				code, stderr := g.run()
				<-done
				if code != exitNotReleased || g.h.launchN != 0 {
					t.Fatalf("code %d launched %d stderr %q", code, g.h.launchN, stderr)
				}
				oneLine(t, stderr)
				if !strings.Contains(stderr, "the frame differs from this attempt's at byte ") {
					t.Errorf("stderr %q", stderr)
				}
				g.closedByProbe()
			})
		}
	})

	t.Run("EndOfFileOrPartialFrameReleasesNothing", func(t *testing.T) {
		length := 0
		for _, n := range []int{0, 1, 40, -1} {
			name := strconv.Itoa(n)
			if n < 0 {
				name = "L-1"
			}
			t.Run(name, func(t *testing.T) {
				g := newGateRig(t, false)
				done := g.holderRuns(func(line []byte) {
					f := g.bound(g.bind, line)
					length = len(f)
					if n < 0 {
						n = len(f) - 1
					}
					g.send(f[:n])
					must(t, unix.Shutdown(g.hold, unix.SHUT_WR))
				})
				code, stderr := g.run()
				<-done
				if code != exitNotReleased || g.h.launchN != 0 {
					t.Fatalf("code %d launched %d stderr %q", code, g.h.launchN, stderr)
				}
				oneLine(t, stderr)
				want := fmt.Sprintf("ataniq-probe: not released: end of file after %d of %d bytes; the agent is not started\n", n, length)
				if stderr != want {
					t.Errorf("stderr %q, want %q", stderr, want)
				}
				g.closedByProbe()
			})
		}
	})

	t.Run("FailedChecksReadNoRelease", func(t *testing.T) {
		g := newGateRig(t, true)
		g.h.system.env = []string{"HOME=/home/lead", "EXTRA=1"} // assertion 2 fails
		g.send([]byte("abc"))
		code, _ := g.run()
		if code != exitFailed || g.h.launchN != 0 {
			t.Fatalf("code %d launched %d", code, g.h.launchN)
		}
		if isOpen(g.rel) {
			t.Error("the release descriptor is still open")
		}
		if rep, err := assert.ParseProbeLine(takeNow(t, g.hold)); err != nil || !assert.Failed(rep, g.h.spec) {
			t.Errorf("the report line was not written, or does not fail: %v", err)
		}
		if rest := peek(t, g.keep); string(rest) != "abc" {
			t.Errorf("the receive queue holds %q, want the three bytes unread", rest)
		}
	})

	t.Run("SpecDigestNotTheBindingRefused", func(t *testing.T) {
		g := newGateRig(t, false)
		g.bind.Digest = strings.Repeat("cd", 32)
		code, stderr := g.run()
		want := "ataniq-probe: the spec's digest is not the one --release-expect names; no report is written\n"
		if code != exitSetup || stderr != want || g.h.launchN != 0 {
			t.Fatalf("code %d launched %d stderr %q, want %q", code, g.h.launchN, stderr, want)
		}
		if isOpen(g.rel) {
			t.Error("the release descriptor was not closed")
		}
		g.closeIfMine(g.rep) // the probe leaves it to the end of the process
		if got := takeNow(t, g.hold); len(got) != 0 || !atEOF(t, g.hold) {
			t.Errorf("the holder's end holds %q, want nothing and end of file", got)
		}
	})

	// refused runs the probe with fd as the release descriptor, the gate rig's
	// own socket at the report number, and checks one line of exit 98, no
	// report, nothing launched and the descriptor still open. It closes fd.
	refused := func(t *testing.T, g *gateRig, fd int, expect bool, reason string) {
		t.Helper()
		defer unix.Close(fd)
		args := []string{"--spec", g.spec, "--report-fd", strconv.Itoa(g.rep), "--release-fd", strconv.Itoa(fd)}
		if expect {
			args = append(args, optReleaseExpect, g.arg())
		}
		code, stderr := g.runArgs(args...)
		want := fmt.Sprintf("ataniq-probe: cannot use the release descriptor %d: %s\n", fd, reason)
		if code != exitSetup || stderr != want || g.h.launchN != 0 {
			t.Errorf("code %d launched %d stderr %q, want %q", code, g.h.launchN, stderr, want)
		}
		oneLine(t, stderr)
		if !isOpen(fd) {
			t.Error("the probe closed a descriptor it refused")
		}
		if got := takeNow(t, g.hold); len(got) != 0 {
			t.Errorf("a report was written: %q", got)
		}
	}

	t.Run("ScratchSocketStillRefused", func(t *testing.T) {
		g := newGateRig(t, false)
		refused(t, g, dupCloexec(t, g.rel), false, "it is not a pipe or a FIFO")
	})

	t.Run("PipeWithExpectRefused", func(t *testing.T) {
		dir := t.TempDir()
		file := filepath.Join(dir, "file")
		must(t, os.WriteFile(file, []byte("x"), 0o600))
		fifo := filepath.Join(dir, "fifo")
		must(t, unix.Mkfifo(fifo, 0o600))
		open := func(path string, flags int) int {
			fd, err := unix.Open(path, flags|unix.O_CLOEXEC, 0)
			must(t, err)
			return fd
		}
		pipeR, pipeW := rigPipe(t)
		defer unix.Close(pipeW)
		for name, fd := range map[string]int{
			"a pipe":         pipeR,
			"a FIFO":         open(fifo, unix.O_RDONLY|unix.O_NONBLOCK),
			"a regular file": open(file, unix.O_RDONLY),
		} {
			t.Run(name, func(t *testing.T) {
				refused(t, newGateRig(t, false), fd, true, "it is not a socket")
			})
		}
	})

	t.Run("SocketKindRefused", func(t *testing.T) {
		pair := func(typ int) int {
			p, err := unix.Socketpair(unix.AF_UNIX, typ|unix.SOCK_CLOEXEC, 0)
			must(t, err)
			unix.Close(p[1])
			return p[0]
		}
		gate := newGateDir(t, t.TempDir())
		l := gate.listen(t, "s")
		path, err := unix.Open(gate.join("s"), unix.O_PATH|unix.O_CLOEXEC, 0)
		must(t, err)
		inet, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
		must(t, err)
		g := newGateRig(t, false)
		second, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
		must(t, err)
		unix.Close(second[1])
		for _, c := range []struct {
			name, reason string
			fd           int
		}{
			{"datagram", "it is not a stream socket", pair(unix.SOCK_DGRAM)},
			{"sequenced packets", "it is not a stream socket", pair(unix.SOCK_SEQPACKET)},
			{"an AF_INET stream socket", "it is not a unix socket", inet},
			{"a listening socket", "it is a listening socket", dupCloexec(t, l.fd)},
			{"an O_PATH descriptor", "it is an O_PATH descriptor, which cannot be read", path},
			{"another socket than the report's", "it is not the same socket as the report descriptor", second[0]},
		} {
			t.Run(c.name, func(t *testing.T) { refused(t, g, c.fd, true, c.reason) })
		}
	})

	// The executed cases: the test binary as the probe, the connection at
	// descriptors 3 and 4, and the test binary again as the agent.
	startGate := func(t *testing.T, b assert.ReleaseBinding, specPath string) (*probeRun, *os.File) {
		t.Helper()
		p, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
		must(t, err)
		second := dupCloexec(t, p[1])
		// The test's end is non-blocking so that its deadlines work; the probe's
		// end stays blocking.
		must(t, unix.SetNonblock(p[0], true))
		holder := os.NewFile(uintptr(p[0]), "holder")
		probeEnds := []*os.File{os.NewFile(uintptr(p[1]), "probe-report"), os.NewFile(uintptr(second), "probe-release")}
		arg, err := b.Arg()
		must(t, err)
		out := filepath.Join(t.TempDir(), "agent.json")
		cmd := exec.Command(testExe(t), "--spec", specPath, "--report-fd", "3", "--release-fd", "4",
			optReleaseExpect, arg, "--", testExe(t), "agent", out, "7", "0")
		r := &probeRun{t: t, cmd: cmd, env: baseEnv(modeFake), stderr: &bytes.Buffer{}, out: out}
		cmd.Env = r.env
		cmd.Stdout, cmd.Stderr = r.stderr, r.stderr
		cmd.ExtraFiles = probeEnds
		must(t, cmd.Start())
		for _, f := range probeEnds {
			f.Close()
		}
		t.Cleanup(func() {
			holder.Close()
			if !r.waited {
				cmd.Process.Kill()
				cmd.Wait()
			}
		})
		return r, holder
	}
	// readLine reads the holder's end to the end of the report line.
	readLine := func(t *testing.T, h *os.File) []byte {
		t.Helper()
		must(t, h.SetReadDeadline(time.Now().Add(guard)))
		var line []byte
		one := make([]byte, 1)
		for !bytes.HasSuffix(line, []byte("\n")) {
			if _, err := h.Read(one); err != nil {
				t.Fatalf("reading the report line: %v", err)
			}
			line = append(line, one[0])
		}
		if _, err := assert.ParseProbeLine(line); err != nil {
			t.Fatal(err)
		}
		return line
	}

	t.Run("ExecutedProbeReleased", func(t *testing.T) {
		spec := testSpec(t)
		b := assert.ReleaseBinding{RoleEpoch: gateEpoch, Intent: gateIntent, Digest: spec.Digest}
		r, h := startGate(t, b, writeSpec(t, spec))
		line := readLine(t, h)
		r.noAgent()
		f, err := assert.BoundReleaseFrame(b, line)
		must(t, err)
		_, err = h.Write(f)
		must(t, err)
		if code := r.wait(); code != 7 {
			t.Fatalf("exit %d, want the agent's 7 (stderr: %s)", code, r.stderr)
		}
		if a := r.agent(); len(a.FDs) != 0 {
			t.Errorf("the agent has descriptors above 2: %+v", a.FDs)
		}
		must(t, h.SetReadDeadline(time.Now().Add(guard)))
		if n, err := h.Read(make([]byte, 1)); n != 0 || err != io.EOF {
			t.Errorf("the holder's end reads %d bytes and %v, want end of file", n, err)
		}
	})

	t.Run("ExecutedProbeWrongBindingStartsNothing", func(t *testing.T) {
		spec := testSpec(t)
		b := assert.ReleaseBinding{RoleEpoch: gateEpoch, Intent: gateIntent, Digest: spec.Digest}
		r, h := startGate(t, b, writeSpec(t, spec))
		b.Intent = strings.Repeat("0b", 16)
		f, err := assert.BoundReleaseFrame(b, readLine(t, h))
		must(t, err)
		_, err = h.Write(f)
		must(t, err)
		if code := r.wait(); code != exitNotReleased {
			t.Fatalf("exit %d, want %d (stderr: %s)", code, exitNotReleased, r.stderr)
		}
		oneLine(t, r.stderr.String())
		if !strings.Contains(r.stderr.String(), "the frame differs from this attempt's at byte ") {
			t.Errorf("stderr %q", r.stderr)
		}
		r.noAgent()
	})

	t.Run("GatePlanInsideCommandParses", func(t *testing.T) {
		for _, rt := range profile.Runtimes() {
			t.Run(string(rt), func(t *testing.T) {
				f := newPlanFixture(t, rt, false)
				// The host rows and the walks, as newPlanFixture builds them.
				table, err := f.in.Binds()
				must(t, err)
				host := map[string]string{}
				for _, b := range table {
					if b.Kind == profile.KindRoBind && b.SourceRole == profile.RoleHost && !b.Optional {
						host[b.Inside] = b.Inside
					}
				}
				walks, err := mountpoints.PlanWalks(f.in)
				must(t, err)
				gate := &plan.Gate{
					Path:      filepath.Join(filepath.Dir(f.in.StateRoot), "hook", "ataniq-m2-"+strings.Repeat("0c", 16), "start.sock"),
					Dev:       1,
					Ino:       4242,
					ReportFD:  4,
					ReleaseFD: 5,
					RoleEpoch: 9,
					Intent:    strings.Repeat("0b", 16),
				}
				p, err := plan.Build(f.in, plan.Options{
					PastaPath: "/usr/bin/pasta", BwrapPath: "/usr/bin/bwrap",
					AgentArgv:   []string{"/ataniq/agent/bin/" + string(rt)},
					HostSources: host, SourceWalks: walks, Gate: gate,
				})
				must(t, err)
				at := slices.Index(p.Inner, profile.ProbeInside)
				if at < 0 || p.Inner[at+1] != "--spec" {
					t.Fatalf("the inner command %q has no probe command line", p.Inner)
				}
				a, err := parseInside(p.Inner[at+1:])
				if err != nil {
					t.Fatalf("parseInside(%q): %v", p.Inner[at+1:], err)
				}
				if a.ReportFD != gate.ReportFD || a.ReleaseFD != gate.ReleaseFD {
					t.Errorf("descriptors %d and %d, want the gate's %d and %d", a.ReportFD, a.ReleaseFD, gate.ReportFD, gate.ReleaseFD)
				}
				want := assert.ReleaseBinding{RoleEpoch: gate.RoleEpoch, Intent: gate.Intent, Digest: p.Digest}
				if a.Expect == nil || *a.Expect != want {
					t.Fatalf("binding %+v, want %+v", a.Expect, want)
				}
				line := []byte(assert.ReportPrefix + "sample\n")
				got, err := assert.BoundReleaseFrame(*a.Expect, line)
				must(t, err)
				theirs, err := assert.BoundReleaseFrame(want, line)
				must(t, err)
				if !bytes.Equal(got, theirs) {
					t.Errorf("frame %q, want %q", got, theirs)
				}
			})
		}
	})
}
