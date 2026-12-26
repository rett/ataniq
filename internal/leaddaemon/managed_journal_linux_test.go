package leaddaemon

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ataniq/internal/controljournal"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/homegate"
	"ataniq/internal/instanceid"
	"ataniq/internal/leadlock"
)

func TestManagedJournalRestart(t *testing.T) {
	for _, damage := range []string{"none", "lost file", "lost folder", "lost pin", "lost both", "partial pin", "foreign pin", "torn", "rollback", "swap", "copy", "orphan marker", "marker survives", "marker missing", "used"} {
		t.Run(damage, func(t *testing.T) {
			r := newMRRig(t)
			m := composeDeskFixture(t, newMRRun(t, r))
			dir := m.cfg.ControlDir
			path := filepath.Join(dir, controljournal.FileName)
			pin := filepath.Join(r.state, controlPin)
			marker := filepath.Join(dir, "key-add.used")
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			read := func(path string) []byte {
				t.Helper()
				b, err := os.ReadFile(path)
				must(err)
				return b
			}
			lock, err := leadlock.Acquire(leadlock.DaemonPath(r.state))
			must(err)
			must(lock.Release())
			before := read(path)
			must(m.journal.AppendAdmitted(deskcontrol.AdmittedRecord{
				Principal: r.owner(), Seq: 1, AdmissionID: strings.Repeat("a", 32), CommandID: "brake",
				ConnHash: deskcontrol.HashConn(deskcontrol.ConnID{1}), Target: "alpha", Launch: "one", Op: deskcontrol.OpBrakeStop, PayloadDigest: mrHex("1234"),
			}))
			if damage == "marker survives" || damage == "marker missing" || damage == "used" {
				must(m.journal.Event(controljournal.Record{Kind: controljournal.KindKeyAdd, Reason: "raised", CardID: "cc-add-1", CardDigest: mrHex("1"), NewKeyID: strings.Repeat("a", 16), CredentialSHA256: mrHex("a"), KeySHA256: mrHex("b")}))
			}
			closeSweepStores(t, m)
			switch damage {
			case "lost file", "marker survives":
				must(os.Remove(path))
			case "marker missing":
				must(os.Remove(marker))
			case "lost folder":
				must(os.RemoveAll(dir))
			case "lost pin":
				must(os.Remove(pin))
			case "lost both":
				must(os.RemoveAll(dir))
				must(os.Remove(pin))
			case "partial pin":
				must(os.Truncate(pin, 3))
			case "foreign pin":
				must(os.WriteFile(pin, read(filepath.Join(newMRRig(t).state, controlPin)), 0600))
			case "torn":
				must(os.WriteFile(path, append(read(path), '{'), 0600))
			case "rollback":
				must(os.WriteFile(path, before, 0600))
			case "swap", "copy":
				other := mrTemp(t)
				if damage == "swap" {
					j, err := controljournal.Create(other, controljournal.Options{Now: time.Now, Rand: rand.Reader})
					must(err)
					must(j.Close())
				} else {
					must(os.WriteFile(filepath.Join(other, controljournal.FileName), read(path), 0600))
				}
				must(os.Rename(filepath.Join(other, controljournal.FileName), path))
			case "orphan marker":
				must(os.WriteFile(marker, nil, 0600))
			}
			root, err := instanceid.OpenRoot(r.state, false)
			must(err)
			if err := InitManagedControl(root, r.id.Binding); err == nil {
				t.Fatal("live installation identified as new")
			}
			root.Close()
			saved, prior := os.ReadFile(path)
			used, stoppedErr := VerifyStoppedControl(r.state, uint32(os.Geteuid()), r.id.Binding)
			if damage == "none" || damage == "used" {
				if stoppedErr != nil || used != (damage == "used") {
					t.Fatal("stopped reader", used, stoppedErr)
				}
				if damage == "used" {
					return
				}
			} else if stoppedErr == nil {
				t.Fatal("stopped reader accepted damaged state")
			}
			x := newMRRun(t, r)
			next := tryComposeDeskFixture(t, x)
			if damage == "none" {
				if next.desk == nil {
					t.Fatal(x.log)
				}
				c, ok := next.journal.Lookup(controljournal.Principal(r.owner()), "brake")
				if !ok || c.State != controljournal.StateUncertain {
					t.Fatal(c)
				}
				return
			}
			if next.desk != nil || next.journal != nil || x.desk != nil || next.adminL != nil || x.gate.served != 0 {
				t.Fatal("served damaged state")
			}
			after, err := os.ReadFile(path)
			if !errors.Is(err, os.ErrNotExist) && err != nil || (prior == nil) != (err == nil) || !bytes.Equal(saved, after) {
				t.Fatal("modified journal on refusal")
			}
			if damage == "lost folder" || damage == "lost both" {
				if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("recreated control folder")
				}
			}
			if damage == "marker survives" {
				read(marker)
			}
			if damage == "marker missing" {
				if _, err := os.Lstat(marker); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("recreated marker")
				}
			}
		})
	}
}

func TestManagedRestartBootstrapEvidence(t *testing.T) {
	state := mrTemp(t)
	root, err := instanceid.OpenRoot(state, false)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	old, err := instanceid.InitAt(root, "")
	if err != nil {
		t.Fatal(err)
	}
	lock, err := leadlock.Acquire(leadlock.DaemonPath(state))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	id, err := instanceid.RestoreAt(root)
	if err != nil {
		t.Fatal(err)
	}
	m := &managedDaemon{
		daemon: daemon{Config: Config{StateDir: state, Clock: newMRSleeper(), BootID: func() (string, error) { return mrBoot, nil }}},
		cfg:    ManagedConfig{Instance: id, Rand: rand.Reader, GateDir: filepath.Join(state, SeatGateDirName), ControlDir: filepath.Join(state, "control")},
	}
	if _, _, err := m.openJournal(); err == nil {
		t.Fatal("bootstrapped without explicit evidence")
	}
	if err := InitManagedControl(root, old.Binding); err == nil {
		t.Fatal("accepted prior incarnation")
	}
	for _, name := range []string{RegistryDirName, SeatGateDirName, "control", controlPin, controlSeal} {
		path := filepath.Join(state, name)
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		if err := InitManagedControl(root, id.Binding); err == nil {
			t.Fatal("ignored", path)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if err := InitManagedControl(root, id.Binding); err != nil {
		t.Fatal(err)
	}
	m.cfg.Instance = old
	if _, _, err := m.openJournal(); err == nil {
		t.Fatal("old binding opened restored incarnation")
	}
	m.cfg.Instance = id
	if _, err := VerifyStoppedControl(state, uint32(os.Geteuid()), id.Binding); err == nil {
		t.Fatal("ignored live daemon lock")
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	// A failed launch can have left both a lock and a registry behind.
	if err := os.Mkdir(filepath.Join(state, RegistryDirName), 0700); err != nil {
		t.Fatal(err)
	}
	uid := uint32(os.Geteuid())
	if _, err := VerifyStoppedControl(state, uid, old.Binding); err == nil {
		t.Fatal("wrong binding")
	}
	if _, err := VerifyStoppedControl(state, uid+1, id.Binding); err == nil {
		t.Fatal("wrong owner")
	}
	if used, err := VerifyStoppedControl(state, uid, id.Binding); err != nil || used {
		t.Fatal(used, err)
	}
	j, _, err := m.openJournal()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyStoppedControl(state, uid, id.Binding); err == nil {
		t.Fatal("accepted live pin")
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	if used, err := VerifyStoppedControl(state, uid, id.Binding); err != nil || used {
		t.Fatal(used, err)
	}
}

type restartClock struct {
	*mrSleeper
	now time.Time
}

func (c *restartClock) Now() time.Time { return c.now }

func TestManagedJournalFirstStartClock(t *testing.T) {
	r := newControlRig(t)
	x := newMRRun(t, r)
	clock := &restartClock{x.clock, cgStart.Add(-time.Nanosecond)}
	x.cfg.Clock = clock
	m := tryComposeDeskFixture(t, x)
	if m.journal != nil || m.desk != nil || x.desk != nil || m.adminL != nil || x.gate.served != 0 ||
		!strings.Contains(x.log.String(), "control clock behind sealed history") {
		t.Fatalf("expected first start to refuse the future seal, log:\n%s", x.log)
	}
	if err := m.reg.Close(); err != nil {
		t.Fatal(err)
	}

	// The refusal must leave the original two records ready for a retry.
	clock.now = cgStart
	next := newMRRun(t, r)
	next.cfg.Clock = clock
	m = composeDeskFixture(t, next)
	if m.journal.lines != 3 || !m.journal.NewestAt().Equal(cgStart) {
		t.Fatalf("retry: %d records, newest %v", m.journal.lines, m.journal.NewestAt())
	}
}

func TestManagedJournalRestartSealedHistory(t *testing.T) {
	for _, cause := range []string{"future restriction", "future seat act", "gap", "unmatched unlock", "unclean"} {
		t.Run(cause, func(t *testing.T) {
			r := newMRRig(t)
			clock := &restartClock{newMRSleeper(), time.Now().Add(time.Hour)}
			m := &managedDaemon{
				daemon: daemon{Config: Config{StateDir: r.state, Clock: clock, BootID: func() (string, error) { return mrBoot, nil }}},
				cfg:    ManagedConfig{Instance: r.id, Rand: rand.Reader, GateDir: filepath.Join(r.state, SeatGateDirName), ControlDir: filepath.Join(r.state, "control")},
			}
			j, _, err := m.openJournal()
			if err != nil {
				t.Fatal(err)
			}
			p := r.owner()
			rec := controljournal.Record{Kind: controljournal.KindBrakeOff, Issuer: p.Issuer, ClientID: p.ClientID, DeskSeq: 1, Reason: "seat"}
			switch cause {
			case "gap":
				rec.DeskSeq = 2
			case "unmatched unlock":
				rec.Kind = controljournal.KindUnlocked
			}
			clock.now = clock.now.Add(time.Hour)
			if err := j.Event(rec); err != nil {
				t.Fatal(err)
			}
			if cause == "future seat act" {
				// A seat intent has no desk sequence. Its timestamp still
				// contributes to the journal's wall-clock floor.
				clock.now = clock.now.Add(time.Hour)
				if err := j.Event(controljournal.Record{Kind: controljournal.KindSeatAct,
					Issuer: p.Issuer, ClientID: p.ClientID, Reason: "unlock", SeatKeyID: fixtureDecision.SeatKeyID}); err != nil {
					t.Fatal(err)
				}
			}
			if cause == "unclean" {
				j.Break()
			}
			if err := j.Close(); err != nil {
				t.Fatal(err)
			}
			read := func(path string) []byte {
				t.Helper()
				b, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				return b
			}
			pin := filepath.Join(r.state, controlPin)
			history := filepath.Join(m.cfg.ControlDir, controljournal.FileName)
			seal, data := read(pin), read(history)
			behind := cause == "future restriction" || cause == "future seat act"
			if behind {
				clock.now = clock.now.Add(-time.Nanosecond)
			}
			if next, desk, err := m.openJournal(); err == nil || next != nil || desk != nil {
				t.Fatal("opened invalid history")
			}
			if !bytes.Equal(seal, read(pin)) || !bytes.Equal(data, read(history)) {
				t.Fatal("refusal changed the control pin or history")
			}
			if !behind {
				return
			}
			clock.now = clock.now.Add(time.Nanosecond)
			next, desk, err := m.openJournal()
			if err != nil {
				t.Fatal(err)
			}
			if next.lines != j.lines+1 || !bytes.HasPrefix(read(history), data) {
				t.Fatal("retry did not append exactly one run")
			}
			if s := desk.State(p); !s.BrakeOff || s.BrakeOffBy != "seat" || s.LockGen != 1 {
				t.Fatalf("lost restriction on retry: %+v", s)
			}
			if err := next.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestManagedSpendRecoveryClock(t *testing.T) {
	start := 20 * time.Minute
	clock := spendClock{Boot: "one", Tick: 30 * time.Minute, Start: &start, Bands: []spendBand{{2, time.Second}, {4, 20 * time.Minute}}}
	if err := clock.advance("one", 40*time.Minute); err != nil {
		t.Fatal(err)
	}
	if clock.age(3) != 20*time.Minute {
		t.Fatal("same boot", clock)
	}
	if err := clock.advance("one", 35*time.Minute); err == nil {
		t.Fatal("clock regression")
	}
	if err := clock.advance("two", 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	if clock.age(3) != 25*time.Minute || clock.Tick-*clock.Start != 25*time.Minute {
		t.Fatal("reboot", clock)
	}
	if err := clock.advance("two", 40*time.Minute); err != nil {
		t.Fatal(err)
	}
	if clock.age(3) != time.Hour || len(clock.Bands) != 1 || clock.Start != nil {
		t.Fatal("old spend", clock)
	}
}

func TestManagedSpendRecoveryCleanReopen(t *testing.T) {
	x, m, _ := stopFixture(t, false)
	p := x.r.owner()
	req := deskcontrol.AdmitRequest{CommandID: "first", Ref: m.targetsOf(p)[0], Op: deskcontrol.OpBrakeStop, PayloadDigest: mrHex("ab")}
	if _, err := m.desk.AdmitBrake(p, m.desk.State(p).Conn, req); err != nil {
		t.Fatal(err)
	}
	// Simulate an admission old enough to have cleared per-target spacing.
	// A wall-clock step alone must never be sufficient.
	j := m.journal
	j.mu.Lock()
	for i := range j.clock.Bands {
		j.clock.Bands[i].At -= 2 * time.Minute
	}
	j.mu.Unlock()
	closeSweepStores(t, m)
	for i := range 2 {
		next := newMRRun(t, x.r)
		next.home.rows = []homegate.SnapshotRow{mrRow(t, x.r, "alpha")}
		m = composeDeskFixture(t, next)
		if m.desk == nil {
			t.Fatal(next.log)
		}
		if m.journal.clock.age(j.lines) < 2*time.Minute {
			t.Fatal("restarted spacing")
		}

		x = next
		if i == 0 {
			closeSweepStores(t, m)
		}
	}
	openOpsPeer(t, x, p)
	req.CommandID = "second"
	if _, err := m.desk.AdmitBrake(p, m.desk.State(p).Conn, req); err != nil {
		t.Fatal(err)
	}
}

func TestManagedJournalRestartSealFailure(t *testing.T) {
	r := newMRRig(t)
	m := composeDeskFixture(t, newMRRun(t, r))
	j := m.journal
	j.fault = func(stage string) error {
		if stage == "sync" {
			return os.ErrPermission
		}
		return nil
	}
	if err := j.Close(); !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(r.state, controlPin))
	if err != nil || string(b) != j.value() {
		t.Fatal("published unsynced seal", err)
	}
	closeSweepStores(t, m)
	if next := tryComposeDeskFixture(t, newMRRun(t, r)); next.desk != nil {
		t.Fatal("served failed shutdown")
	}
}

// closeStores is closeStoresSealed for a test that has no use for the seal,
// in the form that t.Cleanup takes.
func (m *managedDaemon) closeStores() { _, _ = m.closeStoresSealed() }

func pinDigest(t *testing.T, r *mrRig) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(r.state, controlPin))
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func TestManagedJournalSealFact(t *testing.T) {
	for _, tc := range []struct {
		name   string
		sealed bool
		err    error // of the close; nil when it reports none
		spoil  func(t *testing.T, r *mrRig, j *managedJournal)
	}{
		{"sealed", true, nil, func(*testing.T, *mrRig, *managedJournal) {}},
		{"broken", false, nil, func(_ *testing.T, _ *mrRig, j *managedJournal) { j.Break() }},
		{"inactive", false, nil, func(t *testing.T, _ *mrRig, j *managedJournal) {
			if err := j.Close(); err != nil {
				t.Fatal(err)
			}
		}},
		{"failed sync", false, os.ErrPermission, func(_ *testing.T, _ *mrRig, j *managedJournal) {
			j.fault = func(stage string) error {
				if stage == "sync" {
					return os.ErrPermission
				}
				return nil
			}
		}},
		{"failed rename", false, os.ErrNotExist, func(t *testing.T, r *mrRig, j *managedJournal) {
			// The last read before the rename comes after the sync of the
			// new seal. Remove the seal there and the rename itself fails.
			synced := false
			j.fault = func(stage string) error {
				switch {
				case stage == "sync":
					synced = true
				case stage == "read" && synced:
					if err := os.Remove(filepath.Join(r.state, controlSeal)); err != nil {
						t.Error(err)
					}
				}
				return nil
			}
		}},
		{"failed release", false, os.ErrClosed, func(t *testing.T, _ *mrRig, j *managedJournal) {
			// The seal is published, but the close still reports an error.
			if err := j.history.Close(); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newMRRig(t)
			m := composeDeskFixture(t, newMRRun(t, r))
			tc.spoil(t, r, m.journal)
			digest, sealed, err := m.journal.closeSealed()
			if !errors.Is(err, tc.err) {
				t.Fatalf("close: %v, want %v", err, tc.err)
			}
			want := ""
			if tc.sealed {
				want = pinDigest(t, r)
			}
			if sealed != tc.sealed || digest != want {
				t.Fatalf("sealed %v with digest %q, want %v with %q", sealed, digest, tc.sealed, want)
			}
		})
	}

	// closeStoresSealed passes the same fact on.
	r := newMRRig(t)
	m := composeDeskFixture(t, newMRRun(t, r))
	if digest, sealed := m.closeStoresSealed(); !sealed || digest != pinDigest(t, r) {
		t.Fatalf("closeStoresSealed: sealed %v with digest %q", sealed, digest)
	}
	if digest, sealed := m.closeStoresSealed(); sealed || digest != "" {
		t.Fatalf("second closeStoresSealed: sealed %v with digest %q", sealed, digest)
	}
	if digest, sealed := new(managedDaemon).closeStoresSealed(); sealed || digest != "" {
		t.Fatalf("no journal: sealed %v with digest %q", sealed, digest)
	}
}

func TestManagedJournalAcceptedSeal(t *testing.T) {
	r := newMRRig(t)
	clock := &restartClock{newMRSleeper(), time.Now().Add(time.Hour)}
	opts := controljournal.Options{Now: clock.Now, Rand: rand.Reader}
	// open also gives the journal of a refused open, which the caller of
	// openManagedJournal never sees.
	open := func(fault func(string) error) (j, tried *managedJournal, err error) {
		j, err = openManagedJournal(r.state, filepath.Join(r.state, "control"), filepath.Join(r.state, SeatGateDirName),
			r.id.Binding, opts, false, mrBoot, func(j *managedJournal) error {
				tried, j.fault = j, fault
				return nil
			})
		return j, tried, err
	}
	refused := func(fault func(string) error) {
		t.Helper()
		j, tried, err := open(fault)
		if err == nil || j != nil || tried == nil {
			t.Fatal("open was not refused after the seal was read", err)
		}
		if tried.acceptedSeal != "" {
			t.Fatalf("refused open kept %q", tried.acceptedSeal)
		}
	}

	// The first open accepts the seal of the initializer.
	given := pinDigest(t, r)
	for range 2 {
		j, _, err := open(nil)
		if err != nil {
			t.Fatal(err)
		}
		if j.acceptedSeal != given {
			t.Fatalf("accepted %q, the close gave %q", j.acceptedSeal, given)
		}
		if pinDigest(t, r) == given {
			t.Fatal("the open left the old seal in place")
		}
		digest, sealed, err := j.closeSealed()
		if err != nil || !sealed || digest == given {
			t.Fatal(digest, sealed, err)
		}
		given = digest
	}

	// Refused before the seal is accepted: a retry still accepts it.
	clock.now = clock.now.Add(-time.Nanosecond)
	refused(nil)
	clock.now = clock.now.Add(time.Nanosecond)
	j, _, err := open(nil)
	if err != nil {
		t.Fatal(err)
	}
	if j.acceptedSeal != given {
		t.Fatalf("retry accepted %q, the close gave %q", j.acceptedSeal, given)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}

	// Refused after it: the new run is added, but its pin is not written.
	wrote := false
	refused(func(stage string) error {
		if stage == "write" {
			wrote = true
			return os.ErrPermission
		}
		return nil
	})
	if !wrote {
		t.Fatal("refused before the new run")
	}
}
