//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/mountpoints"
	"ataniq/internal/leadsandbox/plan"
	"ataniq/internal/leadsandbox/profile"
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
	// modeManaged selects the fake managed mode in TestMain; settingsEnv names
	// the settings file.
	modeManaged = "managed"
	settingsEnv = "ATANIQ_PROBE_TEST_MANAGED"
	// sigAgentArg is the first argument of the signal agent.
	sigAgentArg = "sigagent"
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
		prepare: func(sandboxstart.PrepareConfig) (string, error) { trip("prepare"); return "", nil },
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

// stageInputs stages root's inputs file, the golden of the managed provision
// with its workspace replaced by a workspace of the test's, below a rule root
// of the test's, at DIR/lead.json (with the stamp beside it when stamp is
// true), the folders of mode 0755; it points the deps' rule, working folder
// and own user at them and returns the file's bytes and the workspace.
func (r *mdRig) stageInputs(dir string, stamp bool) (raw []byte, ws string) {
	t := r.t
	t.Helper()
	ws = filepath.Join(r.base, "ws")
	must(t, os.MkdirAll(ws, 0o700))
	must(t, os.Chmod(ws, 0o700))
	golden, err := os.ReadFile("../../internal/managedprovision/testdata/inputs.golden")
	must(t, err)
	raw = []byte(strings.ReplaceAll(string(golden), "/srv/sample/ws", ws))
	root := filepath.Join(r.base, "root")
	must(t, os.MkdirAll(filepath.Join(root, dir), 0o755))
	for p := filepath.Join(root, dir); len(p) >= len(root); p = filepath.Dir(p) {
		must(t, os.Chmod(p, 0o755))
	}
	must(t, os.WriteFile(filepath.Join(root, dir, "lead.json"), raw, 0o644))
	if stamp {
		must(t, os.WriteFile(filepath.Join(root, dir, "lead.provisioned"), nil, 0o644))
	}
	var st unix.Stat_t
	must(t, unix.Lstat(ws, &st))
	r.work = assert.FileIdentity{Device: uint64(st.Dev), Inode: uint64(st.Ino)}
	r.d.ruleRoot, r.d.ruleOwner = root, r.owner
	return raw, ws
}

// exeIdentity is the identity of the test binary.
func exeIdentity(t *testing.T) assert.FileIdentity {
	t.Helper()
	var st unix.Stat_t
	must(t, unix.Stat(testExe(t), &st))
	return assert.FileIdentity{Device: uint64(st.Dev), Inode: uint64(st.Ino)}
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

// holderEnd is the test's end of an accepted connection as the holder's
// reader and writer, with the guard's deadline.
type holderEnd struct{ fd int }

func (h holderEnd) Read(p []byte) (int, error) {
	ok, err := pollReadable(h.fd, guard)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, errors.New("nothing arrived within the guard")
	}
	for {
		n, err := unix.Read(h.fd, p)
		switch {
		case err == unix.EINTR:
			continue
		case err != nil:
			return 0, err
		case n == 0:
			return 0, io.EOF
		}
		return n, nil
	}
}

func (h holderEnd) Write(p []byte) (int, error) {
	err := writeAll(func(b []byte) (int, error) { return unix.SendmsgN(h.fd, b, nil, nil, unix.MSG_NOSIGNAL) }, p)
	if err != nil {
		return 0, err
	}
	return len(p), nil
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
		if len(lines) != 8 {
			t.Fatalf("the golden has %d lines, want 8", len(lines))
		}
		for i, want := range []string{optManagedStart, optHookDir, optRecordings, optInputs} {
			if got := lines[[]int{1, 2, 4, 6}[i]]; got != want {
				t.Errorf("line %d is %q, want %q", []int{2, 3, 5, 7}[i], got, want)
			}
		}
		stem := sampleStem(t)
		probe, hook := "/usr/lib/x/ataniq-probe", "/r/i/hook/"+stem
		subst := strings.NewReplacer("@PROBE@", probe, "@HOOKDIR@", hook, "@RECORDINGS@", "/var/lib/x-recordings",
			"@SANDBOX_INPUTS@", "/etc/x/sandbox-inputs", "@ROLE@", "p/lead")
		vec := strings.Split(subst.Replace(strings.TrimSuffix(string(raw), "\n")), "\n")
		if vec[0] != probe {
			t.Fatalf("the first line is %q, want the probe", vec[0])
		}
		a, err := parseManagedStart(vec[1:])
		if err != nil {
			t.Fatalf("the launcher's command line is refused: %v", err)
		}
		if a.HookDir != hook || a.Inputs != "/etc/x/sandbox-inputs/p/lead.json" || a.Recordings != "/var/lib/x-recordings" {
			t.Errorf("paths %+v", a)
		}
		if _, err := sandboxstart.LaunchFolderOf(a.HookDir); err != nil {
			t.Errorf("the hook folder fails the stem check: %v", err)
		}
		// Without one of the required lines, or with a flag line alone dropped,
		// the parser refuses; with the options swapped it accepts.
		for _, drop := range []int{1, 2, 4, 6} {
			cut := slices.Delete(slices.Clone(vec[1:]), drop-1, drop)
			if _, err := parseManagedStart(cut); err == nil {
				t.Errorf("accepted without line %d", drop+1)
			}
		}
		swapped := []string{vec[1], vec[6], vec[7], vec[4], vec[5], vec[2], vec[3]}
		if got, err := parseManagedStart(swapped); err != nil || got != a {
			t.Errorf("swapped options: %+v, %v", got, err)
		}
	})

	// ---- InputsPathOnlyFromTheCommandLine ----

	t.Run("InputsPathOnlyFromTheCommandLine", func(t *testing.T) {
		// run runs the real sequence behind the probe against a holder that
		// answers with start, and returns the holder's last frame and the exit.
		run := func(t *testing.T, r *mdRig, raw []byte, editGate func(*startwire.FileID)) (startwire.End, int, string, int) {
			t.Helper()
			versions := 0
			r.d.host = func() sandboxstart.WorkloadHost {
				return &countHost{WorkloadHost: sandboxstart.NewWorkloadHost(), n: &versions}
			}
			r.d.runWorkload = func(ctx context.Context, cfg sandboxstart.WorkloadConfig) sandboxstart.WorkloadResult {
				r.log("run")
				return sandboxstart.RunWorkload(ctx, cfg)
			}
			r.self = exeIdentity(t)
			type outcome struct {
				code int
				line string
			}
			done := make(chan outcome, 1)
			go func() {
				code, line := r.run()
				done <- outcome{code, line}
			}()
			c := accept(t, r.l)
			h := holderEnd{c.fd}
			rd := startwire.NewHolderReader(h)
			b, err := rd.Next()
			must(t, err)
			if hello, ok := b.(startwire.Hello); !ok || hello.Stem != r.stem {
				t.Fatalf("the first frame is %+v, want the hello of %s", b, r.stem)
			}
			l, err := sandboxstart.WireLaunch(sampleTuple())
			must(t, err)
			dev, ino := r.gd.idParts(t, startSockName)
			gate := startwire.FileID{Dev: dev, Ino: ino}
			if editGate != nil {
				editGate(&gate)
			}
			must(t, startwire.Write(h, startwire.Start{
				V: startwire.Version, Launch: l, InputsSHA256: managedprovision.Digest(raw), Gate: gate,
				HolderFacts: startwire.HolderFacts{Canary: startwire.Canary{TCP: "127.0.0.1:40123", Abstract: "sample-abstract"}},
				Plan:        startwire.PlanRef{Digest: strings.Repeat("d4", 32), ArgvSHA256: strings.Repeat("e5", 32)},
			}))
			b, err = rd.Next()
			must(t, err)
			end, ok := b.(startwire.End)
			if !ok {
				t.Fatalf("the last frame is %+v, want an end", b)
			}
			o := <-done
			if len(r.started) != 0 {
				t.Errorf("a process was started")
			}
			return end, o.code, o.line, versions
		}
		check := func(t *testing.T, r *mdRig, end startwire.End, code int, line string, versions int, want, step string) {
			t.Helper()
			if end.Code != want || end.Step != step {
				t.Errorf("the end is %s at %s, want %s at %s", end.Code, end.Step, want, step)
			}
			if code != exitSetup || line != fmt.Sprintf("ataniq-probe: managed-start: %s (step %s)\n", want, step) {
				t.Errorf("exit %d, stderr %q", code, line)
			}
			if versions != 0 {
				t.Errorf("a tool version was asked %d times", versions)
			}
		}
		t.Run("AnotherPathIsNotRead", func(t *testing.T) {
			r := newMDRig(t, true)
			// A valid copy lies where the command line does not name.
			raw, _ := r.stageInputs("other/sample", true)
			end, code, line, versions := run(t, r, raw, nil)
			check(t, r, end, code, line, versions, startwire.CodeInputsRefused, sandboxstart.StepValidate)
		})
		t.Run("TheCommandLinesPathIsRead", func(t *testing.T) {
			r := newMDRig(t, true)
			raw, _ := r.stageInputs("etc/sandbox-inputs/sample", true)
			end, code, line, versions := run(t, r, raw, nil)
			// The file passed; the golden's tools are not the rule owner's.
			check(t, r, end, code, line, versions, startwire.CodeToolRefused, sandboxstart.StepVersions)
		})
		t.Run("AnotherGateIsStartPeer", func(t *testing.T) {
			r := newMDRig(t, true)
			raw, _ := r.stageInputs("etc/sandbox-inputs/sample", true)
			end, code, line, versions := run(t, r, raw, func(g *startwire.FileID) { g.Ino++ })
			check(t, r, end, code, line, versions, startwire.CodeStartPeer, "start")
		})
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
		t.Run("Executed", func(t *testing.T) {
			e := newExec(t, execOpts{argv: agentArgv(t, 0, false)})
			c := accept(t, e.rig.l)
			e.expect(0)
			c.close()
			if rec := e.record(); rec.Dumpable != 0 {
				t.Errorf("PR_GET_DUMPABLE is %d when RunWorkload is called, want 0", rec.Dumpable)
			}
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

	// ---- ChildGetsNoExtraDescriptor ----

	t.Run("ChildGetsNoExtraDescriptor", func(t *testing.T) {
		e := newExec(t, execOpts{argv: agentArgv(t, 0, true), extra: 2})
		e.waitReady()
		a := e.agent()
		if len(a.FDs) != 0 {
			t.Errorf("the agent has descriptors above 2: %+v", a.FDs)
		}
		c := accept(t, e.rig.l)
		e.stdin.Close()
		e.expect(0)
		c.close()
		rec := e.record()
		held := 0
		for _, fd := range rec.FDs {
			held++
			if fd.Flags&unix.O_PATH != 0 {
				t.Errorf("descriptor %d is an O_PATH descriptor (%s) when RunWorkload is called", fd.FD, fd.Link)
			}
			if fd.Link == e.rig.hook || strings.HasPrefix(fd.Link, e.rig.hook+"/") {
				t.Errorf("descriptor %d is the hook folder's (%s)", fd.FD, fd.Link)
			}
			if !fd.Cloexec {
				t.Errorf("descriptor %d (%s) is not close-on-exec when RunWorkload is called", fd.FD, fd.Link)
			}
		}
		if held < 3 {
			t.Errorf("the record lists %d descriptors above 2: it did not see the connection and the inherited ones", held)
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
		t.Run("Executed", func(t *testing.T) {
			master, slave := openPTY(t)
			e := newExec(t, execOpts{argv: agentArgv(t, 5, true), tty: slave})
			slave.Close()
			waitReady(t, master)
			a := e.agent()
			if a.SID != a.PID || a.PGID != a.PID {
				t.Errorf("the agent does not lead its session: pid %d sid %d pgid %d", a.PID, a.SID, a.PGID)
			}
			if ours, _ := unix.Getsid(0); a.SID == ours || a.SID == e.cmd.Process.Pid {
				t.Errorf("the agent's session %d is the test's or the probe's", a.SID)
			}
			if a.DevTTY {
				t.Error("/dev/tty opens for the agent: it has a controlling terminal")
			}
			if a.TIOCGSID != -1 {
				t.Errorf("descriptor 0 belongs to session %d, want none", a.TIOCGSID)
			}
			accept(t, e.rig.l)
			release(t, master)
			e.expect(5)
		})
	})

	// ---- SignalsForwarded ----

	t.Run("SignalsForwarded", func(t *testing.T) {
		for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP, syscall.SIGQUIT} {
			t.Run(unix.SignalName(sig), func(t *testing.T) {
				out := filepath.Join(t.TempDir(), "sig.txt")
				e := newExec(t, execOpts{argv: []string{testExe(t), sigAgentArg, out}})
				e.waitReady()
				accept(t, e.rig.l)
				must(t, e.cmd.Process.Signal(sig))
				e.expect(100 + int(sig))
				got, err := os.ReadFile(out)
				must(t, err)
				if string(got) != strconv.Itoa(int(sig)) {
					t.Errorf("the agent got signal %q, want %d", got, sig)
				}
			})
		}
	})

	// ---- ExitStatusIsTheChilds ----

	t.Run("ExitStatusIsTheChilds", func(t *testing.T) {
		for _, code := range []int{0, 3, 97, 98} {
			t.Run("exit"+strconv.Itoa(code), func(t *testing.T) {
				e := newExec(t, execOpts{argv: agentArgv(t, code, false)})
				accept(t, e.rig.l)
				e.expect(code)
				if code != exitSetup && e.stderr.Len() != 0 {
					t.Errorf("stderr %q, want nothing", e.stderr)
				}
			})
		}
		t.Run("killed", func(t *testing.T) {
			e := newExec(t, execOpts{argv: agentArgv(t, 0, true)})
			e.waitReady()
			accept(t, e.rig.l)
			must(t, unix.Kill(e.agent().PID, unix.SIGKILL))
			e.expect(128 + int(unix.SIGKILL))
			if e.stderr.Len() != 0 {
				t.Errorf("stderr %q, want nothing", e.stderr)
			}
		})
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

	// ---- WrongBindingReleasesNothing ----

	t.Run("WrongBindingReleasesNothing", func(t *testing.T) {
		for _, rt := range profile.Runtimes() {
			t.Run(string(rt), func(t *testing.T) { wrongBinding(t, rt) })
		}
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

	// ---- StopEndsTheChildsGroup ----

	t.Run("StopEndsTheChildsGroup", func(t *testing.T) {
		e := newExec(t, execOpts{argv: agentArgv(t, 0, true)})
		e.waitReady()
		a := e.agent()
		c := accept(t, e.rig.l)
		c.close()
		code := e.wait()
		if code != exitSetup || e.stderr.String() != "ataniq-probe: managed-start: holder-gone (step wait)\n" {
			t.Errorf("exit %d, stderr %q", code, e.stderr)
		}
		if err := unix.Kill(-a.PGID, 0); err != unix.ESRCH {
			t.Errorf("kill(-%d, 0) is %v, want ESRCH: a member of the group is left", a.PGID, err)
		}
	})
}

// countHost counts the calls that ask for a tool's version.
type countHost struct {
	sandboxstart.WorkloadHost
	n *int
}

func (h *countHost) ToolVersions(ctx context.Context, tools sandboxstart.ToolPaths) sandboxstart.ToolVersions {
	*h.n++
	return h.WorkloadHost.ToolVersions(ctx, tools)
}

// ---- the executed rig ----

// managedSettings is what the fake managed mode of the executed probe reads
// from the file settingsEnv names.
type managedSettings struct {
	Cgroup     string   `json:"cgroup"`
	PeerCgroup string   `json:"peer_cgroup"`
	UID        uint32   `json:"uid"`
	GID        uint32   `json:"gid"`
	RuleOwner  uint32   `json:"rule_owner"`
	Argv       []string `json:"argv"`
	Record     string   `json:"record"`
}

// workloadRecord is what the stand-in of RunWorkload saw.
type workloadRecord struct {
	HookDir    string                `json:"hook_dir"`
	InputsPath string                `json:"inputs_path"`
	Pinned     startwire.FileID      `json:"pinned"`
	WorkDir    assert.FileIdentity   `json:"work_dir"`
	Self       assert.FileIdentity   `json:"self"`
	GID        uint32                `json:"gid"`
	Rule       managedprovision.Rule `json:"rule"`
	Dumpable   int                   `json:"dumpable"`
	FDs        []agentFD             `json:"fds"`
}

// executedManagedDeps is the deps of the fake managed mode: the host's, with
// what the settings name and the stand-in of RunWorkload.
func executedManagedDeps() managedDeps {
	var s managedSettings
	data, err := os.ReadFile(os.Getenv(settingsEnv))
	if err == nil {
		err = json.Unmarshal(data, &s)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "test managed mode:", err)
		os.Exit(120)
	}
	d := hostManagedDeps()
	d.readCgroup = func() (string, error) { return s.Cgroup, nil }
	d.readProcs = func(string) (string, error) { return strconv.Itoa(os.Getpid()) + "\n", nil }
	d.ids = func() (uint32, uint32) { return s.UID, s.GID }
	d.peer = func(sock int) (peerFacts, error) {
		cred, err := unix.GetsockoptUcred(sock, unix.SOL_SOCKET, unix.SO_PEERCRED)
		return peerFacts{UID: cred.Uid, Cgroup: s.PeerCgroup}, err
	}
	d.ruleOwner = s.RuleOwner
	d.childEnv = os.Environ
	d.runWorkload = func(_ context.Context, cfg sandboxstart.WorkloadConfig) sandboxstart.WorkloadResult {
		return standIn(s, cfg)
	}
	return d
}

// standIn is the sequence's stand-in: it records the configuration, writes one
// byte on the connection, launches the vector the settings name and waits for
// the child or for the end of the connection, as RunWorkload's step 9 does.
func standIn(s managedSettings, cfg sandboxstart.WorkloadConfig) sandboxstart.WorkloadResult {
	rec := workloadRecord{HookDir: cfg.HookDir, InputsPath: cfg.InputsPath, Pinned: cfg.Pinned, WorkDir: cfg.WorkDir, Self: cfg.Self,
		GID: cfg.GID, Rule: cfg.Rule}
	rec.Dumpable, _ = unix.PrctlRetInt(unix.PR_GET_DUMPABLE, 0, 0, 0, 0)
	entries, _ := os.ReadDir("/proc/self/fd")
	for _, e := range entries {
		fd, err := strconv.Atoi(e.Name())
		if err != nil || fd < 3 {
			continue
		}
		fl, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
		if err != nil {
			continue
		}
		flags, _ := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
		link, _ := os.Readlink("/proc/self/fd/" + e.Name())
		rec.FDs = append(rec.FDs, agentFD{FD: fd, Flags: flags, Cloexec: fl&unix.FD_CLOEXEC != 0, Link: link})
	}
	if data, err := json.Marshal(rec); err == nil {
		os.WriteFile(s.Record, data, 0o600)
	}
	defer cfg.Conn.Close()
	cfg.Conn.Write([]byte{0x2a})
	if len(s.Argv) == 0 {
		return sandboxstart.WorkloadResult{Code: startwire.CodeExited, Exit: &startwire.Exit{How: startwire.HowExited}}
	}
	child, err := cfg.Launcher.Launch(s.Argv)
	if err != nil {
		return sandboxstart.WorkloadResult{Code: startwire.CodeLaunchFailed, Step: sandboxstart.StepLaunch}
	}
	defer child.Close()
	gone := make(chan struct{})
	go func() {
		var b [1]byte
		io.ReadFull(cfg.Conn, b[:])
		close(gone)
	}()
	select {
	case <-child.Exited():
		x := child.Status()
		return sandboxstart.WorkloadResult{Code: startwire.CodeExited, Exit: &x}
	case <-gone:
		child.Stop(assert.StopTermWait)
		return sandboxstart.WorkloadResult{Code: startwire.CodeHolderGone, Step: "wait"}
	}
}

// sigAgentMain is the signal agent: it catches the four signals, says READY on
// descriptor 1, writes the number of the first it gets to its file and exits
// with 100 plus it.
func sigAgentMain(args []string) int {
	c := make(chan os.Signal, 4)
	signal.Notify(c, forwarded...)
	unix.Write(1, []byte("READY\n"))
	s := (<-c).(syscall.Signal)
	if err := os.WriteFile(args[0], []byte(strconv.Itoa(int(s))), 0o600); err != nil {
		return 120
	}
	return 100 + int(s)
}

// agentArgv is the vector of the test agent: the test binary again.
func agentArgv(t *testing.T, exit int, hold bool) []string {
	t.Helper()
	h := holdNone
	if hold {
		h = holdAfter
	}
	return []string{testExe(t), "agent", filepath.Join(t.TempDir(), "agent.json"), strconv.Itoa(exit), h}
}

// execOpts says how newExec starts the probe.
type execOpts struct {
	argv  []string // the vector the stand-in launches
	extra int      // inherited descriptors from 3 up, not close-on-exec
	tty   *os.File // the slave side of a PTY as the three streams and the controlling terminal
}

// execRun is an executed probe in the fake managed mode.
type execRun struct {
	*probeRun
	rig    *mdRig
	set    managedSettings
	stdin  *os.File // the test's end of the agent's standard input pipe
	stdout int      // the read end of the agent's standard output pipe
}

// pipe makes a blocking pipe (os.Pipe's ends are non-blocking, which a child
// that inherits one would see).
func blockingPipe(t *testing.T) (r, w *os.File) {
	t.Helper()
	var p [2]int
	must(t, unix.Pipe2(p[:], unix.O_CLOEXEC))
	r, w = os.NewFile(uintptr(p[0]), "pipe-r"), os.NewFile(uintptr(p[1]), "pipe-w")
	t.Cleanup(func() { r.Close(); w.Close() })
	return r, w
}

func newExec(t *testing.T, o execOpts) *execRun {
	t.Helper()
	rig := newMDRig(t, true)
	dir := t.TempDir()
	s := managedSettings{
		Cgroup: rig.cgroup, PeerCgroup: rig.holderCg, UID: rig.uid, GID: rig.gid, RuleOwner: uint32(os.Geteuid()),
		Argv: o.argv, Record: filepath.Join(dir, "record.json"),
	}
	data, err := json.Marshal(s)
	must(t, err)
	file := filepath.Join(dir, "settings.json")
	must(t, os.WriteFile(file, data, 0o600))
	env := append(baseEnv(modeManaged), settingsEnv+"="+file)
	cmd := exec.Command(testExe(t), rig.args()...)
	cmd.Env = env
	e := &execRun{rig: rig, set: s}
	r := &probeRun{t: t, cmd: cmd, env: env, stderr: &bytes.Buffer{}}
	if len(o.argv) > 2 {
		r.out = o.argv[2]
	}
	e.probeRun = r
	var closeAfter []*os.File
	if o.tty != nil {
		cmd.Stdin, cmd.Stdout, cmd.Stderr = o.tty, o.tty, o.tty
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	} else {
		in, inW := blockingPipe(t)
		out, outW := blockingPipe(t)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = in, outW, r.stderr
		e.stdin, e.stdout = inW, int(out.Fd())
		closeAfter = append(closeAfter, in, outW)
	}
	for i := 0; i < o.extra; i++ {
		f, err := os.Open("/dev/null")
		must(t, err)
		cmd.ExtraFiles = append(cmd.ExtraFiles, f)
		closeAfter = append(closeAfter, f)
	}
	must(t, cmd.Start())
	for _, f := range closeAfter {
		f.Close()
	}
	t.Cleanup(func() {
		if !r.waited {
			cmd.Process.Kill()
			cmd.Wait()
		}
	})
	return e
}

// waitReady waits for the agent's READY on its standard output.
func (e *execRun) waitReady() {
	e.t.Helper()
	var seen []byte
	for !bytes.Contains(seen, []byte("READY")) {
		if !mustPoll(e.t, e.stdout) {
			e.t.Fatalf("the agent did not say READY (stderr: %s)", e.stderr)
		}
		buf := make([]byte, 64)
		n, err := unix.Read(e.stdout, buf)
		if err != nil || n == 0 {
			e.t.Fatalf("reading the agent's output: %d %v", n, err)
		}
		seen = append(seen, buf[:n]...)
	}
}

func mustPoll(t *testing.T, fd int) bool {
	t.Helper()
	ok, err := pollReadable(fd, guard)
	must(t, err)
	return ok
}

// expect waits for the probe and checks its exit status.
func (e *execRun) expect(code int) {
	e.t.Helper()
	if got := e.wait(); got != code {
		e.t.Fatalf("exit %d, want %d (stderr: %s)", got, code, e.stderr)
	}
}

// record reads what the stand-in saw.
func (e *execRun) record() workloadRecord {
	e.t.Helper()
	data, err := os.ReadFile(e.set.Record)
	if err != nil {
		e.t.Fatalf("the stand-in left no record: %v (stderr: %s)", err, e.stderr)
	}
	var rec workloadRecord
	must(e.t, json.Unmarshal(data, &rec))
	return rec
}

// ---- WrongBindingReleasesNothing ----

// wrongBinding runs the inside mode on the managed plan's own vector, with
// each of the four members of the binding wrong in turn, and a frame of
// version 1.
func wrongBinding(t *testing.T, rt profile.Runtime) {
	f := newPlanFixture(t, rt, false)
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
		Path: filepath.Join(filepath.Dir(f.in.StateRoot), "hook", sampleStem(t), startSockName),
		Dev:  1, Ino: 4242, ReportFD: sandboxstart.GateReportFD, ReleaseFD: sandboxstart.GateReleaseFD,
		RoleEpoch: 9, Intent: strings.Repeat("0b", 16),
	}
	p, err := plan.Build(f.in, plan.Options{
		PastaPath: "/usr/bin/pasta", BwrapPath: "/usr/bin/bwrap", AgentArgv: []string{"/ataniq/agent/bin/" + string(rt)},
		HostSources: host, SourceWalks: walks, Gate: gate,
	})
	must(t, err)
	at := slices.Index(p.Inner, profile.ProbeInside)
	if at < 0 {
		t.Fatalf("the inner command %q has no probe", p.Inner)
	}
	inner := p.Inner[at+1:]
	spec := testSpec(t)
	spec.Digest = p.Digest
	specPath := writeSpec(t, spec)
	parsed, err := parseInside(inner)
	must(t, err)
	right := *parsed.Expect

	// start runs the inside mode on the plan's own command line, with the spec
	// and the agent replaced, and the connection at both numbers.
	start := func(t *testing.T) (*probeRun, *os.File) {
		t.Helper()
		out := filepath.Join(t.TempDir(), "agent.json")
		args := slices.Clone(inner)
		for i := 0; i < len(args); i++ {
			if args[i] == "--spec" {
				args[i+1] = specPath
			}
			if args[i] == optEnd {
				args = append(args[:i+1], testExe(t), "agent", out, "7", "0")
				break
			}
		}
		pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
		must(t, err)
		must(t, unix.SetNonblock(pair[0], true))
		holder := os.NewFile(uintptr(pair[0]), "holder")
		var files []*os.File
		for n := 3; n <= max(parsed.ReportFD, parsed.ReleaseFD); n++ {
			switch n {
			case parsed.ReportFD, parsed.ReleaseFD:
				files = append(files, os.NewFile(uintptr(dupCloexec(t, pair[1])), "probe-end"))
			default:
				null, err := os.Open("/dev/null")
				must(t, err)
				files = append(files, null)
			}
		}
		unix.Close(pair[1])
		cmd := exec.Command(testExe(t), args...)
		r := &probeRun{t: t, cmd: cmd, env: baseEnv(modeFake), stderr: &bytes.Buffer{}, out: out}
		cmd.Env = r.env
		cmd.Stdout, cmd.Stderr = r.stderr, r.stderr
		cmd.ExtraFiles = files
		must(t, cmd.Start())
		for _, f := range files {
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
		return line
	}
	bound := func(b assert.ReleaseBinding, line []byte) []byte {
		fr, err := assert.BoundReleaseFrame(b, line)
		must(t, err)
		return fr
	}
	wrong := []struct {
		name  string
		frame func(line []byte) []byte
	}{
		{"the role epoch plus one", func(line []byte) []byte {
			b := right
			b.RoleEpoch++
			return bound(b, line)
		}},
		{"another intent", func(line []byte) []byte {
			b := right
			b.Intent = strings.Repeat("0c", 16)
			return bound(b, line)
		}},
		{"another digest", func(line []byte) []byte {
			b := right
			b.Digest = strings.Repeat("ab", 32)
			return bound(b, line)
		}},
		{"a report line with one byte changed", func(line []byte) []byte {
			changed := slices.Clone(line)
			i := len(changed) - 2
			if changed[i] == '0' {
				changed[i] = '1'
			} else {
				changed[i] = '0'
			}
			return bound(right, changed)
		}},
		{"the version 1 frame of the right digest and line", func(line []byte) []byte {
			fr, err := assert.ReleaseFrame(right.Digest, line)
			must(t, err)
			return fr
		}},
	}
	for _, w := range wrong {
		t.Run(w.name, func(t *testing.T) {
			r, h := start(t)
			line := readLine(t, h)
			r.noAgent()
			_, err := h.Write(w.frame(line))
			must(t, err)
			if code := r.wait(); code != exitNotReleased {
				t.Fatalf("exit %d, want %d (stderr: %s)", code, exitNotReleased, r.stderr)
			}
			oneLine(t, r.stderr.String())
			r.noAgent()
		})
	}
	t.Run("all four right", func(t *testing.T) {
		r, h := start(t)
		line := readLine(t, h)
		r.noAgent()
		_, err := h.Write(bound(right, line))
		must(t, err)
		if code := r.wait(); code != 7 {
			t.Fatalf("exit %d, want the agent's 7 (stderr: %s)", code, r.stderr)
		}
		if a := r.agent(); len(a.FDs) != 0 {
			t.Errorf("the agent has descriptors above 2: %+v", a.FDs)
		}
	})
}

// The recordings folders of the two layouts, written out: the release
// layout's (internal/hostlayout/production.go:28, RecordingsDir) and the dev
// launch layout's (internal/hostlayout/layout_devlaunch.go:55). The probe
// imports no layout, so the values stand here and a change of either is a
// change of this test too.
var recordingsLayouts = []struct{ name, dir string }{
	{"release", "/var/lib/ataniq-recordings"},
	{"devlaunch", "/var/lib/ataniq-devlaunch-recordings"},
}

// launcherVector is the launcher's golden vector of the workload with the
// rig's hook folder, the command lines' inputs path and recordings as its
// recordings folder, without the program.
func launcherVector(t *testing.T, r *mdRig, recordings string) []string {
	t.Helper()
	raw, err := os.ReadFile("../../internal/launcher/testdata/workload-argv.golden")
	must(t, err)
	subst := strings.NewReplacer("@PROBE@", "/usr/lib/x/ataniq-probe", "@HOOKDIR@", r.hook, "@RECORDINGS@", recordings,
		"@SANDBOX_INPUTS@", filepath.Dir(filepath.Dir(testInputs)), "@ROLE@", "sample/lead")
	vec := strings.Split(subst.Replace(strings.TrimSuffix(string(raw), "\n")), "\n")
	if strings.Contains(strings.Join(vec, "\n"), "@") {
		t.Fatalf("the golden has a placeholder this test does not fill: %q", vec)
	}
	return vec[1:]
}

// givenRecordings runs the start mode in process on args, through the real
// parser and the real dial, and returns the recordings folder RunWorkload
// was given.
func givenRecordings(t *testing.T, r *mdRig, args []string) string {
	t.Helper()
	if code, line := r.runArgs(args); code != 0 || line != "" {
		t.Fatalf("exit %d, stderr %q", code, line)
	}
	if r.cfg == nil {
		t.Fatal("RunWorkload was not called")
	}
	return r.cfg.RecordingsDir
}

// TestProbeManagedStartRecordings is the start mode's --recordings option:
// the parser's rules, the launcher's golden read by the parser, and the
// holder paths that the folder from the command line adds to the starter's
// own check of the binds.
func TestProbeManagedStartRecordings(t *testing.T) {
	hook := "/r/i/hook/" + sampleStem(t)
	in := "/etc/x/sandbox-inputs/p/lead.json"
	rec := recordingsLayouts[0].dir
	ok := func(opts ...string) []string { return append([]string{optManagedStart}, opts...) }

	t.Run("ParserAcceptsItOnceAnywhere", func(t *testing.T) {
		for _, c := range []struct {
			name string
			args []string
		}{
			{"between", ok(optHookDir, hook, optRecordings, rec, optInputs, in)},
			{"first", ok(optRecordings, rec, optHookDir, hook, optInputs, in)},
			{"last", ok(optHookDir, hook, optInputs, in, optRecordings, rec)},
			{"after the inputs first", ok(optInputs, in, optRecordings, rec, optHookDir, hook)},
		} {
			a, err := parseManagedStart(c.args)
			if err != nil || a != (managedStartArgs{HookDir: hook, Inputs: in, Recordings: rec}) {
				t.Errorf("%s: %+v, %v", c.name, a, err)
			}
		}
		// Absent is no folder: the comparison of the two halves, not the
		// parser, refuses a start in which only one half names it.
		a, err := parseManagedStart(ok(optHookDir, hook, optInputs, in))
		if err != nil || a != (managedStartArgs{HookDir: hook, Inputs: in}) {
			t.Errorf("without the option: %+v, %v", a, err)
		}
	})

	t.Run("ParserRefusals", func(t *testing.T) {
		for _, c := range []struct {
			name string
			args []string
		}{
			{"twice", ok(optHookDir, hook, optRecordings, rec, optRecordings, rec, optInputs, in)},
			{"twice with another folder", ok(optRecordings, rec, optHookDir, hook, optInputs, in, optRecordings, "/var/lib/other")},
			{"value missing at the end", ok(optHookDir, hook, optInputs, in, optRecordings)},
			{"value missing before an option", ok(optHookDir, hook, optRecordings, optInputs, in)},
			{"value starts with two hyphens", ok(optHookDir, hook, optRecordings, "--x", optInputs, in)},
			{"relative", ok(optHookDir, hook, optRecordings, "var/lib/ataniq-recordings", optInputs, in)},
			{"empty", ok(optHookDir, hook, optRecordings, "", optInputs, in)},
			{"the root", ok(optHookDir, hook, optRecordings, "/", optInputs, in)},
			{"dot-dot", ok(optHookDir, hook, optRecordings, "/var/lib/../rec", optInputs, in)},
			{"a dot", ok(optHookDir, hook, optRecordings, "/var/lib/./rec", optInputs, in)},
			{"a trailing slash", ok(optHookDir, hook, optRecordings, rec+"/", optInputs, in)},
			{"a double slash", ok(optHookDir, hook, optRecordings, "/var//lib/rec", optInputs, in)},
			{"without the hook folder", ok(optRecordings, rec, optInputs, in)},
			{"without the inputs", ok(optHookDir, hook, optRecordings, rec)},
			{"a positional after it", ok(optHookDir, hook, optRecordings, rec, "extra", optInputs, in)},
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
		// The prepare mode has no recordings folder.
		for _, args := range [][]string{
			{optManagedPrepare, optRecordings, rec, optInputs, in},
			{optManagedPrepare, optInputs, in, optRecordings, rec},
		} {
			if _, err := parseManagedPrepare(args); err == nil {
				t.Errorf("the prepare mode accepted %q", args)
			}
		}
	})

	t.Run("LaunchersGoldenGivesTheLayoutsFolder", func(t *testing.T) {
		for _, lay := range recordingsLayouts {
			t.Run(lay.name, func(t *testing.T) {
				r := newMDRig(t, true)
				args := launcherVector(t, r, lay.dir)
				a, err := parseManagedStart(args)
				if err != nil {
					t.Fatalf("the launcher's command line is refused: %v", err)
				}
				if a.Recordings != lay.dir || a.HookDir != r.hook || a.Inputs != testInputs {
					t.Errorf("parsed %+v, want the folder %q", a, lay.dir)
				}
				// The same vector through the start mode: RunWorkload gets the
				// folder from the command line and from nowhere else.
				if got := givenRecordings(t, r, args); got != lay.dir {
					t.Errorf("RunWorkload was given the recordings folder %q, want %q", got, lay.dir)
				}
			})
		}
		t.Run("WithoutTheOptionNone", func(t *testing.T) {
			r := newMDRig(t, true)
			if got := givenRecordings(t, r, r.args()); got != "" {
				t.Errorf("RunWorkload was given the recordings folder %q without the option", got)
			}
		})
	})

	// A launcher and a holder of one deploy both name the layout's folder. In
	// a mixed deploy one half names it and the other none, and the holder
	// refuses the starter's spec at its comparison of the holder paths
	// (sandboxstart checkReady, reason spec-refused, before the launch order,
	// so before the workload runs; covered by sandboxstart's
	// TestRecordingsHolder OnlyTheHolderNamesOneRefused and
	// OnlyTheStarterNamesOneRefused). Here: the starter's half of each case,
	// through the real command line, gives exactly the starter's input of
	// those cases.
	t.Run("OneHalfOnlyGivesTheComparisonsInputs", func(t *testing.T) {
		for _, lay := range recordingsLayouts {
			t.Run(lay.name, func(t *testing.T) {
				// A launcher without the option and a holder that names the
				// folder: the starter names none.
				r := newMDRig(t, true)
				older := launcherVector(t, r, lay.dir)
				at := slices.Index(older, optRecordings)
				if at < 0 {
					t.Fatalf("the launcher's vector %q has no %s", older, optRecordings)
				}
				older = slices.Delete(older, at, at+2)
				if got := givenRecordings(t, r, older); got != "" {
					t.Errorf("without the option the starter names %q", got)
				}
				// The launcher with the option and a holder that names none:
				// the starter names the folder.
				r = newMDRig(t, true)
				if got := givenRecordings(t, r, launcherVector(t, r, lay.dir)); got != lay.dir {
					t.Errorf("with the option the starter names %q, want %q", got, lay.dir)
				}
			})
		}
	})

	// The starter's own outside check of the binds (the first half of
	// sandboxstart checkHolderPaths, assert.CheckHolderBinds over the binds
	// of the lead's definition) with the holder paths the command line gives:
	// a lead definition that binds the folder, a path below it or its parent
	// is refused once the command line names the folder, for each layout, and
	// passes without it.
	t.Run("BindsReachingTheFolderRefused", func(t *testing.T) {
		for _, lay := range recordingsLayouts {
			for _, src := range []struct{ name, path string }{
				{"TheFolder", lay.dir},
				{"BelowIt", lay.dir + "/sample"},
				{"ItsParent", filepath.Dir(lay.dir)},
			} {
				t.Run(lay.name+"/"+src.name, func(t *testing.T) {
					f := newPlanFixture(t, profile.Runtimes()[0], false)
					f.in.LeadSkills = src.path
					binds, err := f.in.Binds()
					must(t, err)
					if !slices.ContainsFunc(binds, func(b profile.Bind) bool { return b.Source == src.path }) {
						t.Fatalf("no bind takes its source from %s: the case proves nothing", src.path)
					}
					for _, given := range []bool{true, false} {
						r := newMDRig(t, true)
						args := launcherVector(t, r, lay.dir)
						if !given {
							at := slices.Index(args, optRecordings)
							args = slices.Delete(args, at, at+2)
						}
						dir := givenRecordings(t, r, args)
						launchDir, err := sandboxstart.LaunchFolderOf(r.hook)
						must(t, err)
						// The starter's holder paths: the launch and hook
						// folders, the pin's holder folder, then the folder.
						paths := []string{launchDir, r.hook, f.in.Layout().Holder()}
						if dir != "" {
							paths = append(paths, dir)
						}
						res := assert.CheckHolderBinds(binds, paths)
						switch {
						case given && res.Status != assert.StatusFailed:
							t.Errorf("with the folder named: %+v, want a refusal", res)
						case !given && res.Status != assert.StatusOK:
							t.Errorf("without the folder: %+v, want the binds to pass", res)
						}
					}
				})
			}
		}
	})
}
