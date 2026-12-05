package leadregistry

import (
	"bytes"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/leadrole"
	"ataniq/internal/unitid"
)

func init() {
	v3("CheckpointFromOlderDefinitions", func(t *testing.T) {
		g := newV3Rig(t)
		alpha, beta := lead(t, "alpha"), lead(t, "beta")
		a := g.assignment("alpha", 7, 2)
		if _, err := g.r.DefineBound(alpha, ManagerAtaniq, goodProfile(), a); err != nil {
			t.Fatal(err)
		}
		// Older journals admitted a lower checkpoint for a different role.
		g.define(beta)
		g.reopen()
		gamma := lead(t, "gamma")
		b := g.assignment("gamma", 6, 1)
		row := func(a Assignment) assignment.Row {
			return assignment.Row{Head: a.Head, PublicDigest: a.PublicDigest, Holder: assignment.Binding{
				Kind: "managed", Authority: g.id.Authority, Store: launchrec.DaemonStore, Incarnation: g.id.Incarnation,
				Conversation: "managed/" + a.Head.Key.Project, ID: a.Head.BindingID}}
		}
		rows := map[assignment.Key]assignment.Row{b.Head.Key: row(b)}
		checkpoint, err := g.r.SnapshotCheckpoint(6, b.Ledger.Digest, rows)
		if err != nil {
			t.Fatal(err)
		}
		b.Ledger = checkpoint
		if _, err := g.r.DefineBound(gamma, ManagerAtaniq, goodProfile(), b); !errors.Is(err, ErrStaleRevision) {
			t.Fatalf("first define at 6 below replayed 7: %v", err)
		}
		if _, err := g.r.SnapshotCheckpoint(7, a.Ledger.Digest, rows); !errors.Is(err, ErrStaleRevision) {
			t.Fatalf("older definition missing from the same checkpoint: %v", err)
		}
		rows[a.Head.Key] = row(a)
		b.Ledger, err = g.r.SnapshotCheckpoint(7, a.Ledger.Digest, rows)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := g.r.DefineBound(gamma, ManagerAtaniq, goodProfile(), b); err != nil {
			t.Fatal(err)
		}
	})

	v3("CatchUpOneNeverSent", func(t *testing.T) {
		g := newV3Rig(t)
		a, b := lead(t, "alpha"), lead(t, "beta")
		g.define(a)
		g.define(b)
		// The registry holds three bindings: R = 3.
		g.outcome(a, g.launch(a), OutcomeFailed, "")
		g.outcome(b, g.launch(b), OutcomeLaunched, "")
		in2 := g.launch(a, func(r *launchrec.Record) { r.Sequence = 3 })
		g.outcome(a, in2, OutcomeLaunched, "")
		if head, _ := g.r.LaunchHead(); head != 3 {
			t.Fatalf("launch head %d, want 3", head)
		}

		// The home's R+1 came back after the daemon lost its reply: the
		// registry records the binding and that nothing was sent.
		stale := g.next(b, func(r *launchrec.Record) { r.Sequence = 3 })
		g.refusedBoth("a sequence that is not above R", b, stale)
		in := g.launch(b)
		if head, _ := g.r.LaunchHead(); head != 4 {
			t.Fatalf("launch head %d, want 4", head)
		}
		e := g.outcome(b, in, OutcomeAbandoned, OutcomeReasonNeverSent)
		if e.Intent.Outcome != OutcomeAbandoned || e.Intent.OutcomeReason != OutcomeReasonNeverSent {
			t.Fatalf("intent %+v", e.Intent)
		}
		// Nothing was requested of the launcher, so both entries of the launch
		// are still bound and nothing is open; a reopen gives the same.
		dispatchless := func() {
			t.Helper()
			g.wantStage(b, in, unitid.Holder, StageBound)
			g.wantStage(b, in, unitid.Workload, StageBound)
			if open := g.openNames(); len(open) != 0 {
				t.Fatalf("open entries: %v", open)
			}
		}
		dispatchless()
		want := snapshot(t, g.r)
		g.reopen()
		if head, _ := g.r.LaunchHead(); head != 4 || !sameEntries(snapshot(t, g.r), want) {
			t.Fatalf("a reopen gives head %d and %+v", head, snapshot(t, g.r))
		}
		dispatchless()

		// The next binding supersedes {epoch, intent, abandoned}.
		next := g.record(bindSpec{role: b, seq: 5, epoch: 3,
			supersedes: &launchrec.Supersedes{RoleEpoch: in.Epoch, LaunchIntent: in.ID, Outcome: "abandoned"}})
		in5, err := g.r.BeginLaunchBound(b, g.seal(next))
		if err != nil || in5.LaunchSeq != 5 {
			t.Fatalf("the next binding: %+v %v", in5, err)
		}

		// A record that came back past its start window is recorded the same
		// way, with the outcome expired-unsent, and superseded as such.
		g.outcome(b, in5, OutcomeExpiredUnsent, OutcomeReasonNeverSent)
		late := g.launch(b)
		if late.LaunchSeq != 6 {
			t.Fatalf("after expired-unsent: %+v", late)
		}
		if e, _ := g.r.Get(b); e.Intent.ID != late.ID {
			t.Fatalf("entry %+v", e.Intent)
		}
		g.reopen()
		if e, _ := g.r.Get(b); e.Intent.ID != late.ID || e.Epoch != 4 {
			t.Fatalf("replay: %+v", e)
		}
	})

	v3("DefineBoundForwardOnly", func(t *testing.T) {
		g := newV3Rig(t)
		a := lead(t, "alpha")
		e := g.define(a)
		if e.Assignment == nil || e.Assignment.Ledger.Sequence != 5 || e.Assignment.Head.Revision != 1 {
			t.Fatalf("entry %+v", e.Assignment)
		}
		define := func(mod func(*Assignment), p Requested) error {
			as := g.assignment("alpha", 5, 1)
			mod(&as)
			_, err := g.r.DefineBound(a, ManagerAtaniq, p, as)
			return err
		}
		// Equal is allowed, so a change of profile alone is a define; so is
		// a move forward.
		changed := goodProfile()
		changed.Model = "model-b"
		if err := define(func(*Assignment) {}, changed); err != nil {
			t.Fatalf("equal: %v", err)
		}
		if got, _ := g.r.Get(a); got.Requested.Model != "model-b" {
			t.Fatalf("the profile was not changed: %+v", got.Requested)
		}
		if err := define(func(as *Assignment) { as.Ledger.Sequence, as.Head.Revision = 7, 3 }, changed); err != nil {
			t.Fatalf("forward: %v", err)
		}
		before := g.journal()
		for name, c := range map[string]struct {
			mod  func(*Assignment)
			want error
		}{
			"ledger sequence back": {func(as *Assignment) { as.Ledger.Sequence, as.Head.Revision = 6, 3 }, ErrStaleRevision},
			"head revision back":   {func(as *Assignment) { as.Ledger.Sequence, as.Head.Revision = 7, 2 }, ErrStaleRevision},
			"another ledger": {func(as *Assignment) {
				as.Ledger.Sequence, as.Head.Revision, as.Ledger.LedgerID = 7, 3, strings.Repeat("1", 32)
			}, ErrInvalid},
			"another home": {func(as *Assignment) {
				as.Ledger.Sequence, as.Head.Revision, as.Head.Key.Home = 7, 3, strings.Repeat("a", 64)
			}, ErrInvalid},
			"another project":   {func(as *Assignment) { as.Ledger.Sequence, as.Head.Revision, as.Head.Key.Project = 7, 3, "beta" }, ErrInvalid},
			"generation 0":      {func(as *Assignment) { as.Ledger.Sequence, as.Head.Revision, as.Head.Generation = 7, 3, 0 }, ErrInvalid},
			"revision 0":        {func(as *Assignment) { as.Ledger.Sequence, as.Head.Revision = 7, 0 }, ErrInvalid},
			"ledger sequence 0": {func(as *Assignment) { as.Ledger.Sequence, as.Head.Revision = 0, 3 }, ErrInvalid},
			"public digest":     {func(as *Assignment) { as.Ledger.Sequence, as.Head.Revision, as.PublicDigest = 7, 3, "xyz" }, ErrInvalid},
			"ledger digest":     {func(as *Assignment) { as.Ledger.Sequence, as.Head.Revision, as.Ledger.Digest = 7, 3, "" }, ErrInvalid},
		} {
			if err := define(c.mod, changed); !errors.Is(err, c.want) {
				t.Errorf("%s: %v", name, err)
			}
			if !bytes.Equal(g.journal(), before) {
				t.Fatalf("%s: a refused define wrote", name)
			}
		}
		// The same define found in a journal is damage.
		n := len(journalLines(before))
		back := g.assignment("alpha", 6, 3)
		line := g.craft(kindDefine, a, &defineBoundPayload{Assignment: back, Manager: ManagerAtaniq, Requested: changed})
		wantCorrupt(t, g.tryOpen(g.journalPlus(line)), n+1, "a define that goes back")
		other := g.assignment("alpha", 8, 4)
		other.Ledger.LedgerID = strings.Repeat("2", 32)
		line = g.craft(kindDefine, a, &defineBoundPayload{Assignment: other, Manager: ManagerAtaniq, Requested: changed})
		wantCorrupt(t, g.tryOpen(g.journalPlus(line)), n+1, "another ledger")
		fwd := g.assignment("alpha", 8, 4)
		line = g.craft(kindDefine, a, &defineBoundPayload{Assignment: fwd, Manager: ManagerAtaniq, Requested: changed})
		if err := g.tryOpen(g.journalPlus(line)); err != nil {
			t.Fatalf("a define that goes forward: %v", err)
		}

		// A define of version 2 shape in a journal of version 3, and the other
		// way round, are damage.
		v2 := &definePayload{Manager: ManagerAtaniq, Requested: goodProfile(), Assignment: &ProjectVersion{HomeGeneration: 1, Revision: 1}}
		wantCorrupt(t, g.tryOpen(g.journalPlus(g.craft(kindDefine, lead(t, "beta"), v2))), n+1, "a define of version 2 in version 3")
		wantCorrupt(t, g.tryOpen(g.journalPlus(g.craft(kindDefine, lead(t, "beta"), &definePayload{Manager: ManagerAtaniq, Requested: goodProfile()}))), n+1, "a define without an assignment")
		dir, _ := instanceRegistry(t)
		openReg(t, dir).Close()
		lines := journalLines(mustReadJournal(t, dir))
		bound := &defineBoundPayload{Assignment: g.assignment("alpha", 5, 1), Manager: ManagerAtaniq, Requested: goodProfile()}
		line = craftIn(t, false, lines, len(lines), uint64(len(lines)), kindDefine, a, bound)
		putJournal(t, dir, append(bytes.Join(lines, nil), line...))
		r, err := Open(dir, testOpts(1))
		if err == nil {
			r.Close()
		}
		wantCorrupt(t, err, len(lines)+1, "a define of version 3 in version 2")
	})

	v3("SupersedesChecked", func(t *testing.T) {
		g := newV3Rig(t)
		a := lead(t, "alpha")
		g.define(a)
		spec := func(seq, epoch uint64, s *launchrec.Supersedes) []byte {
			return g.seal(g.record(bindSpec{role: a, seq: seq, epoch: epoch, supersedes: s}))
		}
		sup := func(epoch uint64, outcome string) *launchrec.Supersedes {
			return &launchrec.Supersedes{RoleEpoch: epoch, LaunchIntent: intentOf(a, epoch), Outcome: outcome}
		}
		// A first launch names no predecessor.
		g.refusedBoth("a first launch that supersedes", a, spec(1, 1, sup(0+1, "failed")))
		in1, err := g.r.BeginLaunchBound(a, spec(1, 1, nil))
		if err != nil {
			t.Fatal(err)
		}
		// A launch that is pending cannot be superseded.
		g.refusedBoth("over a pending launch", a, spec(2, 2, sup(1, "failed")), ErrLaunchPending, ErrLaunchRefused)
		g.outcome(a, in1, OutcomeFailed, "")
		g.refusedBoth("a relaunch with null", a, spec(2, 2, nil))
		in2, err := g.r.BeginLaunchBound(a, spec(2, 2, sup(1, "failed")))
		if err != nil {
			t.Fatal(err)
		}
		g.outcome(a, in2, OutcomeLaunched, "")
		// The third names an older launch, or the right one with another
		// outcome, or another intent: none is the role's current launch.
		g.refusedBoth("an older launch", a, spec(3, 3, sup(1, "failed")))
		g.refusedBoth("another outcome", a, spec(3, 3, sup(2, "failed")))
		g.refusedBoth("another intent", a, spec(3, 3, &launchrec.Supersedes{RoleEpoch: 2, LaunchIntent: intentOf(a, 9), Outcome: "launched"}))
		in3, err := g.r.BeginLaunchBound(a, spec(3, 3, sup(2, "launched")))
		if err != nil || in3.Epoch != 3 {
			t.Fatalf("the right predecessor: %+v %v", in3, err)
		}
	})

	v3("ParentChecked", func(t *testing.T) {
		g := newV3Rig(t)
		l, c := lead(t, "alpha"), coord(t, "alpha", "feat")
		g.define(c)
		parent := func(epoch uint64) *launchrec.Parent {
			return &launchrec.Parent{RoleEpoch: epoch, LaunchIntent: intentOf(l, epoch)}
		}
		line := func(seq, epoch uint64, p *launchrec.Parent, s *launchrec.Supersedes) []byte {
			return g.seal(g.record(bindSpec{role: c, seq: seq, epoch: epoch, parent: p, supersedes: s}))
		}
		// The lead is not defined, and then defined and never launched.
		g.refusedBoth("an undefined lead", c, line(1, 1, parent(1), nil), ErrLaunchNoParent)
		g.define(l)
		g.refusedBoth("a lead that never launched", c, line(1, 1, parent(1), nil), ErrLaunchNoParent)
		inl := g.launch(l)
		if inl.Epoch != 1 {
			t.Fatal(inl)
		}
		// Not the lead's current launch: another epoch, another intent.
		g.refusedBoth("another parent epoch", c, line(2, 1, parent(2), nil))
		g.refusedBoth("another parent intent", c, line(2, 1, &launchrec.Parent{RoleEpoch: 1, LaunchIntent: intentOf(l, 7)}, nil))
		inc, err := g.r.BeginLaunchBound(c, line(2, 1, parent(1), nil))
		if err != nil || inc.ParentEpoch != 1 || inc.ParentIntent != inl.ID {
			t.Fatalf("under the lead's launch: %+v %v", inc, err)
		}
		g.outcome(c, inc, OutcomeLaunched, "")
		// The lead relaunches: the old parent is refused, the new accepted.
		g.outcome(l, inl, OutcomeLaunched, "")
		inl2 := g.launch(l)
		sup := &launchrec.Supersedes{RoleEpoch: 1, LaunchIntent: inc.ID, Outcome: "launched"}
		g.refusedBoth("the old parent", c, line(4, 2, parent(1), sup))
		inc2, err := g.r.BeginLaunchBound(c, line(4, 2, parent(2), sup))
		if err != nil || inc2.ParentEpoch != 2 || inc2.ParentIntent != inl2.ID || inc2.Identity != c.Identity(2, 2) {
			t.Fatalf("under the new launch: %+v %v", inc2, err)
		}
	})

	v3("LaunchSeqRising", func(t *testing.T) {
		g := newV3Rig(t)
		a, b := lead(t, "alpha"), lead(t, "beta")
		g.define(a)
		g.define(b)
		head := func(want uint64) {
			t.Helper()
			if got, err := g.r.LaunchHead(); err != nil || got != want {
				t.Fatalf("launch head %d (%v), want %d", got, err, want)
			}
		}
		head(0)
		line := func(role leadrole.Role, seq, epoch uint64, s *launchrec.Supersedes) []byte {
			return g.seal(g.record(bindSpec{role: role, seq: seq, epoch: epoch, supersedes: s}))
		}
		// Gaps are allowed: 4, then 9, across roles.
		in4, err := g.r.BeginLaunchBound(a, line(a, 4, 1, nil))
		if err != nil {
			t.Fatal(err)
		}
		head(4)
		if _, err := g.r.BeginLaunchBound(b, line(b, 9, 1, nil)); err != nil {
			t.Fatal(err)
		}
		head(9)
		g.outcome(a, in4, OutcomeFailed, "")
		sup := &launchrec.Supersedes{RoleEpoch: 1, LaunchIntent: in4.ID, Outcome: "failed"}
		g.refusedBoth("9 again", a, line(a, 9, 2, sup))
		g.refusedBoth("7", a, line(a, 7, 2, sup))
		head(9)
		if _, err := g.r.BeginLaunchBound(a, line(a, 10, 2, sup)); err != nil {
			t.Fatal(err)
		}
		head(10)
		g.reopen()
		head(10)
	})

	v3("OutcomeReasonsV3Only", func(t *testing.T) {
		g := newV3Rig(t)
		a := lead(t, "alpha")
		g.define(a)
		in := g.launch(a)
		if _, err := g.r.RecordOutcomeWith(a, in.ID, in.Epoch, OutcomeLaunched, UnitEvidence{}, OutcomeOptions{Reason: "bogus"}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("an unknown reason: %v", err)
		}
		g.outcome(a, in, OutcomeExpiredUnsent, OutcomeReasonNeverSent)
		in2 := g.launch(a)
		g.outcome(a, in2, OutcomeLaunched, OutcomeReasonRecoveredFromLog)
		in3 := g.launch(a)
		if _, err := g.r.RecordOutcome(a, in3.ID, in3.Epoch, OutcomeFailed, UnitEvidence{}); err != nil {
			t.Fatal(err)
		}
		want := snapshot(t, g.r)
		g.reopen()
		got := snapshot(t, g.r)
		if !sameEntries(got, want) || got[0].Intent.Outcome != OutcomeFailed || got[0].Intent.OutcomeReason != "" {
			t.Fatalf("replay: %+v", got[0].Intent)
		}
		// Neither is admitted in a registry of version 1 or 2.
		v2dir, self := instanceRegistry(t)
		v2 := openReg(t, v2dir)
		if err := v2.SetProjectAssignment("sample", self, ProjectVersion{}, true); err != nil {
			t.Fatal(err)
		}
		for name, r := range map[string]*Registry{"version 1": openReg(t, regDir(t)), "version 2": v2} {
			role := lead(t, "sample")
			okf(t)(r.Define(role, ManagerAtaniq, goodProfile()))
			in, err := r.BeginLaunch(role)
			if err != nil {
				t.Fatal(err)
			}
			rev, _ := r.Revision()
			for what, call := range map[string]func() error{
				"expired-unsent": func() error {
					_, err := r.RecordOutcome(role, in.ID, in.Epoch, OutcomeExpiredUnsent, UnitEvidence{})
					return err
				},
				"a reason": func() error {
					_, err := r.RecordOutcomeWith(role, in.ID, in.Epoch, OutcomeFailed, UnitEvidence{}, OutcomeOptions{Reason: OutcomeReasonNeverSent})
					return err
				},
			} {
				if err := call(); !errors.Is(err, ErrCrossMode) {
					t.Errorf("%s, %s: %v", name, what, err)
				}
			}
			if got, _ := r.Revision(); got != rev {
				t.Fatalf("%s: a refused outcome wrote", name)
			}
		}
		// A crafted line with either is damage in a journal of version 2.
		data, _ := fileState(t, v2dir)
		lines := journalLines(data)
		v2e, _ := v2.Get(lead(t, "sample"))
		for what, body := range map[string]*outcomePayload{
			"expired-unsent": {IntentID: v2e.Intent.ID, Epoch: 1, Outcome: OutcomeExpiredUnsent},
			"a reason":       {IntentID: v2e.Intent.ID, Epoch: 1, Outcome: OutcomeFailed, Reason: OutcomeReasonNeverSent},
		} {
			line := craftIn(t, false, lines, len(lines), uint64(len(lines)), kindLaunchOutcome, lead(t, "sample"), body)
			v2.Close()
			putJournal(t, v2dir, append(bytes.Join(lines, nil), line...))
			r, err := Open(v2dir, Options{})
			if err == nil {
				r.Close()
			}
			wantCorrupt(t, err, len(lines)+1, what)
		}
	})

	v3("MaxBindingFits", func(t *testing.T) {
		g := newV3Rig(t)
		a := lead(t, "alpha")
		// Grow every bounded text of the record to its bound: this is the
		// largest binding launchrec admits, and its line is recorded and
		// replays.
		x := strings.Repeat("x", assignment.MaxReferenceBytes)
		as := g.assignment("alpha", 5, 1)
		as.Head.Key.Role = x
		if _, err := g.r.DefineBound(a, ManagerAtaniq, goodProfile(), as); err != nil {
			t.Fatal(err)
		}
		line := g.seal(g.record(bindSpec{role: a, seq: 1, epoch: 1, mod: func(r *launchrec.Record) {
			r.Head.BindingID, r.Head.TransferID, r.Holder.BindingID = x, x, x
			r.Key.Role = x
			r.Head = headWithKey(r.Head, r.Key)
			r.Decision = &launchrec.Decision{CardID: "cc-" + strings.Repeat("a", 48), CardSHA256: hex64("5c1d9e07"),
				DecidedAt: "2026-11-28T10:45:01Z", Kind: launchrec.DecisionKindSeatStart}
		}}))
		in, err := g.r.BeginLaunchBound(a, line)
		if err != nil || !bytes.Equal(in.Binding, line) {
			t.Fatalf("the largest binding: %v", err)
		}
		journalLine := journalLines(g.journal())[2]
		overhead := len(journalLine) - 1 - base64.StdEncoding.EncodedLen(len(line))
		// launchrec lets a record be MaxRecordBytes long and its line one
		// byte more: its base64 and the rest of the line fit MaxLineBytes.
		if got := base64.StdEncoding.EncodedLen(launchrec.MaxRecordBytes+1) + overhead; got > MaxLineBytes {
			t.Fatalf("a record of MaxRecordBytes gives a journal line of %d bytes, over %d", got, MaxLineBytes)
		}
		want := snapshot(t, g.r)
		g.reopen()
		if !sameEntries(snapshot(t, g.r), want) {
			t.Fatal("replay differs")
		}
	})
}

func headWithKey(h assignment.Head, k assignment.Key) assignment.Head {
	h.Key = k
	return h
}
