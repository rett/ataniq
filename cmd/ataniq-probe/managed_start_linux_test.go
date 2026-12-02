//go:build linux

package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/startwire"
	"ataniq/internal/managedprovision"
	"ataniq/internal/sockpin"
	"ataniq/internal/unitid"
)

// The tests of the start mode. In-process cases call runManagedStart with fake
// deps whose calls are logged: "nothing was asked" is the log, "nothing was
// started" the fake's count, "nothing was sent" end of file with zero bytes at
// the test's accepted end, or a non-blocking accept that finds nothing. The
// executed cases run the test binary as the probe in a fake managed mode
// (modeManaged): the cgroup, the own user and the listener's cgroup come from
// a settings file the test names, the listener's user is read from the kernel,
// the dial and the launcher are real, and RunWorkload is a stand-in that
// records what it got, writes one byte on the connection and launches the
// vector the test named. Every socket is a unix stream socket made with
// golang.org/x/sys/unix under t.TempDir() and bound or dialed through a
// descriptor of its folder, so the length of the temporary folder never
// matters. Nothing here sleeps to prove that something did not happen.

const (
	// testInputs is a command line's path of root's file: below a rule root of
	// the tests, where a test stages one.
	testInputs = "/etc/sandbox-inputs/sample/lead.json"
)

// sampleTuple is a lead's launch of test bytes.
func sampleTuple() unitid.Tuple {
	return unitid.Tuple{
		Authority: strings.Repeat("a1", 32), Incarnation: strings.Repeat("b2", 16), Role: "sample/lead",
		Launch: unitid.Launch{Epoch: 3, Intent: strings.Repeat("c3", 16)},
	}
}

func sampleStem(t *testing.T) string {
	t.Helper()
	stem, err := sandboxstart.StemOf(sampleTuple())
	must(t, err)
	return stem
}

// tripwire is deps whose every function fails the test when it is called: a
// command line that is refused asks nothing of the world.
func tripwire(t *testing.T) managedDeps {
	trip := func(name string) { t.Errorf("the deps were asked: %s", name) }
	return managedDeps{
		setNotDumpable: func() error { trip("setNotDumpable"); return nil },
		closeAbove2:    func() error { trip("closeAbove2"); return nil },
		readCgroup:     func() (string, error) { trip("readCgroup"); return "", nil },
		readProcs:      func(string) (string, error) { trip("readProcs"); return "", nil },
		pid:            func() int { trip("pid"); return 0 },
		ids:            func() (uint32, uint32) { trip("ids"); return 0, 0 },
		identities: func() (assert.FileIdentity, assert.FileIdentity, error) {
			trip("identities")
			return assert.FileIdentity{}, assert.FileIdentity{}, nil
		},
		dial: func(dialRequest, peerFunc) (dialed, error) { trip("dial"); return dialed{}, nil },
		peer: func(int) (peerFacts, error) { trip("peer"); return peerFacts{}, nil },
		host: func() sandboxstart.WorkloadHost { trip("host"); return nil },
		runWorkload: func(context.Context, sandboxstart.WorkloadConfig) sandboxstart.WorkloadResult {
			trip("runWorkload")
			return sandboxstart.WorkloadResult{}
		},
		startProcess: func(string, []string, *os.ProcAttr) (childProc, error) {
			trip("startProcess")
			return nil, nil
		},
		releaseTerminal: func() error { trip("releaseTerminal"); return nil },
		childEnv:        func() []string { trip("childEnv"); return nil },
	}
}

// ---- the in-process rig ----

// mdRig is a hook folder with a listener at start.sock, as the holder leaves
// it, and the deps of the managed modes, all fake but the dial, which is real.
// The folder is the test's own, so the probe's own user, which the fake deps
// give, is another one.
type mdRig struct {
	t        *testing.T
	base     string
	stem     string
	hook     string
	gd       gateDir
	l        *ownedFD
	owner    uint32 // the folder's owner and group
	ownerGID uint32

	uid, gid uint32 // the probe's own, as the deps say
	cgroup   string
	holderCg string
	procs    string
	cgErr    error
	procsErr error
	dumpErr  error
	peer     peerFunc
	work     assert.FileIdentity
	self     assert.FileIdentity
	result   sandboxstart.WorkloadResult

	mu      sync.Mutex
	calls   []string
	cfg     *sandboxstart.WorkloadConfig
	started []procStart
	d       managedDeps
}

// procStart is what a fake process start was given.
type procStart struct {
	name string
	argv []string
	attr os.ProcAttr
}

func (r *mdRig) log(call string) {
	r.mu.Lock()
	r.calls = append(r.calls, call)
	r.mu.Unlock()
}

func (r *mdRig) callList() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.calls)
}

func (r *mdRig) ran() bool { return slices.Contains(r.callList(), "run") }

// newMDRig makes the folder (mode 2750, as the holder's hook folder) and, when
// listen is true, the listener.
func newMDRig(t *testing.T, listen bool) *mdRig {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	r := &mdRig{t: t, base: base, stem: sampleStem(t)}
	r.hook = filepath.Join(base, "run", "hook", r.stem)
	must(t, os.MkdirAll(r.hook, 0o755))
	r.chmod(r.hook, 0o2750)
	var st unix.Stat_t
	must(t, unix.Stat(r.hook, &st))
	r.owner, r.ownerGID = st.Uid, st.Gid
	r.gd = newGateDir(t, r.hook)
	if listen {
		r.l = r.gd.listen(t, startSockName)
	}
	r.uid, r.gid = r.owner+1, r.ownerGID
	r.cgroup = "0::/system.slice/" + r.stem + "-workload.service\n"
	r.holderCg = "/system.slice/" + r.stem + "-holder.service"
	r.procs = strconv.Itoa(os.Getpid()) + "\n"
	r.peer = func(int) (peerFacts, error) { return peerFacts{UID: r.owner, Cgroup: r.holderCg}, nil }
	r.work = assert.FileIdentity{Device: 5, Inode: 55}
	r.self = assert.FileIdentity{Device: 6, Inode: 66}
	r.result = sandboxstart.WorkloadResult{Code: startwire.CodeExited, Exit: &startwire.Exit{How: startwire.HowExited}}
	r.d = managedDeps{
		setNotDumpable: func() error { r.log("dumpable"); return r.dumpErr },
		closeAbove2:    func() error { r.log("cloexec"); return nil },
		readCgroup:     func() (string, error) { r.log("cgroup"); return r.cgroup, r.cgErr },
		readProcs:      func(string) (string, error) { r.log("procs"); return r.procs, r.procsErr },
		pid:            os.Getpid,
		ids:            func() (uint32, uint32) { r.log("ids"); return r.uid, r.gid },
		identities: func() (assert.FileIdentity, assert.FileIdentity, error) {
			r.log("identities")
			return r.work, r.self, nil
		},
		dial: func(req dialRequest, peer peerFunc) (dialed, error) {
			r.log("dial")
			return dialStart(req, peer)
		},
		peer: func(sock int) (peerFacts, error) {
			r.log("peer")
			return r.peer(sock)
		},
		ruleRoot: "/rule", ruleOwner: 77,
		host: func() sandboxstart.WorkloadHost { r.log("host"); return sandboxstart.NewWorkloadHost() },
		runWorkload: func(_ context.Context, cfg sandboxstart.WorkloadConfig) sandboxstart.WorkloadResult {
			r.log("run")
			r.mu.Lock()
			r.cfg = &cfg
			r.mu.Unlock()
			cfg.Conn.Close()
			return r.result
		},
		startProcess: func(name string, argv []string, attr *os.ProcAttr) (childProc, error) {
			r.log("start")
			r.mu.Lock()
			r.started = append(r.started, procStart{name, slices.Clone(argv), *attr})
			r.mu.Unlock()
			p := &fakeProc{release: make(chan struct{})}
			t.Cleanup(p.finish)
			return p, nil
		},
		releaseTerminal: func() error { r.log("terminal"); return nil },
		childEnv:        func() []string { r.log("env"); return []string{} },
	}
	return r
}

func (r *mdRig) chmod(p string, mode uint32) {
	r.t.Helper()
	must(r.t, unix.Chmod(p, mode))
	var st unix.Stat_t
	must(r.t, unix.Stat(p, &st))
	if got := st.Mode & 0o7777; got != mode {
		r.t.Fatalf("%s has mode %#o after chmod %#o: the file system dropped a bit", p, got, mode)
	}
}

// args is a valid command line.
func (r *mdRig) args() []string {
	return []string{optManagedStart, optHookDir, r.hook, optInputs, testInputs}
}

// run runs the start mode in this process on a valid command line.
func (r *mdRig) run() (int, string) { return r.runArgs(r.args()) }

// runArgs runs it on args.
func (r *mdRig) runArgs(args []string) (int, string) {
	r.t.Helper()
	var buf bytes.Buffer
	code := runManagedStart(args, &buf, r.d)
	return code, buf.String()
}

// refused says the run ended with exit 98 and one line "managed-start: CODE:".
func (r *mdRig) refused(code int, line, want string) {
	r.t.Helper()
	if code != exitSetup {
		r.t.Errorf("exit %d, want %d (stderr %q)", code, exitSetup, line)
	}
	oneLine(r.t, line)
	if !strings.HasPrefix(line, "ataniq-probe: managed-start: "+want+": ") {
		r.t.Errorf("stderr %q, want a line that starts with the code %s", line, want)
	}
}

// fakeProc is a process that never started: Wait ends when it is released.
type fakeProc struct {
	release chan struct{}
	once    sync.Once
	mu      sync.Mutex
	groups  []syscall.Signal
}

func (p *fakeProc) finish() { p.once.Do(func() { close(p.release) }) }

func (p *fakeProc) Wait() (startwire.Exit, error) {
	<-p.release
	return startwire.Exit{How: startwire.HowExited}, nil
}
func (p *fakeProc) Signal(os.Signal) error { return nil }
func (p *fakeProc) SignalGroup(s syscall.Signal) error {
	p.mu.Lock()
	p.groups = append(p.groups, s)
	p.mu.Unlock()
	p.finish()
	return nil
}

// eof says the accepted end reads end of file with no byte at all.
func eof(t *testing.T, c *ownedFD, what string) {
	t.Helper()
	if !waitReadable(t, c.fd) {
		t.Fatalf("%s: the probe did not close the connection", what)
	}
	if n, err := unix.Read(c.fd, make([]byte, 8)); n != 0 || err != nil {
		t.Errorf("%s: read %d bytes and %v, want end of file with no byte", what, n, err)
	}
}

// ---- UsageRefused ----

func TestProbeManagedStart(t *testing.T) {
	t.Run("UsageRefused", func(t *testing.T) {
		hook := "/r/i/hook/" + sampleStem(t)
		in := "/etc/x/sandbox-inputs/p/lead.json"
		ok := func(opts ...string) []string { return append([]string{optManagedStart}, opts...) }
		good := ok(optHookDir, hook, optInputs, in)
		if _, err := parseManagedStart(good); err != nil {
			t.Fatalf("the sample command line is refused: %v", err)
		}
		for _, c := range []struct {
			name string
			args []string
		}{
			{"no option", ok()},
			{"hook folder missing", ok(optInputs, in)},
			{"inputs missing", ok(optHookDir, hook)},
			{"hook folder twice", ok(optHookDir, hook, optHookDir, hook, optInputs, in)},
			{"inputs twice", ok(optHookDir, hook, optInputs, in, optInputs, in)},
			{"value missing at the end", ok(optInputs, in, optHookDir)},
			{"value missing before an option", ok(optHookDir, optInputs, in)},
			{"value starts with two hyphens", ok(optHookDir, "--x", optInputs, in)},
			{"two hyphens", ok(optHookDir, hook, optInputs, in, "--")},
			{"two hyphens first", ok("--", optHookDir, hook, optInputs, in)},
			{"positional", ok(optHookDir, hook, optInputs, in, "extra")},
			{"positional first", ok("extra", optHookDir, hook, optInputs, in)},
			{"unknown option", ok(optHookDir, hook, optInputs, in, "--other", "x")},
			{"the prepare mode word after the mode word", ok(optManagedPrepare, optHookDir, hook, optInputs, in)},
			{"the start mode word twice", ok(optManagedStart, optHookDir, hook, optInputs, in)},
			{"hook folder relative", ok(optHookDir, "r/hook/x", optInputs, in)},
			{"hook folder is the root", ok(optHookDir, "/", optInputs, in)},
			{"hook folder has dot-dot", ok(optHookDir, "/a/../b", optInputs, in)},
			{"hook folder ends in a slash", ok(optHookDir, hook+"/", optInputs, in)},
			{"hook folder has a double slash", ok(optHookDir, "/a//b", optInputs, in)},
			{"inputs relative", ok(optHookDir, hook, optInputs, "etc/x/p/lead.json")},
			{"inputs is the root", ok(optHookDir, hook, optInputs, "/")},
			{"inputs has dot-dot", ok(optHookDir, hook, optInputs, "/a/../b/lead.json")},
			{"inputs ends in a slash", ok(optHookDir, hook, optInputs, in+"/")},
			{"inputs has a double slash", ok(optHookDir, hook, optInputs, "/a//b/lead.json")},
			{"inputs has no folder", ok(optHookDir, hook, optInputs, "/x/lead.json")},
			{"inputs is not a json file", ok(optHookDir, hook, optInputs, "/x/p/lead")},
			{"inputs has no name before .json", ok(optHookDir, hook, optInputs, "/x/p/.json")},
			{"inputs ends in another suffix", ok(optHookDir, hook, optInputs, "/x/p/lead.txt")},
			{"no mode word", []string{optHookDir, hook, optInputs, in}},
			{"no arguments", nil},
		} {
			t.Run(c.name, func(t *testing.T) {
				var buf bytes.Buffer
				code := runManagedStart(c.args, &buf, tripwire(t))
				if code != exitSetup {
					t.Errorf("exit %d, want %d", code, exitSetup)
				}
				oneLine(t, buf.String())
				if !strings.HasPrefix(buf.String(), "ataniq-probe: usage: managed-start: ") {
					t.Errorf("stderr %q", buf.String())
				}
			})
		}
		t.Run("a mode word that is not first is not a mode", func(t *testing.T) {
			var buf bytes.Buffer
			code := execute([]string{"probe", "--spec", "/x/spec.json", "--report-fd", "3", optManagedStart, "--", "/bin/true"}, &buf)
			if code != exitSetup || !strings.HasPrefix(buf.String(), "ataniq-probe: usage: unknown option") {
				t.Errorf("exit %d, stderr %q", code, buf.String())
			}
		})
	})

	// ---- FlagSetMatchesTheLaunchersCommandLine ----

	t.Run("FlagSetMatchesTheLaunchersCommandLine", func(t *testing.T) {
		raw, err := os.ReadFile("../../internal/launcher/testdata/workload-argv.golden")
		must(t, err)
		if bytes.Contains(raw, []byte("\r")) || !bytes.HasSuffix(raw, []byte("\n")) {
			t.Fatal("the golden has a CR or no final LF")
		}
		lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
		if len(lines) != 6 {
			t.Fatalf("the golden has %d lines, want 6", len(lines))
		}
		for i, want := range []string{optManagedStart, optHookDir, optInputs} {
			if got := lines[[]int{1, 2, 4}[i]]; got != want {
				t.Errorf("line %d is %q, want %q", []int{2, 3, 5}[i], got, want)
			}
		}
		stem := sampleStem(t)
		probe, hook := "/usr/lib/x/ataniq-probe", "/r/i/hook/"+stem
		subst := strings.NewReplacer("@PROBE@", probe, "@HOOKDIR@", hook, "@SANDBOX_INPUTS@", "/etc/x/sandbox-inputs", "@ROLE@", "p/lead")
		vec := strings.Split(subst.Replace(strings.TrimSuffix(string(raw), "\n")), "\n")
		if vec[0] != probe {
			t.Fatalf("the first line is %q, want the probe", vec[0])
		}
		a, err := parseManagedStart(vec[1:])
		if err != nil {
			t.Fatalf("the launcher's command line is refused: %v", err)
		}
		if a.HookDir != hook || a.Inputs != "/etc/x/sandbox-inputs/p/lead.json" {
			t.Errorf("paths %+v", a)
		}
		if _, err := sandboxstart.LaunchFolderOf(a.HookDir); err != nil {
			t.Errorf("the hook folder fails the stem check: %v", err)
		}
		// Without one of the three lines the parser refuses; with the two
		// options swapped it accepts.
		for _, drop := range []int{1, 2, 4} {
			cut := slices.Delete(slices.Clone(vec[1:]), drop-1, drop)
			if _, err := parseManagedStart(cut); err == nil {
				t.Errorf("accepted without line %d", drop+1)
			}
		}
		swapped := []string{vec[1], vec[4], vec[5], vec[2], vec[3]}
		if got, err := parseManagedStart(swapped); err != nil || got != a {
			t.Errorf("swapped options: %+v, %v", got, err)
		}
	})

	// ---- NotDumpableFirst ----

	t.Run("NotDumpableFirst", func(t *testing.T) {
		t.Run("InProcess", func(t *testing.T) {
			r := newMDRig(t, true)
			if code, line := r.run(); code != 0 || line != "" {
				t.Fatalf("exit %d, stderr %q", code, line)
			}
			log := r.callList()
			if len(log) == 0 || log[0] != "dumpable" {
				t.Fatalf("the first call is %v, want the dumpable call", log)
			}
			for _, later := range []string{"cloexec", "cgroup", "dial"} {
				if i := slices.Index(log, later); i < 1 {
					t.Errorf("%s is at %d of %v", later, i, log)
				}
			}
		})
		t.Run("FailureEndsAtOnce", func(t *testing.T) {
			r := newMDRig(t, true)
			r.dumpErr = unix.EPERM
			code, line := r.run()
			r.refused(code, line, startwire.CodeCheckFailed)
			if log := r.callList(); !slices.Equal(log, []string{"dumpable"}) {
				t.Errorf("calls after the failure: %v", log)
			}
			nothingConnected(t, r.l, "a failed dumpable call")
		})
	})

	// ---- NotAloneInCgroupRefused ----

	t.Run("NotAloneInCgroupRefused", func(t *testing.T) {
		pid := os.Getpid()
		for _, c := range []struct {
			name, code string
			edit       func(r *mdRig)
		}{
			{"two pids", startwire.CodeCheckFailed, func(r *mdRig) { r.procs = fmt.Sprintf("%d\n%d\n", pid, pid+1) }},
			{"another pid", startwire.CodeCheckFailed, func(r *mdRig) { r.procs = strconv.Itoa(pid+1) + "\n" }},
			{"an empty file", startwire.CodeCheckFailed, func(r *mdRig) { r.procs = "" }},
			{"an unreadable file", startwire.CodeCheckFailed, func(r *mdRig) { r.procs, r.procsErr = "", unix.EACCES }},
			{"an unreadable cgroup", startwire.CodeCheckFailed, func(r *mdRig) { r.cgErr = unix.EACCES }},
			{"cgroup version 1", startwire.CodeCheckFailed, func(r *mdRig) { r.cgroup = "12:cpu:/x\n11:memory:/x\n" }},
			{"the holder's leaf", startwire.CodeStartLaunch, func(r *mdRig) { r.cgroup = "0::/system.slice/" + r.stem + "-holder.service\n" }},
			{"another stem's workload leaf", startwire.CodeStartLaunch, func(r *mdRig) {
				r.cgroup = "0::/system.slice/ataniq-m2-" + strings.Repeat("0f", 16) + "-workload.service\n"
			}},
			{"a leaf that is no launch's", startwire.CodeStartLaunch, func(r *mdRig) { r.cgroup = "0::/system.slice/sample.service\n" }},
		} {
			t.Run(c.name, func(t *testing.T) {
				r := newMDRig(t, true)
				c.edit(r)
				code, line := r.run()
				r.refused(code, line, c.code)
				if log := r.callList(); slices.Contains(log, "dial") || r.ran() {
					t.Errorf("the hook folder was opened or the sequence run: %v", log)
				}
				nothingConnected(t, r.l, c.name)
			})
		}
	})

	// ---- HookDirNotTheHoldersRefused ----

	t.Run("HookDirNotTheHoldersRefused", func(t *testing.T) {
		for _, c := range []struct {
			name string
			edit func(r *mdRig)
		}{
			{"owned by the probe's own user", func(r *mdRig) { r.uid = r.owner }},
			{"another group", func(r *mdRig) { r.gid = r.ownerGID + 1 }},
			{"mode 0750", func(r *mdRig) { r.chmod(r.hook, 0o750) }},
			{"mode 2770", func(r *mdRig) { r.chmod(r.hook, 0o2770) }},
			{"mode 2755", func(r *mdRig) { r.chmod(r.hook, 0o2755) }},
			{"mode 0700", func(r *mdRig) { r.chmod(r.hook, 0o700) }},
			{"a symbolic link at the hook folder", func(r *mdRig) {
				moved := r.base + "/elsewhere"
				must(r.t, os.Rename(r.hook, moved))
				must(r.t, os.Symlink(moved, r.hook))
			}},
			{"a symbolic link on a folder above it", func(r *mdRig) {
				must(r.t, os.Rename(r.base+"/run", r.base+"/run2"))
				must(r.t, os.Symlink(r.base+"/run2", r.base+"/run"))
			}},
			{"a regular file", func(r *mdRig) {
				must(r.t, os.RemoveAll(r.hook))
				must(r.t, os.WriteFile(r.hook, []byte("x"), 0o600))
			}},
			{"a missing folder", func(r *mdRig) { must(r.t, os.RemoveAll(r.hook)) }},
		} {
			t.Run(c.name, func(t *testing.T) {
				r := newMDRig(t, true)
				c.edit(r)
				code, line := r.run()
				r.refused(code, line, startwire.CodeStartPeer)
				if r.ran() {
					t.Error("the sequence was run")
				}
				nothingConnected(t, r.l, c.name)
			})
		}
	})

	// ---- ForeignListenerRefused ----

	t.Run("ForeignListenerRefused", func(t *testing.T) {
		other := "ataniq-m2-" + strings.Repeat("0f", 16)
		for _, c := range []struct {
			name string
			peer func(r *mdRig) (peerFacts, error)
		}{
			{"another user", func(r *mdRig) (peerFacts, error) { return peerFacts{UID: r.owner + 1, Cgroup: r.holderCg}, nil }},
			{"another stem's holder", func(r *mdRig) (peerFacts, error) {
				return peerFacts{UID: r.owner, Cgroup: "/system.slice/" + other + "-holder.service"}, nil
			}},
			{"the workload's own leaf", func(r *mdRig) (peerFacts, error) {
				return peerFacts{UID: r.owner, Cgroup: "/system.slice/" + r.stem + "-workload.service"}, nil
			}},
			{"the holder leaf under another slice", func(r *mdRig) (peerFacts, error) {
				return peerFacts{UID: r.owner, Cgroup: "/other.slice/" + r.stem + "-holder.service"}, nil
			}},
			{"unreadable", func(r *mdRig) (peerFacts, error) { return peerFacts{}, unix.EACCES }},
		} {
			t.Run(c.name, func(t *testing.T) {
				r := newMDRig(t, true)
				r.peer = func(int) (peerFacts, error) { return c.peer(r) }
				code, line := r.run()
				r.refused(code, line, startwire.CodeStartPeer)
				if r.ran() {
					t.Error("the sequence was run")
				}
				eof(t, accept(t, r.l), c.name)
			})
		}
	})

	// ---- HookDirNotAStemRefused ----

	t.Run("HookDirNotAStemRefused", func(t *testing.T) {
		r := newMDRig(t, false)
		hex := strings.TrimPrefix(r.stem, "ataniq-m2-")
		run := filepath.Join(r.base, "run")
		for name, hook := range map[string]string{
			"not a stem":          filepath.Join(run, "hook", "notastem"),
			"31 hex digits":       filepath.Join(run, "hook", "ataniq-m2-"+hex[:31]),
			"upper-case hex":      filepath.Join(run, "hook", "ataniq-m2-"+strings.ToUpper(hex)),
			"a unit name":         filepath.Join(run, "hook", r.stem+"-holder.service"),
			"another prefix":      filepath.Join(run, "hook", "ataniq-m1-"+hex),
			"not under hook":      filepath.Join(run, "holder", r.stem),
			"directly under root": "/" + r.stem,
		} {
			t.Run(name, func(t *testing.T) {
				fresh := newMDRig(t, false)
				code, line := fresh.runArgs([]string{optManagedStart, optHookDir, hook, optInputs, testInputs})
				if code != exitSetup || !strings.HasPrefix(line, "ataniq-probe: usage: managed-start: ") {
					t.Errorf("exit %d, stderr %q", code, line)
				}
				oneLine(t, line)
				if log := fresh.callList(); len(log) != 0 {
					t.Errorf("the deps were asked: %v", log)
				}
			})
		}
	})

	// ---- DialsThroughTheFolderDescriptor ----

	t.Run("DialsThroughTheFolderDescriptor", func(t *testing.T) {
		// deep makes a rig whose hook folder lies at a path too long for a
		// socket address.
		deep := func(t *testing.T) *mdRig {
			base, err := filepath.EvalSymlinks(t.TempDir())
			must(t, err)
			dir := base
			for len(dir) < 130 {
				dir = filepath.Join(dir, strings.Repeat("d", 30))
			}
			r := newMDRig(t, false)
			hook := filepath.Join(dir, "hook", r.stem)
			must(t, os.MkdirAll(hook, 0o755))
			r.chmod(hook, 0o2750)
			r.hook = hook
			r.gd = newGateDir(t, hook)
			return r
		}
		t.Run("Connects", func(t *testing.T) {
			r := deep(t)
			r.l = r.gd.listen(t, startSockName)
			if len(r.hook)+len("/"+startSockName) <= 108 {
				t.Fatalf("the path is %d bytes: it fits an address", len(r.hook))
			}
			dev, ino := r.gd.idParts(t, startSockName)
			r.d.runWorkload = func(_ context.Context, cfg sandboxstart.WorkloadConfig) sandboxstart.WorkloadResult {
				r.log("run")
				r.mu.Lock()
				r.cfg = &cfg
				r.mu.Unlock()
				if _, err := cfg.Conn.Write([]byte{0x2a}); err != nil {
					t.Errorf("writing the byte: %v", err)
				}
				cfg.Conn.Close()
				return r.result
			}
			if code, line := r.run(); code != 0 || line != "" {
				t.Fatalf("exit %d, stderr %q", code, line)
			}
			if r.cfg == nil || r.cfg.Pinned != (startwire.FileID{Dev: dev, Ino: ino}) {
				t.Errorf("pinned %+v, want the socket's %d:%d", r.cfg, dev, ino)
			}
			c := accept(t, r.l)
			var b [4]byte
			if n, err := unix.Read(c.fd, b[:]); n != 1 || err != nil || b[0] != 0x2a {
				t.Errorf("the accepted end reads %d bytes %v and %v, want the one byte", n, b[:n], err)
			}
		})
		for _, c := range []struct {
			name  string
			setup func(t *testing.T, r *mdRig)
		}{
			{"a symbolic link at the socket", func(t *testing.T, r *mdRig) {
				r.l = r.gd.listen(t, "real.sock")
				must(t, os.Symlink(r.gd.join("real.sock"), r.gd.join(startSockName)))
			}},
			{"a regular file", func(t *testing.T, r *mdRig) { must(t, os.WriteFile(r.gd.join(startSockName), nil, 0o600)) }},
			{"a FIFO", func(t *testing.T, r *mdRig) { must(t, unix.Mkfifo(r.gd.join(startSockName), 0o600)) }},
			{"no entry", func(t *testing.T, r *mdRig) {}},
			{"a closed listener", func(t *testing.T, r *mdRig) { r.gd.listen(t, startSockName).close() }},
		} {
			t.Run(c.name, func(t *testing.T) {
				r := deep(t)
				c.setup(t, r)
				code, line := r.run()
				r.refused(code, line, startwire.CodeStartPeer)
				if r.ran() {
					t.Error("the sequence was run")
				}
				if r.l != nil {
					nothingConnected(t, r.l, c.name)
				}
			})
		}
	})

	// ---- OnlyPinnedToolsStarted ----

	t.Run("OnlyPinnedToolsStarted", func(t *testing.T) {
		dir := t.TempDir()
		mk := func(name string, mode os.FileMode) string {
			p := filepath.Join(dir, name)
			must(t, os.WriteFile(p, []byte("tool\n"), 0o600))
			must(t, os.Chmod(p, mode))
			return p
		}
		good := mk("good", 0o755)
		owner := uint32(os.Geteuid())
		link := filepath.Join(dir, "link")
		must(t, os.Symlink(good, link))
		folder := filepath.Join(dir, "folder")
		must(t, os.Mkdir(folder, 0o755))
		launch := func(t *testing.T, ruleOwner uint32, argv []string) (*mdRig, sandboxstart.WorkloadChild, error) {
			r := newMDRig(t, false)
			r.d.ruleOwner = ruleOwner
			c, err := managedLauncher{d: r.d}.Launch(argv)
			if c != nil {
				t.Cleanup(func() { c.Close() })
			}
			return r, c, err
		}
		t.Run("StartedOnceAsGiven", func(t *testing.T) {
			argv := []string{good, "one", "two"}
			r, c, err := launch(t, owner, argv)
			must(t, err)
			if c == nil {
				t.Fatal("no child")
			}
			if log := r.callList(); !slices.Equal(log, []string{"terminal", "env", "start"}) {
				t.Errorf("calls %v, want the terminal given up before the one start", log)
			}
			st := r.started[0]
			if st.name != good || !slices.Equal(st.argv, argv) {
				t.Errorf("started %q %q", st.name, st.argv)
			}
			a := st.attr
			if !slices.Equal(a.Files, []*os.File{os.Stdin, os.Stdout, os.Stderr}) {
				t.Errorf("files %v, want the three standard streams", a.Files)
			}
			if a.Env == nil || len(a.Env) != 0 || a.Dir != "/" {
				t.Errorf("env %#v dir %q, want an empty, non-nil environment and /", a.Env, a.Dir)
			}
			sys := a.Sys
			if sys == nil || !sys.Setsid || sys.Setctty {
				t.Errorf("sys %+v, want a new session and no controlling terminal", sys)
			}
		})
		for _, c := range []struct {
			name  string
			owner uint32
			argv  []string
		}{
			{"mode 0775", owner, []string{mk("g", 0o775)}},
			{"mode 0757", owner, []string{mk("o", 0o757)}},
			{"another owner", owner + 1, []string{good}},
			{"a relative path", owner, []string{"good"}},
			{"an unclean path", owner, []string{dir + "/./good"}},
			{"a symbolic link", owner, []string{link}},
			{"a folder", owner, []string{folder}},
			{"a missing file", owner, []string{filepath.Join(dir, "none")}},
			{"an empty vector", owner, nil},
		} {
			t.Run(c.name, func(t *testing.T) {
				r, child, err := launch(t, c.owner, c.argv)
				if err == nil || child != nil {
					t.Fatalf("started: %v %v", child, err)
				}
				if log := r.callList(); len(log) != 0 {
					t.Errorf("calls %v: something was done before the refusal", log)
				}
			})
		}
	})

	// ---- GivesUpAControllingTerminal ----

	t.Run("GivesUpAControllingTerminal", func(t *testing.T) {
		t.Run("InProcessOrder", func(t *testing.T) {
			r := newMDRig(t, false)
			good := filepath.Join(t.TempDir(), "tool")
			must(t, os.WriteFile(good, []byte("x"), 0o755))
			r.d.ruleOwner = uint32(os.Geteuid())
			c, err := managedLauncher{d: r.d}.Launch([]string{good})
			must(t, err)
			c.Close()
			log := r.callList()
			if t0, s := slices.Index(log, "terminal"), slices.Index(log, "start"); t0 < 0 || s < t0 {
				t.Errorf("calls %v: the terminal is not given up before the start", log)
			}
		})
	})

	// ---- ExitStatusIsTheChilds ----

	t.Run("ExitStatusIsTheChilds", func(t *testing.T) {
		t.Run("results", func(t *testing.T) {
			for _, c := range []struct {
				name string
				res  sandboxstart.WorkloadResult
				code int
				line string
			}{
				{"exited without a status", sandboxstart.WorkloadResult{Code: startwire.CodeExited}, exitSetup, "managed-start: exited (step no-exit)"},
				{"holder gone", sandboxstart.WorkloadResult{Code: startwire.CodeHolderGone, Step: "wait"}, exitSetup, "managed-start: holder-gone (step wait)"},
				{"plan mismatch", sandboxstart.WorkloadResult{Code: startwire.CodePlanMismatch, Step: "verify"}, exitSetup, "managed-start: plan-mismatch (step verify)"},
				{"a code outside the list", sandboxstart.WorkloadResult{Code: "no-such-code", Step: "hello"}, exitSetup, "managed-start: a code outside the list"},
				{"a step outside the rule", sandboxstart.WorkloadResult{Code: startwire.CodeCheckFailed, Step: "Bad\nStep"}, exitSetup, "managed-start: a code outside the list"},
				{"no step", sandboxstart.WorkloadResult{Code: startwire.CodeCheckFailed}, exitSetup, "managed-start: a code outside the list"},
				{"signaled", sandboxstart.WorkloadResult{Code: startwire.CodeExited, Exit: &startwire.Exit{How: startwire.HowSignaled, Signal: 15}}, 143, ""},
				{"a status out of range", sandboxstart.WorkloadResult{Code: startwire.CodeExited, Exit: &startwire.Exit{How: startwire.HowExited, Code: 256}}, exitSetup, "managed-start: a code outside the list"},
			} {
				t.Run(c.name, func(t *testing.T) {
					r := newMDRig(t, true)
					r.result = c.res
					code, line := r.run()
					if code != c.code {
						t.Errorf("exit %d, want %d", code, c.code)
					}
					if c.line == "" {
						if line != "" {
							t.Errorf("stderr %q, want nothing", line)
						}
						return
					}
					oneLine(t, line)
					if line != "ataniq-probe: "+c.line+"\n" {
						t.Errorf("stderr %q, want %q", line, c.line)
					}
				})
			}
		})
	})

	// ---- HandsRunWorkloadItsOwnFacts ----

	t.Run("HandsRunWorkloadItsOwnFacts", func(t *testing.T) {
		r := newMDRig(t, true)
		r.d.ruleRoot, r.d.ruleOwner = "/rule-root", 4242
		if code, line := r.run(); code != 0 || line != "" {
			t.Fatalf("exit %d, stderr %q", code, line)
		}
		cfg := r.cfg
		if cfg == nil {
			t.Fatal("RunWorkload was not called")
		}
		dev, ino := r.gd.idParts(t, startSockName)
		if cfg.HookDir != r.hook || cfg.InputsPath != testInputs {
			t.Errorf("hook folder %q inputs %q, want the command line's", cfg.HookDir, cfg.InputsPath)
		}
		if cfg.Pinned != (startwire.FileID{Dev: dev, Ino: ino}) {
			t.Errorf("pinned %+v", cfg.Pinned)
		}
		if cfg.WorkDir != r.work || cfg.Self != r.self || cfg.GID != r.gid {
			t.Errorf("work %+v self %+v gid %d, want the deps' %+v %+v %d", cfg.WorkDir, cfg.Self, cfg.GID, r.work, r.self, r.gid)
		}
		if cfg.Rule != (managedprovision.Rule{Root: "/rule-root", Owner: 4242}) {
			t.Errorf("rule %+v, want the deps'", cfg.Rule)
		}
		if cfg.Host == nil {
			t.Error("no host")
		}
		if _, ok := cfg.Launcher.(managedLauncher); !ok {
			t.Errorf("the launcher is %T, want the probe's", cfg.Launcher)
		}
		if cfg.After != nil {
			t.Error("a clock was given")
		}
		h := hostManagedDeps()
		if got := (managedprovision.Rule{Root: h.ruleRoot, Owner: h.ruleOwner}); !reflect.DeepEqual(got, managedprovision.RootRule()) {
			t.Errorf("the host's rule is %+v, want root's %+v", got, managedprovision.RootRule())
		}
		if env := h.childEnv(); env == nil || len(env) != 0 {
			t.Errorf("the child environment is %#v, want empty and not nil", env)
		}
	})

	// ---- PeerFactsFromTheKernel ----

	t.Run("PeerFactsFromTheKernel", func(t *testing.T) {
		d := newGateDir(t, t.TempDir())
		l := d.listen(t, "s")
		pin, err := sockpin.Open(d.fd, "s")
		must(t, err)
		defer pin.Close()
		sock, err := pin.Connect()
		must(t, err)
		own(t, sock)
		text, err := os.ReadFile("/proc/self/cgroup")
		must(t, err)
		want, err := parseCgroup(string(text))
		if err != nil {
			t.Fatalf("this host's own cgroup is not read by the probe's parser: %v", err)
		}
		got, err := hostPeer(sock)
		must(t, err)
		if got.UID != uint32(os.Geteuid()) || got.Cgroup != want {
			t.Errorf("peer %+v, want user %d and group %s", got, os.Geteuid(), want)
		}
		_ = l
		for _, c := range []struct {
			name, text, want string
		}{
			{"one line", "0::/a/b.service", "/a/b.service"},
			{"a newline at its end", "0::/a/b.service\n", "/a/b.service"},
			{"cgroup version 1", "12:cpu:/a\n11:memory:/a\n", ""},
			{"hybrid", "1:name=systemd:/a\n0::/a\n", ""},
			{"two version 2 lines", "0::/a\n0::/b\n", ""},
			{"empty", "", ""},
			{"a deleted group", "0::/a/b (deleted)\n", ""},
			{"an unclean path", "0::/a/../b\n", ""},
			{"a relative path", "0::a/b\n", ""},
		} {
			p, err := parseCgroup(c.text)
			if (err == nil) != (c.want != "") || p != c.want {
				t.Errorf("%s: %q, %v; want %q", c.name, p, err, c.want)
			}
		}
	})
}
