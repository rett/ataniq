//go:build linux && ataniq_devlaunch

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/activation"
	"ataniq/internal/clientapi"
	"ataniq/internal/homegate"
	"ataniq/internal/hostlayout"
	"ataniq/internal/leaddaemon"
	"ataniq/internal/leadlock"
	"ataniq/internal/leadunit"
)

// The values of the waiver fixture, internal/activation/testdata/waiver.json.
// The digest and the words were computed outside Go once:
//
//	(printf 'ataniq.devlaunch.waiver.v1\0'; cat internal/activation/testdata/waiver.json) | sha256sum
//
// gives the digest below, and its first eight bytes (59 a0 66 0f 0c 90 eb d3,
// that is 89, 160, 102, 15, 12, 144, 235 and 211) are the indexes of the eight
// words in the list of internal/approval/seatpair/words.go.
const (
	fixtureDigest = "59a0660f0c90ebd3110a55cb1cb9b933796b3db2e28ce366d7214015fee461c4"
	fixtureWords  = "flint ocean gopher barn banjo marble trout scarf"
	fixtureReason = "trial of the managed path before its checks exist"
	fixtureStart  = "<4>ataniqd: DEV LAUNCH MODE ATANIQ-DEVLAUNCH-BUILD-v1 sunset 2027-01-30T00:00:00Z\n"
)

// bannerFor is the banner line the fixture gives with h hours left, or none
// when h is negative.
func bannerFor(h string) string {
	return "<4>ataniqd: DEV LAUNCH MODE: unqualified, no signed go. Waiver " + fixtureWords +
		" epoch 3 expires 2026-01-09T03:04:05Z " + h + ". Reason: " + fixtureReason + "\n"
}

// logBuffer is a log the goroutine of the setter writes to while a test reads.
type logBuffer struct {
	mu    sync.Mutex
	lines []string
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, string(p))
	return len(p), nil
}

func (l *logBuffer) get() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.lines)
}

// waitLines waits until the log holds n writes and returns them.
func (l *logBuffer) waitLines(t *testing.T, n int) []string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if got := l.get(); len(got) >= n {
			if len(got) != n {
				t.Fatalf("the log holds %d writes, want %d: %q", len(got), n, got)
			}
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("the log holds %q, want %d writes", l.get(), n)
		}
		time.Sleep(time.Millisecond)
	}
}

func fixtureBytes(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("../../internal/activation/testdata/waiver.json")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// fixtureState is the Valid state of the fixture, built from its bytes with the
// dev decoder and digest, never by a reader.
func fixtureState(t *testing.T) activation.State {
	t.Helper()
	file := fixtureBytes(t)
	rec, err := activation.Decode(file)
	if err != nil {
		t.Fatal(err)
	}
	return activation.State{Status: activation.Valid, Verified: &activation.Verified{Record: rec, Digest: activation.Digest(file), KeyID: "made-up-key"}}
}

func at(s string) time.Time {
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return v
}

func fixtureBanner() clientapi.DevLaunch {
	return clientapi.DevLaunch{
		WaiverSHA256: fixtureDigest,
		Words:        fixtureWords,
		NotAfter:     time.Date(2026, 1, 9, 3, 4, 5, 0, time.UTC),
		Epoch:        3,
		Projects:     []string{"alpha", "beta", "gamma"},
	}
}

// startRig is a config with a fake clock at 2026-01-08T00:00:00Z, 27 h 4 min
// 5 s before the fixture's end, and a log.
func startRig(t *testing.T) (*leaddaemon.Config, *leadunit.FakeClock, *logBuffer) {
	t.Helper()
	clock := leadunit.NewFakeClock(at("2026-01-08T00:00:00Z"))
	log := &logBuffer{}
	return &leaddaemon.Config{Clock: clock, Log: log}, clock, log
}

// failingLog takes ok writes and fails the next ones.
type failingLog struct{ ok int }

func (l *failingLog) Write(p []byte) (int, error) {
	if l.ok <= 0 {
		return 0, errors.New("log is gone")
	}
	l.ok--
	return len(p), nil
}

func TestDevLaunchStatus(t *testing.T) {
	t.Run("SetFromWaiver", func(t *testing.T) {
		cfg, clock, log := startRig(t)
		st := fixtureState(t)
		stop, err := devLaunchBegin(cfg, st)
		if err != nil {
			t.Fatal(err)
		}
		defer stop()
		want := fixtureBanner()
		got := cfg.DevLaunch
		if got == nil || got.WaiverSHA256 != want.WaiverSHA256 || got.Words != want.Words || !got.NotAfter.Equal(want.NotAfter) ||
			got.NotAfter.Location() != time.UTC || got.Epoch != want.Epoch || !slices.Equal(got.Projects, want.Projects) {
			t.Fatalf("cfg.DevLaunch is %+v, want %+v", got, want)
		}
		if cfg.Clock != clock {
			t.Error("the setter assigned cfg.Clock")
		}
		if got.WaiverSHA256 != activation.Digest(fixtureBytes(t)) {
			t.Error("the digest is not activation.Digest of the fixture")
		}
		words, err := digestWords(got.WaiverSHA256)
		if err != nil || got.Words != words {
			t.Errorf("the words are %q, the words rule of activation check gives %q (%v)", got.Words, words, err)
		}
		if err := got.Validate(); err != nil {
			t.Errorf("the banner does not validate: %v", err)
		}
		b, err := json.Marshal(clientapi.HelloResult{DevLaunch: got})
		if err != nil {
			t.Fatal(err)
		}
		var back clientapi.HelloResult
		if err := json.Unmarshal(b, &back); err != nil || back.DevLaunch == nil || back.DevLaunch.Words != fixtureWords ||
			!slices.Equal(back.DevLaunch.Projects, want.Projects) {
			t.Errorf("the strict round trip: %+v %v", back.DevLaunch, err)
		}
		if strings.Contains(string(b), "trial") || strings.Contains(string(b), "reason") {
			t.Errorf("the reason is on the wire: %s", b)
		}
		// The banner is its own copy: the state's record is not shared.
		got.Projects[0] = "changed"
		if st.Verified.Record.Scope[0].Project != "alpha" {
			t.Error("the banner shares memory with the record")
		}
		log.waitLines(t, 2)
	})

	t.Run("LogLineEveryTenMinutes", func(t *testing.T) {
		cfg, clock, log := startRig(t)
		stop, err := devLaunchBegin(cfg, fixtureState(t))
		if err != nil {
			t.Fatal(err)
		}
		defer stop()
		lines := log.waitLines(t, 2)
		if lines[0] != fixtureStart || lines[1] != bannerFor("(27 h left)") {
			t.Fatalf("the first lines:\n%q\n%q", lines[0], lines[1])
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := clock.BlockUntil(ctx, 1); err != nil {
			t.Fatal(err)
		}
		clock.Advance(10*time.Minute - time.Second)
		if got := log.get(); len(got) != 2 {
			t.Fatalf("a line was written before the ten minutes: %q", got)
		}
		clock.Advance(time.Second)
		// 27 h 4 min 5 s have become 26 h 54 min 5 s: the hour boundary is crossed.
		// Each banner line is followed by the handover line.
		lines = log.waitLines(t, 4)
		if lines[2] != bannerFor("(26 h left)") {
			t.Errorf("the third line: %q", lines[2])
		}
		if err := clock.BlockUntil(ctx, 1); err != nil {
			t.Fatal(err)
		}
		clock.Advance(10 * time.Minute)
		lines = log.waitLines(t, 6)
		if lines[4] != bannerFor("(26 h left)") {
			t.Errorf("the fifth line: %q", lines[4])
		}
		if err := clock.BlockUntil(ctx, 1); err != nil {
			t.Fatal(err)
		}
		clock.Advance(30 * time.Hour)
		lines = log.waitLines(t, 8)
		if lines[6] != bannerFor("(expired)") {
			t.Errorf("the seventh line: %q", lines[6])
		}
		for i, l := range lines {
			prefix := "<4>ataniqd: "
			if i > 2 && i%2 == 1 {
				prefix = "ataniqd: managed-handover "
			}
			if !strings.HasPrefix(l, prefix) || !strings.HasSuffix(l, "\n") || strings.Count(l, "\n") != 1 {
				t.Errorf("line %d is not one line with its prefix: %q", i, l)
			}
		}
	})

	t.Run("RefusesWithoutValidWaiver", func(t *testing.T) {
		valid := fixtureState(t)
		noScope := fixtureState(t)
		noScope.Verified.Record.Scope = nil
		badDigest := fixtureState(t)
		badDigest.Verified.Digest = "not a digest"
		preset := fixtureBanner()
		preset.Epoch = 7
		end := at("2026-01-09T03:04:05Z")

		cases := []struct {
			name  string
			state activation.State
			now   time.Time
			noLog bool
			set   *clientapi.DevLaunch
			want  string
		}{
			{"off", activation.State{Status: activation.Off}, end.Add(-time.Hour), false, nil, "devlaunch-waiver: off"},
			{"invalid with a reason", activation.State{Status: activation.Invalid, Reason: &activation.Error{Reason: activation.ReasonInvalid, Detail: "signature\nnot valid"}},
				end.Add(-time.Hour), false, nil, `devlaunch-waiver: invalid signature\nnot valid`},
			{"invalid with no reason", activation.State{Status: activation.Invalid}, end.Add(-time.Hour), false, nil, "devlaunch-waiver: invalid no reason given"},
			{"valid with no verified record", activation.State{Status: activation.Valid}, end.Add(-time.Hour), false, nil, "devlaunch-waiver: invalid"},
			{"clock at not_after", valid, end, false, nil, "devlaunch-waiver: expired"},
			{"clock one second after", valid, end.Add(time.Second), false, nil, "devlaunch-waiver: expired"},
			{"nil log", valid, end.Add(-time.Hour), true, nil, "devlaunch-banner: no log"},
			{"banner already set", valid, end.Add(-time.Hour), false, &preset, "devlaunch-banner: the configuration already has a banner"},
			{"no projects", noScope, end.Add(-time.Hour), false, nil, "devlaunch-banner: clientapi: dev_launch.projects"},
			{"digest not a digest", badDigest, end.Add(-time.Hour), false, nil, "devlaunch-banner: the activation digest is not 64 lower hex"},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				clock := leadunit.NewFakeClock(c.now)
				log := &logBuffer{}
				cfg := &leaddaemon.Config{Clock: clock, Log: log, DevLaunch: c.set}
				if c.noLog {
					cfg.Log = nil
				}
				stop, err := devLaunchBegin(cfg, c.state)
				if err == nil {
					stop()
					t.Fatal("no error")
				}
				if stop != nil {
					t.Error("a stop with an error")
				}
				if !strings.Contains(err.Error(), c.want) {
					t.Errorf("the error is %q, want it to hold %q", err, c.want)
				}
				if cfg.DevLaunch != c.set || (c.set != nil && c.set.Epoch != 7) {
					t.Errorf("cfg.DevLaunch changed: %+v", cfg.DevLaunch)
				}
				if cfg.Clock != clock {
					t.Error("cfg.Clock changed")
				}
				if got := log.get(); len(got) != 0 {
					t.Errorf("the log holds %q", got)
				}
				if clock.Sleepers() != 0 || clock.Waiters() != 0 {
					t.Errorf("a goroutine waits: %d sleepers, %d waiters", clock.Sleepers(), clock.Waiters())
				}
			})
		}
		if _, err := devLaunchBegin(nil, valid); err == nil {
			t.Error("a nil config was accepted")
		}
	})

	t.Run("RefusesWhenTheLogFails", func(t *testing.T) {
		// The two lines are the record of the warning: a log that refuses
		// either one refuses the run and leaves cfg as it was.
		for _, c := range []struct {
			name string
			ok   int // lines the log takes before it fails
			want string
		}{
			{"start line", 0, "the log refused the start line"},
			{"banner line", 1, "the log refused the banner line"},
		} {
			t.Run(c.name, func(t *testing.T) {
				clock := leadunit.NewFakeClock(at("2026-01-08T00:00:00Z"))
				cfg := &leaddaemon.Config{Clock: clock, Log: &failingLog{ok: c.ok}}
				stop, err := devLaunchBegin(cfg, fixtureState(t))
				if err == nil {
					stop()
					t.Fatal("no error")
				}
				if stop != nil {
					t.Error("a stop with an error")
				}
				if !strings.Contains(err.Error(), c.want) {
					t.Errorf("the error is %q, want it to hold %q", err, c.want)
				}
				if cfg.DevLaunch != nil {
					t.Errorf("cfg.DevLaunch is set: %+v", cfg.DevLaunch)
				}
				if clock.Sleepers() != 0 || clock.Waiters() != 0 {
					t.Errorf("a goroutine waits: %d sleepers, %d waiters", clock.Sleepers(), clock.Waiters())
				}
			})
		}
	})

	t.Run("StopEndsTheLines", func(t *testing.T) {
		cfg, clock, log := startRig(t)
		stop, err := devLaunchBegin(cfg, fixtureState(t))
		if err != nil {
			t.Fatal(err)
		}
		log.waitLines(t, 2)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := clock.BlockUntil(ctx, 1); err != nil {
			t.Fatal(err)
		}
		stop()
		if clock.Sleepers() != 0 {
			t.Errorf("%d sleepers after stop", clock.Sleepers())
		}
		clock.Advance(time.Hour)
		time.Sleep(20 * time.Millisecond)
		if got := log.get(); len(got) != 2 {
			t.Errorf("a line was written after stop: %q", got)
		}
		returned := make(chan struct{})
		go func() { stop(); close(returned) }()
		select {
		case <-returned:
		case <-time.After(10 * time.Second):
			t.Fatal("the second stop did not return")
		}
	})

	t.Run("MarkInStartLine", func(t *testing.T) {
		cfg, _, log := startRig(t)
		stop, err := devLaunchBegin(cfg, fixtureState(t))
		if err != nil {
			t.Fatal(err)
		}
		defer stop()
		lines := log.waitLines(t, 2)
		if lines[0] != "<4>ataniqd: "+hostlayout.StartLine()+"\n" || !strings.Contains(lines[0], hostlayout.Mark) {
			t.Errorf("the start line is %q", lines[0])
		}
	})
}

// TestDevLaunchLeadHandoverCommand holds the exact bytes of the command, which
// scripts compare, and that it asks nothing of its surroundings.
func TestDevLaunchLeadHandoverCommand(t *testing.T) {
	// The app has no seam that answers: reading a configuration, a waiver, the
	// clock, the user or the environment ends the test.
	var out, stderr strings.Builder
	a := &app{stdout: &out, stderr: &stderr,
		getenv:            func(string) string { panic("read the environment") },
		readManagedConfig: func(string) (managedConfig, error) { panic("read the configuration") },
		loadActivation:    func() activation.State { panic("read the waiver") },
		hashExe:           func(string) (string, error) { panic("read an executable") },
		now:               func() time.Time { panic("read the clock") },
		geteuid:           func() int { panic("asked for the user") },
	}
	if code := a.run([]string{"lead-handover"}); code != leaddaemon.ExitOK || stderr.Len() != 0 {
		t.Fatalf("exit %d, standard error %q", code, stderr.String())
	}
	if want := "lead-handover format=1 auth=3-3\n"; out.String() != want {
		t.Fatalf("printed %q, want %q", out.String(), want)
	}
	for _, args := range [][]string{{"extra"}, {""}, {"--help"}, {"--managed", "/etc/managed.json"}} {
		out.Reset()
		stderr.Reset()
		if code := a.run(append([]string{"lead-handover"}, args...)); code != leaddaemon.ExitUsage || out.Len() != 0 || stderr.String() != usageText() {
			t.Errorf("%q: exit %d, printed %q, standard error %q", args, code, out.String(), stderr.String())
		}
	}
	if !strings.Contains(usageText(), "\n       ataniqd-devlaunch lead-handover\n") {
		t.Error("the usage does not name the command")
	}
}

// TestDevLaunchHandoverLineRepeats holds that the daemon says again and again
// which leads it can take back, beside each repeated banner line, so that a
// journal that was cut still has it.
func TestDevLaunchHandoverLineRepeats(t *testing.T) {
	const line = "ataniqd: managed-handover format=1 auth=3-3\n"
	cfg, clock, log := startRig(t)
	stop, err := devLaunchBegin(cfg, fixtureState(t))
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	// The daemon itself writes the first one, once it is ready.
	if lines := log.waitLines(t, 2); slices.Contains(lines, line) {
		t.Fatalf("the line is there before the daemon is ready: %q", lines)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for n := 1; n <= 3; n++ {
		if err := clock.BlockUntil(ctx, 1); err != nil {
			t.Fatal(err)
		}
		clock.Advance(10 * time.Minute)
		lines := log.waitLines(t, 2+2*n)
		if got := lines[2*n:]; got[0] != bannerFor("(26 h left)") || got[1] != line {
			t.Fatalf("after %d times ten minutes: %q", n, got)
		}
	}
}

// TestDevDeskRecheckPhase holds the desk start's recheck of the waiver's phase:
// the record's own phase check for a start, so that a waiver of phase 1 or 2,
// read again with the digest of the boot, passes and one of any other phase is
// refused.
func TestDevDeskRecheckPhase(t *testing.T) {
	d := newDevRun(t)
	st := devWaiverNow(t)
	d.loadActivation = func() activation.State { return st }
	mc := leaddaemon.ManagedConfig{}
	mc.Config.Log = d.stderr
	stop, code := d.devLaunchManaged(&mc, st)
	if code != -1 {
		t.Fatalf("dev composition refused: %s", d.err.String())
	}
	defer stop()
	scope := st.Verified.Record.Scope[0]
	g := leaddaemon.StartGrant{Project: scope.Project}
	g.Start.Key.Home = scope.Home
	for _, c := range []struct {
		phase int
		ok    bool
	}{{1, true}, {2, true}, {0, false}, {3, false}, {-1, false}} {
		st.Verified.Record.Phase = c.phase
		if err := mc.DeskRecheck(context.Background(), g); (err == nil) != c.ok {
			t.Errorf("phase %d: recheck %v, want passing %v", c.phase, err, c.ok)
		}
	}
}

// TestDevLaunchRefusedStartOtherUser holds that a start by another user than the
// daemon's, root among them, does not even open what an earlier daemon left: the
// handover file, the lock file and their folders. The kernel tells of each open.
func TestDevLaunchRefusedStartOtherUser(t *testing.T) {
	for _, c := range []struct {
		name  string
		euid  int
		other bool
	}{
		{"root", 0, true},
		{"another account", os.Geteuid() + 1, true},
		// The same start by the daemon's user shows that the test sees an open.
		{"the daemon's user", os.Geteuid(), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := newDevRun(t)
			d.geteuid = func() int { return c.euid }
			d.cfg.Home.LogID = "" // refused in any case
			l, err := leadlock.Acquire(leadlock.DaemonPath(d.cfg.StateDir))
			if err != nil {
				t.Fatal(err)
			}
			l.Release()
			if err := os.MkdirAll(d.cfg.RuntimeDir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(d.cfg.RuntimeDir, "lead-handover.v1"), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			folders := []string{filepath.Dir(leadlock.DaemonPath(d.cfg.StateDir)), d.cfg.RuntimeDir}
			state := func() (out []string) {
				for _, folder := range folders {
					err := filepath.WalkDir(folder, func(path string, _ os.DirEntry, err error) error {
						var st unix.Stat_t
						if err == nil {
							err = unix.Lstat(path, &st)
						}
						out = append(out, fmt.Sprint(path, st.Ino, st.Mode, st.Uid, st.Size, st.Mtim, st.Ctim))
						return err
					})
					if err != nil {
						t.Fatal(err)
					}
				}
				return out
			}
			before := state()
			watch, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
			if err != nil {
				t.Fatal(err)
			}
			defer unix.Close(watch)
			for _, folder := range folders {
				if _, err := unix.InotifyAddWatch(watch, folder, unix.IN_ALL_EVENTS); err != nil {
					t.Fatal(err)
				}
			}
			code := d.run([]string{"run", "--managed", "/etc/managed.json"})
			n, err := unix.Read(watch, make([]byte, 64<<10))
			if err != nil && err != unix.EAGAIN {
				t.Fatal(err)
			}
			if code != leaddaemon.ExitConfig || strings.Contains(d.err.String(), "handover") {
				t.Errorf("exit %d, standard error %q", code, d.err.String())
			}
			if touched := n > 0; touched == c.other {
				t.Errorf("a file or folder was opened or changed: %t", touched)
			}
			if kept := slices.Equal(state(), before); kept != c.other {
				t.Errorf("everything is as it was: %t", kept)
			}
		})
	}
}

// TestDevLaunchRefusedStartRemovesHandover holds that every refusal after the
// config was read, and a run that ended in an error, removes the lead handover
// file that an earlier daemon left, and that nothing else does. The one refusal
// that does not is that of another user (TestDevLaunchRefusedStartOtherUser).
func TestDevLaunchRefusedStartRemovesHandover(t *testing.T) {
	const marker = "handover-secret-marker"
	names := []string{"lead-handover.v1", "lead-handover.v1.tmp"}
	failed := func(context.Context, leaddaemon.ManagedConfig) error { return errors.New("the run failed") }
	for _, c := range []struct {
		name   string
		before func(*testing.T, *devRun)
		// ok says that the start is not refused, says is in the output.
		ok   bool
		says string
		kept bool
	}{
		{name: "no launch log", says: "home-log-pending", before: func(_ *testing.T, d *devRun) { d.cfg.Home.LogID = "" }},
		{name: "another instance", says: "instance", before: func(_ *testing.T, d *devRun) {
			d.cfg.Instance.Incarnation = strings.Repeat("0", len(d.cfg.Instance.Incarnation))
		}},
		{name: "sunset", says: "devlaunch-sunset", before: func(_ *testing.T, d *devRun) {
			devManagedSunset = hostlayout.CheckSunset
			d.now = func() time.Time { return hostlayout.Sunset }
		}},
		{name: "host refused", says: "production-host", before: func(*testing.T, *devRun) {
			devManagedHost = func() error { return errors.New("a production marker is present") }
		}},
		{name: "no waiver", says: "devlaunch-waiver: off", before: func(_ *testing.T, d *devRun) {
			d.loadActivation = func() activation.State { return activation.State{Status: activation.Off} }
		}},
		{name: "waiver ended", says: "ataniqd run: ", before: func(t *testing.T, d *devRun) {
			st := fixtureState(t)
			d.loadActivation = func() activation.State { return st }
		}},
		{name: "production key", says: "a key of the run", before: func(_ *testing.T, d *devRun) {
			d.pins(homegate.KeyID(d.cfg.Home.PublicKey))
		}},
		{name: "run failed", says: "the run failed", before: func(_ *testing.T, d *devRun) { d.runManaged = failed }},
		// Another daemon that runs owns the file.
		{name: "lock held", says: "the run failed", kept: true, before: func(t *testing.T, d *devRun) {
			d.runManaged = failed
			l, err := leadlock.Acquire(leadlock.DaemonPath(d.cfg.StateDir))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { l.Release() })
		}},
		// The file of a daemon that ran and stopped is for the next one.
		{name: "stopped", ok: true, kept: true, before: func(_ *testing.T, d *devRun) {
			d.runManaged = func(context.Context, leaddaemon.ManagedConfig) error { return nil }
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			run := func(left bool) (int, string, []string) {
				d := newDevRun(t)
				l, err := leadlock.Acquire(leadlock.DaemonPath(d.cfg.StateDir))
				if err != nil {
					t.Fatal(err)
				}
				l.Release()
				if err := os.MkdirAll(d.cfg.RuntimeDir, 0o700); err != nil {
					t.Fatal(err)
				}
				for _, name := range names {
					if left {
						if err := os.WriteFile(filepath.Join(d.cfg.RuntimeDir, name), []byte(marker), 0o600); err != nil {
							t.Fatal(err)
						}
					}
				}
				c.before(t, d)
				code := d.run([]string{"run", "--managed", "/etc/managed.json"})
				var there []string
				for _, name := range names {
					if _, err := os.Lstat(filepath.Join(d.cfg.RuntimeDir, name)); err == nil {
						there = append(there, name)
					}
				}
				return code, d.out.String() + d.err.String(), there
			}
			code, out, there := run(true)
			if (code == leaddaemon.ExitOK) != c.ok || !strings.Contains(out, c.says) {
				t.Errorf("exit %d, output %q", code, out)
			}
			if want := map[bool][]string{true: names}[c.kept]; !slices.Equal(there, want) {
				t.Errorf("left in the folder: %q, want %q", there, want)
			}
			if strings.Contains(out, marker) || strings.Contains(out, "handover") {
				t.Errorf("the output shows the file: %q", out)
			}
			if without, _, _ := run(false); without != code {
				t.Errorf("exit %d with a file, %d without one", code, without)
			}
		})
	}
}
