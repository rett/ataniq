package assert

import (
	"errors"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/leadsandbox/profile"
)

var (
	t0     = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	digest = strings.Repeat("ab", 32)
)

func goodRecord() *QualificationRecord {
	return &QualificationRecord{
		Runtime: profile.Claude, Version: "2.1.0", ProfileDigest: digest,
		Recorded: t0.Add(-24 * time.Hour), Harness: "h-1",
	}
}

func TestCurrent(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(r *QualificationRecord) *QualificationRecord
		now    time.Time
		state  RecordState
		reason string
	}{
		{"current", func(r *QualificationRecord) *QualificationRecord { return r }, t0, RecordCurrent, ""},
		{"current with a future expiry", func(r *QualificationRecord) *QualificationRecord {
			r.Expires = t0.Add(time.Hour)
			return r
		}, t0, RecordCurrent, ""},
		{"missing", func(r *QualificationRecord) *QualificationRecord { return nil }, t0, RecordMissing, "no qualification record"},
		{"other runtime", func(r *QualificationRecord) *QualificationRecord { r.Runtime = profile.Codex; return r }, t0, RecordStale, "runtime codex"},
		{"changed provider version", func(r *QualificationRecord) *QualificationRecord { r.Version = "2.0.9"; return r }, t0, RecordStale, "version 2.0.9"},
		{"other digest", func(r *QualificationRecord) *QualificationRecord {
			r.ProfileDigest = strings.Repeat("cd", 32)
			return r
		}, t0, RecordStale, "another profile digest (cdcdcdcdcdcd)"},
		{"expired", func(r *QualificationRecord) *QualificationRecord { r.Expires = t0.Add(-time.Second); return r }, t0, RecordStale, "expired at 2026-03-01T11:59:59Z"},
		{"expires exactly now", func(r *QualificationRecord) *QualificationRecord { r.Expires = t0; return r }, t0, RecordStale, "expired"},
		{"dated after now", func(r *QualificationRecord) *QualificationRecord { r.Recorded = t0.Add(time.Minute); return r }, t0, RecordStale, "dated after now"},
		{"no recording time", func(r *QualificationRecord) *QualificationRecord { r.Recorded = time.Time{}; return r }, t0, RecordStale, "no recording time"},
		{"no harness", func(r *QualificationRecord) *QualificationRecord { r.Harness = ""; return r }, t0, RecordStale, "harness version"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state, reason := Current(tc.mutate(goodRecord()), profile.Claude, "2.1.0", digest, tc.now)
			if state != tc.state {
				t.Fatalf("state %s (%s), want %s", state, reason, tc.state)
			}
			if tc.reason == "" && reason != "" || !strings.Contains(reason, tc.reason) {
				t.Errorf("reason %q, want it to contain %q", reason, tc.reason)
			}
			wantConsole := ConsoleUnsupported
			if tc.state == RecordCurrent {
				wantConsole = ""
			}
			if state.Console() != wantConsole {
				t.Errorf("Console() = %q, want %q", state.Console(), wantConsole)
			}
		})
	}
	// Nothing to compare with is never current.
	if st, _ := Current(goodRecord(), profile.Claude, "", digest, t0); st != RecordStale {
		t.Errorf("empty version: %s", st)
	}
	if st, _ := Current(goodRecord(), profile.Claude, "2.1.0", "", t0); st != RecordStale {
		t.Errorf("empty digest: %s", st)
	}
	// A record with an empty version or digest matches an empty request on
	// every field, and still is not current: nothing was compared.
	empty := goodRecord()
	empty.Version = ""
	if st, why := Current(empty, profile.Claude, "", digest, t0); st != RecordStale || !strings.Contains(why, "no version or profile digest") {
		t.Errorf("empty version on both sides: %s %q", st, why)
	}
	empty = goodRecord()
	empty.ProfileDigest = ""
	if st, why := Current(empty, profile.Claude, "2.1.0", "", t0); st != RecordStale || !strings.Contains(why, "no version or profile digest") {
		t.Errorf("empty digest on both sides: %s %q", st, why)
	}
}

type fakeRecords struct {
	rec *QualificationRecord
	err error
}

func (f fakeRecords) Lookup(profile.Runtime, string, string) (*QualificationRecord, error) {
	return f.rec, f.err
}

func TestCheckQualification(t *testing.T) {
	for _, tc := range []struct {
		name   string
		store  QualificationRecords
		status Status
		detail string
	}{
		{"current", fakeRecords{rec: goodRecord()}, StatusOK, "a current record exists"},
		{"missing", fakeRecords{}, StatusFailed, "unsupported: missing"},
		{"stale", fakeRecords{rec: func() *QualificationRecord { r := goodRecord(); r.Version = "1"; return r }()}, StatusFailed, "unsupported: stale"},
		{"lookup fails", fakeRecords{err: errors.New("store gone")}, StatusNotChecked, "store gone"},
		{"no store", nil, StatusNotChecked, "no qualification record store"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := CheckQualification(tc.store, profile.Claude, "2.1.0", digest, t0)
			if r.Number != 10 || r.ID != IDQualificationRecord || r.Status != tc.status || !strings.Contains(r.Detail, tc.detail) {
				t.Errorf("%+v", r)
			}
		})
	}
}

// TestCheckQualificationChangedAttestation: the store may return the closest
// record it has, so the check must refuse a record whose attested tuple (the
// runtime, the pinned version and the profile digest) differs from the start's
// in any field, however small the difference, and one that no longer counts.
// Each case changes one field of an otherwise current record.
func TestCheckQualificationChangedAttestation(t *testing.T) {
	flip := func(d string) string { // the last digit, past the clipped prefix
		b := []byte(d)
		if b[len(b)-1] == 'a' {
			b[len(b)-1] = 'b'
		} else {
			b[len(b)-1] = 'a'
		}
		return string(b)
	}
	for _, tc := range []struct {
		name   string
		mutate func(r *QualificationRecord)
		detail string
	}{
		{"other runtime", func(r *QualificationRecord) { r.Runtime = profile.Codex }, "runtime codex"},
		{"no runtime", func(r *QualificationRecord) { r.Runtime = "" }, "runtime"},
		{"other version", func(r *QualificationRecord) { r.Version = "2.1.1" }, "version 2.1.1"},
		{"older version", func(r *QualificationRecord) { r.Version = "2.0.9" }, "version 2.0.9"},
		{"version with a suffix", func(r *QualificationRecord) { r.Version = "2.1.0-rc1" }, "version 2.1.0-rc1"},
		{"version with a space", func(r *QualificationRecord) { r.Version = "2.1.0 " }, "version"},
		{"no version", func(r *QualificationRecord) { r.Version = "" }, "version"},
		{"digest changed in its first digit", func(r *QualificationRecord) {
			r.ProfileDigest = "cd" + r.ProfileDigest[2:]
		}, "another profile digest"},
		{"digest changed past the clipped prefix", func(r *QualificationRecord) {
			r.ProfileDigest = flip(r.ProfileDigest)
		}, "another profile digest"},
		{"digest in upper case", func(r *QualificationRecord) {
			r.ProfileDigest = strings.ToUpper(strings.Repeat("ab", 32))
		}, "another profile digest"},
		{"digest truncated to its clipped prefix", func(r *QualificationRecord) {
			r.ProfileDigest = r.ProfileDigest[:12]
		}, "another profile digest"},
		{"digest with a suffix", func(r *QualificationRecord) {
			r.ProfileDigest += "0"
		}, "another profile digest"},
		{"no digest", func(r *QualificationRecord) { r.ProfileDigest = "" }, "another profile digest"},
		{"runtime and version and digest all changed", func(r *QualificationRecord) {
			r.Runtime, r.Version, r.ProfileDigest = profile.Codex, "9.9.9", flip(r.ProfileDigest)
		}, "runtime codex"},
		{"expired", func(r *QualificationRecord) { r.Expires = t0 }, "expired"},
		{"dated after now", func(r *QualificationRecord) { r.Recorded = t0.Add(time.Second) }, "dated after now"},
		{"no recording time", func(r *QualificationRecord) { r.Recorded = time.Time{} }, "no recording time"},
		{"no harness", func(r *QualificationRecord) { r.Harness = "" }, "harness version"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := goodRecord()
			tc.mutate(rec)
			r := CheckQualification(fakeRecords{rec: rec}, profile.Claude, "2.1.0", digest, t0)
			if r.Number != 10 || r.ID != IDQualificationRecord || r.Status != StatusFailed ||
				!strings.Contains(r.Detail, "unsupported: stale") || !strings.Contains(r.Detail, tc.detail) {
				t.Errorf("a changed record was not refused as stale: %+v", r)
			}
		})
	}
	// The same record is current for the tuple it was made for, so each
	// refusal above is the change and nothing else.
	if r := CheckQualification(fakeRecords{rec: goodRecord()}, profile.Claude, "2.1.0", digest, t0); r.Status != StatusOK {
		t.Errorf("the unchanged record: %+v", r)
	}
	// The start's side can change as well: a record for the old tuple is
	// refused when the start's runtime, version or digest moves.
	for _, tc := range []struct {
		name    string
		runtime profile.Runtime
		version string
		digest  string
	}{
		{"start runtime", profile.Codex, "2.1.0", digest},
		{"start version", profile.Claude, "2.1.1", digest},
		{"start digest", profile.Claude, "2.1.0", flip(digest)},
		{"start has no version", profile.Claude, "", digest},
		{"start has no digest", profile.Claude, "2.1.0", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := CheckQualification(fakeRecords{rec: goodRecord()}, tc.runtime, tc.version, tc.digest, t0)
			if r.Status != StatusFailed || !strings.Contains(r.Detail, "unsupported: stale") {
				t.Errorf("the old record was accepted for a changed start: %+v", r)
			}
		})
	}
}

type fakeLock struct {
	held bool
	err  error
}

func (f fakeLock) Held(string) (bool, error) { return f.held, f.err }

type fakeLinger struct {
	on  bool
	err error
}

func (f fakeLinger) Enabled(string) (bool, error) { return f.on, f.err }

func TestCheckRoleLockAndLingering(t *testing.T) {
	for _, tc := range []struct {
		name   string
		lock   RoleLock
		ling   Lingering
		status Status
		detail string
	}{
		{"both", fakeLock{held: true}, fakeLinger{on: true}, StatusOK, "is held and lingering is on"},
		{"lock not held", fakeLock{}, fakeLinger{on: true}, StatusFailed, "does not hold the lock"},
		{"lingering off", fakeLock{held: true}, fakeLinger{}, StatusFailed, "lingering is off"},
		{"both wrong", fakeLock{}, fakeLinger{}, StatusFailed, "lingering is off"},
		{"lock error", fakeLock{err: errors.New("fd gone")}, fakeLinger{on: true}, StatusNotChecked, "fd gone"},
		{"lingering error", fakeLock{held: true}, fakeLinger{err: errors.New("no loginctl")}, StatusNotChecked, "no loginctl"},
		{"failed beats an error", fakeLock{}, fakeLinger{err: errors.New("no loginctl")}, StatusFailed, "does not hold"},
		{"no lock", nil, fakeLinger{on: true}, StatusNotChecked, "no role lock"},
		{"no lingering", fakeLock{held: true}, nil, StatusNotChecked, "no lingering"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := CheckRoleLockAndLingering(tc.lock, tc.ling, "arc-lead", "someone")
			if r.Number != 9 || r.ID != IDRoleLockLingering || r.Status != tc.status || !strings.Contains(r.Detail, tc.detail) {
				t.Errorf("%+v", r)
			}
		})
	}
}

func TestCheckHolderBinds(t *testing.T) {
	binds := []profile.Bind{
		{Kind: profile.KindTmpfs, Inside: "/"},
		{Kind: profile.KindRoBind, Inside: "/usr", Source: "/usr"},
		{Kind: profile.KindRwBind, Inside: "/home/lead", Source: "/srv/state/leads/a/home"},
	}
	holder := []string{"/run/example/holder.sock", "/var/lib/example/holder"}
	r := CheckHolderBinds(binds, holder)
	if r.Status != StatusOK || r.ID != IDHolderHidden+OutsideSuffix || r.Number != 1 {
		t.Errorf("%+v", r)
	}
	for _, src := range []string{"/var/lib/example/holder", "/var/lib/example/holder/db", "/var/lib/example", "/run/example/holder.sock"} {
		bad := append(append([]profile.Bind(nil), binds...), profile.Bind{Kind: profile.KindRoBind, Inside: "/leak", Source: src})
		r := CheckHolderBinds(bad, holder)
		if r.Status != StatusFailed || !strings.Contains(r.Detail, `"/leak"`) {
			t.Errorf("source %s: %+v", src, r)
		}
	}
	if r := CheckHolderBinds(binds, nil); r.Status != StatusNotChecked {
		t.Errorf("no holder paths: %+v", r)
	}
	rel := append(append([]profile.Bind(nil), binds...), profile.Bind{Kind: profile.KindRoBind, Inside: "/x", Source: "relative"})
	if r := CheckHolderBinds(rel, holder); r.Status != StatusFailed {
		t.Errorf("relative source: %+v", r)
	}
}

func TestCheckTIOCSTIOutside(t *testing.T) {
	s := testSpec(profile.Claude)
	for _, tc := range []struct {
		name    string
		sysctl  string
		readErr error
		filter  bool
		status  Status
	}{
		{"zero", "0\n", nil, false, StatusOK},
		{"one, no filter", "1\n", nil, false, StatusFailed},
		{"one, filter named", "1\n", nil, true, StatusOK},
		{"unreadable, no filter", "", syscall.EACCES, false, StatusNotChecked},
		{"unreadable, filter named", "", syscall.EACCES, true, StatusOK},
		{"absent, no filter", "ABSENT", nil, false, StatusFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := goodSystem(s)
			switch {
			case tc.sysctl == "ABSENT":
				delete(f.nodes, tiocstiSysctl)
			case tc.readErr != nil:
				f.readErr[tiocstiSysctl] = tc.readErr
			default:
				f.setFile(tiocstiSysctl, tc.sysctl)
			}
			r := CheckTIOCSTIOutside(f, tc.filter)
			if r.Status != tc.status || r.Number != 5 || r.ID != IDTIOCSTIBlocked+OutsideSuffix {
				t.Errorf("%+v", r)
			}
		})
	}
	if r := CheckTIOCSTIOutside(nil, false); r.Status != StatusNotChecked {
		t.Errorf("nil system: %+v", r)
	}
}

func TestCheckStartWalk(t *testing.T) {
	first := "/srv/state/leads/arc-lead/home/.claude/skills"
	for _, tc := range []struct {
		name   string
		walk   StartWalk
		status Status
		detail string
	}{
		{"made, the previous stopped, nothing found", StartWalk{Made: true, PreviousStopped: true}, StatusOK,
			"with the previous instance proven stopped, the walk found no symbolic link or wrong type at a bind destination inside a lead-writable folder"},
		{"ok with the holder's words", StartWalk{Made: true, PreviousStopped: true, Detail: "the unit is gone and its control group is empty"}, StatusOK,
			"lead-writable folder: the unit is gone and its control group is empty"},
		{"the zero value", StartWalk{}, StatusNotChecked, "was not made"},
		{"not made, with the reason", StartWalk{Detail: "the inputs were refused"}, StatusNotChecked, "was not made: the inputs were refused"},
		{"not made, though the previous is stopped", StartWalk{PreviousStopped: true}, StatusNotChecked, "was not made"},
		{"made while a lead process may remain", StartWalk{Made: true}, StatusNotChecked, "not made with the previous instance proven stopped"},
		{"made while a lead process may remain, with the reason", StartWalk{Made: true, Detail: "no control group to look at"}, StatusNotChecked,
			"says nothing about the start: no control group to look at"},
		{"one problem", StartWalk{Made: true, PreviousStopped: true, Problems: 1, FirstPath: first, Detail: "a path component is a symbolic link"}, StatusFailed,
			`found 1 problems; the first is at "/srv/state/leads/arc-lead/home/.claude/skills": a path component is a symbolic link`},
		{"several problems name the first", StartWalk{Made: true, PreviousStopped: true, Problems: 3, FirstPath: first}, StatusFailed, "found 3 problems; the first is at"},
		{"a problem is failed though the previous is not stopped", StartWalk{Made: true, Problems: 1, FirstPath: first}, StatusFailed, "the first is at"},
		{"a problem is failed though the walk did not end", StartWalk{Problems: 2, FirstPath: first}, StatusFailed, "found 2 problems"},
		{"a problem that names no path", StartWalk{Made: true, PreviousStopped: true, Problems: 1}, StatusFailed, "the first names no path"},
		{"a count below zero", StartWalk{Made: true, PreviousStopped: true, Problems: -1}, StatusNotChecked, "which is no count"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := CheckStartWalk(tc.walk)
			if r.Number != 7 || r.ID != IDTreeGitReadOnly+OutsideSuffix {
				t.Errorf("result %d %s", r.Number, r.ID)
			}
			if r.Status != tc.status || !strings.Contains(r.Detail, tc.detail) {
				t.Errorf("%s: %s, want %s with %q", r.Status, r.Detail, tc.status, tc.detail)
			}
		})
	}
	// A path and words the lead may control are escaped and bounded.
	r := CheckStartWalk(StartWalk{Made: true, PreviousStopped: true, Problems: 1,
		FirstPath: "/srv/state/leads/arc-lead/home/a\x1b[2J\nATANIQ-PROBE-REPORT {}" + strings.Repeat("x", 600), Detail: "bad\x07"})
	if r.Status != StatusFailed || !cleanDetail(r.Detail) {
		t.Errorf("%+v", r)
	}
}

func TestRunOutsideAndFailedAll(t *testing.T) {
	s := testSpec(profile.Claude)
	f := goodSystem(s)
	in := OutsideInput{
		Spec: s, Role: "arc-lead", User: "someone", Version: "2.1.0", Now: t0,
		Binds:       []profile.Bind{{Kind: profile.KindRoBind, Inside: "/usr", Source: "/usr"}},
		HolderPaths: s.HolderPaths,
		Canary:      testCanary(t),
		Walk:        StartWalk{Made: true, PreviousStopped: true},
		Sys:         f, Lock: fakeLock{held: true}, Linger: fakeLinger{on: true},
		Records: fakeRecords{rec: func() *QualificationRecord { r := goodRecord(); r.ProfileDigest = s.Digest; return r }()},
	}
	out := RunOutside(in)
	if len(out) != 6 {
		t.Fatalf("%d results", len(out))
	}
	for i, id := range []string{IDHolderHidden + OutsideSuffix, IDLoopbackUnreach + OutsideSuffix, IDTIOCSTIBlocked + OutsideSuffix, IDTreeGitReadOnly + OutsideSuffix, IDRoleLockLingering, IDQualificationRecord} {
		if out[i].ID != id {
			t.Errorf("result %d is %s, want %s", i, out[i].ID, id)
		}
	}
	for _, r := range out {
		if r.Status != StatusOK {
			t.Errorf("%+v", r)
		}
	}
	rep := RunInside(s, f).With(out...)
	if FailedAll(rep, s) {
		t.Fatalf("FailedAll: %v", Problems(rep, s, RequireAll))
	}
	// The whole report survives the line format.
	back, err := ParseLine(EncodeLine(rep))
	if err != nil {
		t.Fatalf("ParseLine: %v", err)
	}
	if FailedAll(back, s) {
		t.Error("FailedAll after a round trip")
	}
	// A start walk that was not given makes the whole fail too, and so does
	// one that found a problem or was made with a lead process still about.
	for name, w := range map[string]StartWalk{
		"no walk":                   {},
		"a problem":                 {Made: true, PreviousStopped: true, Problems: 1, FirstPath: "/srv/state/leads/arc-lead/home/.claude/skills"},
		"the previous not stopped":  {Made: true},
		"a walk that was not ended": {PreviousStopped: true},
	} {
		with := in
		with.Walk = w
		with.Canary = testCanary(t)
		rep := RunInside(s, f).With(RunOutside(with)...)
		if !FailedAll(rep, s) {
			t.Errorf("%s: the start was allowed", name)
		}
	}
	// A stale record makes the whole fail although every inside check passed.
	in.Records = fakeRecords{}
	rep = RunInside(s, f).With(RunOutside(in)...)
	if Failed(rep, s) != true {
		t.Log("inside part alone:", Problems(rep, s, RequireInside))
	}
	if !FailedAll(rep, s) {
		t.Error("a missing record did not fail the start")
	}
	var found bool
	for _, p := range Problems(rep, s, RequireAll) {
		found = found || strings.Contains(p, "unsupported")
	}
	if !found {
		t.Errorf("problems do not say unsupported: %v", Problems(rep, s, RequireAll))
	}
}

func TestStopRuleData(t *testing.T) {
	if StopSignalTerm != "SIGTERM" || StopSignalKill != "SIGKILL" || StopStateUnknown != "unknown" {
		t.Error("stop rule names")
	}
	if StopTermWait != 2*time.Second || StopKillWait != 2*time.Second {
		t.Error("stop rule times")
	}
}

// HolderPaths of the input default to the spec's: leaving them out must not
// turn the outside half of assertion 1 into not-checked, or hide a leak.
func TestRunOutsideDefaultsHolderPaths(t *testing.T) {
	s := testSpec(profile.Claude)
	in := OutsideInput{
		Spec: s, Role: "arc-lead", User: "someone", Version: "2.1.0", Now: t0,
		Binds: []profile.Bind{{Kind: profile.KindRoBind, Inside: "/leak", Source: s.HolderPaths[2]}},
		Sys:   goodSystem(s), Lock: fakeLock{held: true}, Linger: fakeLinger{on: true},
	}
	in.Canary = testCanary(t)
	out := RunOutside(in)
	if out[0].ID != IDHolderHidden+OutsideSuffix || out[0].Status != StatusFailed {
		t.Errorf("a bind of a holder path with no HolderPaths given: %+v", out[0])
	}
	in.Binds = nil
	if out := RunOutside(in); out[0].Status != StatusOK {
		t.Errorf("no binds: %+v", out[0])
	}
}

// An outside half is never excused by the spec's optional list: the list may
// name assertion 4 only, and a not-checked outside result of 1 or 5 still
// fails the start (the spec that lists 1 is refused as a whole).
func TestOptionalNeverExcusesAnOutsideHalf(t *testing.T) {
	s := testSpec(profile.Claude)
	rep := insideReport(s).With(
		CheckHolderBinds(nil, nil), // not-checked: no holder path
		CheckCanary(nil),
		CheckTIOCSTIOutside(nil, false),
		CheckStartWalk(StartWalk{}),
		Result{9, IDRoleLockLingering, StatusOK, ""}, Result{10, IDQualificationRecord, StatusOK, ""},
	)
	for _, optional := range [][]int{nil, {4}, {1}, {1, 5}, {7}} {
		s.Optional = optional
		if !FailedAll(rep, s) {
			t.Errorf("optional %v: a not-checked outside half passed: %v", optional, Problems(rep, s, RequireAll))
		}
	}
}

// countingLock and countingLinger count the questions they are asked.
type countingLock struct{ n *int }

func (c countingLock) Held(string) (bool, error) { *c.n++; return true, nil }

type countingLinger struct{ n *int }

func (c countingLinger) Enabled(string) (bool, error) { *c.n++; return true, nil }

// orderSys, orderLock and orderLinger log the order of the questions.
type orderSys struct {
	System
	log *[]string
}

func (o orderSys) ReadFile(p string, limit int) ([]byte, error) {
	*o.log = append(*o.log, "sysctl")
	return o.System.ReadFile(p, limit)
}

type orderLock struct{ log *[]string }

func (o orderLock) Held(string) (bool, error) { *o.log = append(*o.log, "lock"); return true, nil }

type orderLinger struct{ log *[]string }

func (o orderLinger) Enabled(string) (bool, error) {
	*o.log = append(*o.log, "linger")
	return true, nil
}

func TestCheckManagedUnit(t *testing.T) {
	const unit, slice = "ataniq-m2-0123456789abcdef0123456789abcdef-holder.service", "ataniq-sample.slice"
	good := ManagedUnit{OwnCgroup: "/system.slice/" + slice + "/" + unit, HolderUnit: unit, Slice: slice, WorkspaceLockHeld: true}

	t.Run("OwnUnitOK", func(t *testing.T) {
		r := CheckManagedUnit(good)
		if r.Status != StatusOK || r.Number != 9 || r.ID != IDRoleLockLingering || r.Detail != "managed: launcher exclusivity and workspace lock; lingering not applicable" {
			t.Errorf("result %+v", r)
		}
	})
	t.Run("OtherUnitFailed", func(t *testing.T) {
		for _, leaf := range []string{"ataniq-m2-ffffffffffffffffffffffffffffffff-holder.service", "ataniq-m2-0123456789abcdef0123456789abcdef-workload.service"} {
			m := good
			m.OwnCgroup = "/system.slice/" + slice + "/" + leaf
			if r := CheckManagedUnit(m); r.Status != StatusFailed {
				t.Errorf("%s: %+v", leaf, r)
			}
		}
	})
	t.Run("OutsideSliceFailed", func(t *testing.T) {
		for _, cg := range []string{"/system.slice/ataniq-other.slice/" + unit, "/" + unit + "/x", "/" + "other/" + unit} {
			m := good
			m.OwnCgroup = cg
			if r := CheckManagedUnit(m); r.Status != StatusFailed {
				t.Errorf("%s: %+v", cg, r)
			}
		}
		m := good
		m.OwnCgroup = "/" + unit
		if r := CheckManagedUnit(m); r.Status == StatusOK {
			t.Errorf("a unit at the root: %+v", r)
		}
	})
	t.Run("ScratchInputWithManagedMemberRefused", func(t *testing.T) {
		s := testSpec(profile.Runtimes()[0])
		var locks, lingers int
		in := OutsideInput{Spec: s, HolderPaths: s.HolderPaths, Sys: goodSystem(s), Managed: &good,
			Lock: countingLock{&locks}, Linger: countingLinger{&lingers}}
		out := RunOutside(in)
		if len(out) != 6 || out[4].Number != 9 || out[4].Status != StatusFailed || locks+lingers != 0 {
			t.Fatalf("mixed input: %+v, asked %d and %d", out[4], locks, lingers)
		}
		in.Lock, in.Linger = nil, nil
		out = RunOutside(in)
		if out[4] != CheckManagedUnit(good) || locks+lingers != 0 {
			t.Errorf("managed alone: %+v, asked %d and %d", out[4], locks, lingers)
		}
		in.Managed = nil
		in.Lock, in.Linger = countingLock{&locks}, countingLinger{&lingers}
		if out = RunOutside(in); out[4].Status != StatusOK || locks != 1 || lingers != 1 {
			t.Errorf("scratch input: %+v, asked %d and %d", out[4], locks, lingers)
		}
	})
	t.Run("ScratchCallOrderUnchanged", func(t *testing.T) {
		// Without the managed member RunOutside asks its checks in the order
		// of its results, as before the managed form: assertion 5's sysctl
		// before assertion 9's lock and lingering.
		s := testSpec(profile.Runtimes()[0])
		var log []string
		RunOutside(OutsideInput{Spec: s, HolderPaths: s.HolderPaths, Sys: orderSys{goodSystem(s), &log},
			Lock: orderLock{&log}, Linger: orderLinger{&log}})
		if i, j := slices.Index(log, "sysctl"), slices.Index(log, "lock"); i < 0 || j < 0 || j < i || !slices.Contains(log, "linger") {
			t.Errorf("questions asked in the order %v", log)
		}
	})
	t.Run("LockNotHeldFailed", func(t *testing.T) {
		m := good
		m.WorkspaceLockHeld = false
		if r := CheckManagedUnit(m); r.Status != StatusFailed {
			t.Errorf("lock not held: %+v", r)
		}
		for name, mod := range map[string]func(*ManagedUnit){
			"no unit":  func(m *ManagedUnit) { m.HolderUnit = "" },
			"no slice": func(m *ManagedUnit) { m.Slice = "" },
			"relative": func(m *ManagedUnit) { m.OwnCgroup = "system.slice/" + slice + "/" + unit },
			"unclean":  func(m *ManagedUnit) { m.OwnCgroup = "/system.slice//" + slice + "/" + unit },
		} {
			m := good
			mod(&m)
			if r := CheckManagedUnit(m); r.Status != StatusNotChecked {
				t.Errorf("%s: %+v", name, r)
			}
		}
	})
}
