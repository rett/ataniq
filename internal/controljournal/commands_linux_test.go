package controljournal

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

// states gives every command of the journal by ID with its state.
func states(j *Journal, ids ...string) map[string]State {
	out := map[string]State{}
	for _, id := range ids {
		if c, ok := j.Lookup(testPrincipal, id); ok {
			out[id] = c.State
		}
	}
	return out
}

func mustAdmit(t *testing.T, j *Journal, id string, seq uint64) {
	t.Helper()
	if err := j.Admitted(admitted(id, seq)); err != nil {
		t.Fatalf("Admitted %s: %v", id, err)
	}
}

func mustSettle(t *testing.T, j *Journal, id string, res Result, reason, launch string) {
	t.Helper()
	if err := j.Outcome(Outcome{Issuer: testIssuer, ClientID: testClient, CommandID: id, Result: res, Reason: reason, LaunchID: launch}); err != nil {
		t.Fatalf("Outcome %s %s: %v", id, res, err)
	}
}

func init() {
	n4("AdmittedWithoutOutcomeUncertain", func(t *testing.T) {
		dir := newDir(t)
		o := testOpts()
		j := mustCreate(t, dir, o)
		mustAdmit(t, j, "start-1", 1)
		mustAdmit(t, j, "stop-2", 2)
		mustSettle(t, j, "stop-2", ResultDone, "", "")
		_ = j.Close()
		size := len(fileBytes(t, dir))

		j = mustOpen(t, dir, o)
		c, ok := j.Lookup(testPrincipal, "start-1")
		if !ok || c.State != StateUncertain || c.Reason != "daemon-restart" || ReasonRestart != "daemon-restart" {
			t.Fatalf("start-1: %+v %v", c, ok)
		}
		if c2, _ := j.Lookup(testPrincipal, "stop-2"); c2.State != StateDone {
			t.Fatalf("stop-2: %+v", c2)
		}
		u := j.Uncertain()
		if len(u) != 1 || u[0].CommandID != "start-1" || u[0].Reason != "daemon-restart" {
			t.Fatalf("Uncertain: %+v", u)
		}
		// Nothing was written for it, but the run record of the open.
		if got := records(t, dir); len(got) != 5+1 || len(fileBytes(t, dir)) <= size {
			t.Fatalf("%d records", len(got))
		}
		// An outcome done, with the launch the start made, resolves it.
		mustSettle(t, j, "start-1", ResultDone, "", "L9")
		c, _ = j.Lookup(testPrincipal, "start-1")
		if c.State != StateDone || c.OutcomeLaunchID != "L9" || c.Reason != "" {
			t.Fatalf("resolved: %+v", c)
		}
		if len(j.Uncertain()) != 0 {
			t.Fatalf("Uncertain after the outcome: %+v", j.Uncertain())
		}
		_ = j.Close()
		j = mustOpen(t, dir, o)
		if c, _ = j.Lookup(testPrincipal, "start-1"); c.State != StateDone || len(j.Uncertain()) != 0 {
			t.Fatalf("after the next restart: %+v", c)
		}
		// Not-done resolves an uncertain command as well.
		dir = newDir(t)
		j = mustCreate(t, dir, o)
		mustAdmit(t, j, "start-3", 3)
		_ = j.Close()
		j = mustOpen(t, dir, o)
		mustSettle(t, j, "start-3", ResultNotDone, "not-launched", "")
		if c, _ = j.Lookup(testPrincipal, "start-3"); c.State != StateNotDone || c.Reason != "not-launched" {
			t.Fatalf("not-done: %+v", c)
		}
	})

	n4("PendingIsNotUncertain", func(t *testing.T) {
		dir := newDir(t)
		j := mustCreate(t, dir, testOpts())
		mustAdmit(t, j, "cmd-1", 1)
		c, ok := j.Lookup(testPrincipal, "cmd-1")
		if !ok || c.State != StatePending || c.Reason != "" {
			t.Fatalf("%+v %v", c, ok)
		}
		if u := j.Uncertain(); len(u) != 0 {
			t.Fatalf("Uncertain lists a pending command: %+v", u)
		}
		// An explicit uncertain outcome is uncertain in the same run.
		mustSettle(t, j, "cmd-1", ResultUncertain, "receipt-deadline", "")
		if u := j.Uncertain(); len(u) != 1 || u[0].Reason != "receipt-deadline" {
			t.Fatalf("Uncertain after the outcome: %+v", u)
		}
		if _, ok := j.Lookup(testPrincipal, "nobody"); ok {
			t.Fatal("Lookup found a command that was never admitted")
		}
	})

	n4("UncertainSurvivesSecondRestart", func(t *testing.T) {
		dir := newDir(t)
		o := testOpts()
		j := mustCreate(t, dir, o)
		mustAdmit(t, j, "cmd-1", 1)
		_ = j.Close()
		j = mustOpen(t, dir, o)
		_ = j.Close()
		before := fileBytes(t, dir)
		j = mustOpen(t, dir, o)
		c, ok := j.Lookup(testPrincipal, "cmd-1")
		if !ok || c.State != StateUncertain || c.Reason != ReasonRestart || len(j.Uncertain()) != 1 {
			t.Fatalf("after the second restart: %+v %v", c, ok)
		}
		// The second restart wrote its run record and nothing for the command.
		after := fileBytes(t, dir)
		if !bytes.HasPrefix(after, before) {
			t.Fatal("the earlier file changed")
		}
		extra := records(t, dir)[len(records(t, dir))-1]
		if extra.Kind != KindRun || len(lines(after)) != len(lines(before))+1 {
			t.Fatalf("written after the reopen: %+v", extra)
		}
		// It is still recovered by ID after the third.
		_ = j.Close()
		j = mustOpen(t, dir, o)
		mustSettle(t, j, "cmd-1", ResultDone, "", "")
	})

	n4("OutcomeTransitions", func(t *testing.T) {
		all := []Result{ResultDone, ResultNotDone, ResultUncertain}
		ok := map[State][]Result{
			StatePending:   {ResultDone, ResultNotDone, ResultUncertain},
			StateUncertain: {ResultDone, ResultNotDone},
			StateDone:      nil,
			StateNotDone:   nil,
		}
		// Each start state is made by the writes that lead to it: pending in
		// this run, uncertain by an explicit outcome and by a restart.
		starts := map[string]func(t *testing.T, dir string, o Options) (*Journal, State){
			"pending": func(t *testing.T, dir string, o Options) (*Journal, State) {
				j := mustCreate(t, dir, o)
				mustAdmit(t, j, "cmd-1", 1)
				return j, StatePending
			},
			"uncertain by outcome": func(t *testing.T, dir string, o Options) (*Journal, State) {
				j := mustCreate(t, dir, o)
				mustAdmit(t, j, "cmd-1", 1)
				mustSettle(t, j, "cmd-1", ResultUncertain, "", "")
				return j, StateUncertain
			},
			"uncertain by restart": func(t *testing.T, dir string, o Options) (*Journal, State) {
				j := mustCreate(t, dir, o)
				mustAdmit(t, j, "cmd-1", 1)
				_ = j.Close()
				return mustOpen(t, dir, o), StateUncertain
			},
			"done": func(t *testing.T, dir string, o Options) (*Journal, State) {
				j := mustCreate(t, dir, o)
				mustAdmit(t, j, "cmd-1", 1)
				mustSettle(t, j, "cmd-1", ResultDone, "", "")
				return j, StateDone
			},
			"not-done": func(t *testing.T, dir string, o Options) (*Journal, State) {
				j := mustCreate(t, dir, o)
				mustAdmit(t, j, "cmd-1", 1)
				mustSettle(t, j, "cmd-1", ResultNotDone, "", "")
				return j, StateNotDone
			},
			"done after a restart": func(t *testing.T, dir string, o Options) (*Journal, State) {
				j := mustCreate(t, dir, o)
				mustAdmit(t, j, "cmd-1", 1)
				mustSettle(t, j, "cmd-1", ResultDone, "", "")
				_ = j.Close()
				return mustOpen(t, dir, o), StateDone
			},
		}
		for name, start := range starts {
			for _, res := range all {
				t.Run(name+" then "+string(res), func(t *testing.T) {
					dir := newDir(t)
					o := testOpts()
					j, from := start(t, dir, o)
					if c, _ := j.Lookup(testPrincipal, "cmd-1"); c.State != from {
						t.Fatalf("start state %s, want %s", c.State, from)
					}
					size := len(fileBytes(t, dir))
					err := j.Outcome(Outcome{Issuer: testIssuer, ClientID: testClient, CommandID: "cmd-1", Result: res})
					allowed := false
					for _, r := range ok[from] {
						allowed = allowed || r == res
					}
					if allowed {
						if err != nil {
							t.Fatalf("refused: %v", err)
						}
						if c, _ := j.Lookup(testPrincipal, "cmd-1"); c.State != State(res) {
							t.Fatalf("state %s after %s", c.State, res)
						}
						// And it survives a restart as the file proves it.
						_ = j.Close()
						j = mustOpen(t, dir, o)
						want := State(res)
						if c, _ := j.Lookup(testPrincipal, "cmd-1"); c.State != want {
							t.Fatalf("after a restart %s, want %s", c.State, want)
						}
						return
					}
					if !errors.Is(err, ErrBadTransition) {
						t.Fatalf("allowed: %v", err)
					}
					if got := len(fileBytes(t, dir)); got != size {
						t.Fatalf("a refused outcome wrote %d bytes", got-size)
					}
					if c, _ := j.Lookup(testPrincipal, "cmd-1"); c.State != from {
						t.Fatalf("the refusal moved the state to %s", c.State)
					}
					// The journal is not broken by a refusal.
					if err := j.Event(event(KindClosed, 1)); err != nil {
						t.Fatal(err)
					}
				})
			}
		}
		// An outcome for a command nobody admitted.
		dir := newDir(t)
		j := mustCreate(t, dir, testOpts())
		size := len(fileBytes(t, dir))
		if err := j.Outcome(Outcome{Issuer: testIssuer, ClientID: testClient, CommandID: "nobody", Result: ResultDone}); !errors.Is(err, ErrUnknownCommand) {
			t.Fatalf("unknown command: %v", err)
		}
		if err := j.Outcome(Outcome{Issuer: testIssuer, ClientID: testClient, CommandID: "nobody", Result: "maybe"}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("an unknown result: %v", err)
		}
		if len(fileBytes(t, dir)) != size {
			t.Fatal("a refused outcome wrote")
		}
	})

	// A command is named by its principal and its command ID together: two
	// principals admit the same ID as two commands, settle them apart, and
	// the replay keeps them apart.
	n4("CommandIdentityIsPrincipalQualified", func(t *testing.T) {
		dir := newDir(t)
		o := testOpts()
		j := mustCreate(t, dir, o)
		other := Principal{Issuer: testIssuer, ClientID: "desk:other"}
		a := admitted("cmd-1", 1)
		b := admitted("cmd-1", 2)
		b.ClientID, b.AdmissionID = other.ClientID, hex32b
		if err := j.Admitted(a); err != nil {
			t.Fatal(err)
		}
		if err := j.Admitted(b); err != nil {
			t.Fatalf("the second principal's cmd-1: %v", err)
		}
		// The same principal and ID is still a duplicate, and carries its own
		// earlier command.
		var dup *DuplicateError
		again := b
		again.DeskSeq = 3
		if err := j.Admitted(again); !errors.Is(err, ErrDuplicate) || !errors.As(err, &dup) || dup.Command.Admitted != b {
			t.Fatalf("the same principal again: %v", err)
		}
		// An outcome settles the command of its own principal only.
		if err := j.Outcome(Outcome{Issuer: other.Issuer, ClientID: other.ClientID, CommandID: "cmd-1", Result: ResultDone, LaunchID: "L7"}); err != nil {
			t.Fatal(err)
		}
		ca, _ := j.Lookup(testPrincipal, "cmd-1")
		cb, _ := j.Lookup(other, "cmd-1")
		if ca.State != StatePending || ca.AdmissionID != hex32a || cb.State != StateDone || cb.AdmissionID != hex32b || cb.OutcomeLaunchID != "L7" {
			t.Fatalf("first %+v, second %+v", ca, cb)
		}
		if err := j.Outcome(Outcome{Issuer: "elsewhere", ClientID: testClient, CommandID: "cmd-1", Result: ResultDone}); !errors.Is(err, ErrUnknownCommand) {
			t.Fatalf("an outcome of a third principal: %v", err)
		}
		if _, ok := j.Lookup(Principal{Issuer: "elsewhere", ClientID: testClient}, "cmd-1"); ok {
			t.Fatal("Lookup found the command under another issuer")
		}
		// An outcome has no principal-free form: it names no command, and the
		// line itself is outside the format.
		if err := j.Outcome(Outcome{CommandID: "cmd-1", Result: ResultDone}); !errors.Is(err, ErrUnknownCommand) {
			t.Fatalf("an outcome without a principal: %v", err)
		}
		bare := sample(KindOutcome, 9)
		bare.Issuer, bare.ClientID = "", ""
		if _, err := Encode(bare); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "missing field: issuer, client_id") {
			t.Fatalf("an outcome line without a principal: %v", err)
		}
		_ = j.Close()

		// After a restart each is its own command: the one with no outcome is
		// uncertain, the other stays done, and the first one's outcome still
		// finds it.
		j = mustOpen(t, dir, o)
		ca, _ = j.Lookup(testPrincipal, "cmd-1")
		cb, _ = j.Lookup(other, "cmd-1")
		if ca.State != StateUncertain || ca.Reason != ReasonRestart || cb.State != StateDone {
			t.Fatalf("after the restart: first %+v, second %+v", ca, cb)
		}
		if u := j.Uncertain(); len(u) != 1 || u[0].Principal() != testPrincipal {
			t.Fatalf("Uncertain: %+v", u)
		}
		mustSettle(t, j, "cmd-1", ResultNotDone, "not-launched", "")
		ca, _ = j.Lookup(testPrincipal, "cmd-1")
		cb, _ = j.Lookup(other, "cmd-1")
		if ca.State != StateNotDone || cb.State != StateDone || len(j.Uncertain()) != 0 {
			t.Fatalf("after the settle: first %+v, second %+v", ca, cb)
		}
	})

	n4("DuplicateCommandRefused", func(t *testing.T) {
		dir := newDir(t)
		o := testOpts()
		j := mustCreate(t, dir, o)
		first := admitted("cmd-1", 1)
		if err := j.Admitted(first); err != nil {
			t.Fatal(err)
		}
		mustSettle(t, j, "cmd-1", ResultDone, "", "")
		size := len(fileBytes(t, dir))
		again := first
		again.DeskSeq, again.AdmissionID, again.PayloadDigest = 9, hex32b, hex64b
		err := j.Admitted(again)
		var dup *DuplicateError
		if !errors.Is(err, ErrDuplicate) || !errors.As(err, &dup) {
			t.Fatalf("second Admitted: %v", err)
		}
		if dup.Command.Admitted != first || dup.Command.State != StateDone || dup.Command.N != 3 {
			t.Fatalf("the earlier command: %+v", dup.Command)
		}
		if !bytes.Equal(fileBytes(t, dir)[:size], fileBytes(t, dir)) {
			t.Fatal("a duplicate wrote")
		}
		// A duplicate after a restart carries the uncertain state.
		mustAdmit(t, j, "cmd-2", 2)
		_ = j.Close()
		j = mustOpen(t, dir, o)
		size = len(fileBytes(t, dir))
		err = j.Admitted(admitted("cmd-2", 2))
		if !errors.As(err, &dup) || dup.Command.State != StateUncertain || dup.Command.Reason != ReasonRestart {
			t.Fatalf("duplicate after the restart: %v %+v", err, dup)
		}
		if len(fileBytes(t, dir)) != size {
			t.Fatal("a duplicate wrote")
		}
		// Nor does a refusal break the journal.
		mustAdmit(t, j, "cmd-3", 3)
	})

	n4("AdmittedCarriesAdmissionAndSeq", func(t *testing.T) {
		dir := newDir(t)
		o := testOpts()
		j := mustCreate(t, dir, o)
		size := len(fileBytes(t, dir))
		for name, mod := range map[string]func(*Admitted){
			"no admission_id":           func(a *Admitted) { a.AdmissionID = "" },
			"upper-case admission_id":   func(a *Admitted) { a.AdmissionID = strings.ToUpper(hex32a) },
			"31-digit admission_id":     func(a *Admitted) { a.AdmissionID = hex32a[:31] },
			"33-digit admission_id":     func(a *Admitted) { a.AdmissionID = hex32a + "0" },
			"no desk_seq":               func(a *Admitted) { a.DeskSeq = 0 },
			"no window_epoch":           func(a *Admitted) { a.WindowEpoch = 0 },
			"turn token +":              func(a *Admitted) { a.ExpectedTurn = "+" },
			"turn token 01":             func(a *Admitted) { a.ExpectedTurn = "01" },
			"turn token 1++":            func(a *Admitted) { a.ExpectedTurn = "1++" },
			"turn token -1":             func(a *Admitted) { a.ExpectedTurn = "-1" },
			"a launch missing for send": func(a *Admitted) { a.LaunchID = "" },
		} {
			a := admitted("cmd-bad", 1)
			mod(&a)
			if err := j.Admitted(a); !errors.Is(err, ErrInvalid) {
				t.Errorf("%s: %v", name, err)
			}
		}
		if len(fileBytes(t, dir)) != size {
			t.Fatal("a refused record was written")
		}
		// The ID and the counter are stored, and Lookup and the duplicate
		// error give them back.
		a := admitted("cmd-1", 41)
		a.AdmissionID = hex32b
		if err := j.Admitted(a); err != nil {
			t.Fatal(err)
		}
		c, _ := j.Lookup(testPrincipal, "cmd-1")
		if c.AdmissionID != hex32b || c.DeskSeq != 41 || c.Admitted != a {
			t.Fatalf("Lookup: %+v", c)
		}
		var dup *DuplicateError
		if err := j.Admitted(a); !errors.As(err, &dup) || dup.Command.AdmissionID != hex32b || dup.Command.DeskSeq != 41 {
			t.Fatalf("duplicate: %v", err)
		}
		last := records(t, dir)
		if r := last[len(last)-1]; r.AdmissionID != hex32b || r.DeskSeq != 41 {
			t.Fatalf("stored: %+v", r)
		}
		// The turn token forms that are allowed round-trip.
		for i, tok := range []string{"0", "0+", "12", "12+"} {
			a := admitted("cmd-t"+tok, uint64(50+i))
			a.ExpectedTurn = tok
			if err := j.Admitted(a); err != nil {
				t.Fatalf("turn %s: %v", tok, err)
			}
			if c, _ := j.Lookup(testPrincipal, a.CommandID); c.ExpectedTurn != tok {
				t.Fatalf("turn %s: %+v", tok, c)
			}
		}
		// A file that holds such a record is corrupt, on replay.
		_ = j.Close()
		good := lines(fileBytes(t, dir))
		bad := func(old, new string) []byte {
			t.Helper()
			ls := append([][]byte(nil), good...)
			line := string(good[2]) // header, run, admitted cmd-1
			if strings.Count(line, old) != 1 {
				t.Fatalf("%q in %q", old, line)
			}
			ls[2] = []byte(strings.Replace(line, old, new, 1))
			return join(ls...)
		}
		for name, file := range map[string][]byte{
			"no admission_id":         bad(`"admission_id":"`+hex32b+`",`, ""),
			"upper-case admission_id": bad(hex32b, strings.ToUpper(hex32b)),
			"31 digits":               bad(hex32b, hex32b[:31]),
			"no desk_seq":             bad(`"desk_seq":41,`, ""),
			"desk_seq 0":              bad(`"desk_seq":41,`, `"desk_seq":0,`),
		} {
			writeFile(t, dir, file)
			if _, err := Open(dir, o); !errors.Is(err, ErrCorrupt) {
				t.Errorf("replay of %s: %v", name, err)
			}
		}
	})

	n4("NoTextOnAppend", func(t *testing.T) {
		// What the codec refuses, the entry points refuse without writing.
		dir := newDir(t)
		j := mustCreate(t, dir, testOpts())
		mustAdmit(t, j, "cmd-1", 1)
		size := len(fileBytes(t, dir))
		bad := []string{"a b", "a\nb", "a\tb", `a"b`, `a\b`, "caf\xc3\xa9", strings.Repeat("a", 300)}
		for _, v := range bad {
			r := event(KindRequested, 1)
			r.RequestID = v
			if err := j.Event(r); !errors.Is(err, ErrInvalid) {
				t.Errorf("Event %q: %v", v, err)
			}
			r = event(KindClosed, 1)
			r.Reason = v
			if err := j.Event(r); !errors.Is(err, ErrInvalid) {
				t.Errorf("Event reason %q: %v", v, err)
			}
			a := admitted("cmd-2", 2)
			a.Target = v
			if err := j.Admitted(a); !errors.Is(err, ErrInvalid) {
				t.Errorf("Admitted %q: %v", v, err)
			}
			if err := j.Outcome(Outcome{Issuer: testIssuer, ClientID: testClient, CommandID: "cmd-1", Result: ResultDone, Reason: v}); !errors.Is(err, ErrInvalid) {
				t.Errorf("Outcome %q: %v", v, err)
			}
			if err := j.Outcome(Outcome{Issuer: testIssuer, ClientID: testClient, CommandID: "cmd-1", Result: ResultDone, LaunchID: v}); !errors.Is(err, ErrInvalid) {
				t.Errorf("Outcome launch %q: %v", v, err)
			}
		}
		if len(fileBytes(t, dir)) != size {
			t.Fatal("a refused record was written")
		}
		// A refusal leaves the command where it was.
		if c, _ := j.Lookup(testPrincipal, "cmd-1"); c.State != StatePending {
			t.Fatalf("state %s", c.State)
		}
		// The entry points of the other kinds are shut.
		for _, k := range []Kind{KindHeader, KindRun, KindAdmitted, KindOutcome, "mystery"} {
			if err := j.Event(Record{Kind: k}); !errors.Is(err, ErrInvalid) {
				t.Errorf("Event of kind %s: %v", k, err)
			}
		}
		if len(fileBytes(t, dir)) != size {
			t.Fatal("a refused record was written")
		}
	})
}
