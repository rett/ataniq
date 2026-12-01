//go:build linux && !ataniq_canary

package sandboxstart

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/profile"
)

// offWaiverText is the canary slice's waiver text, written out: a build
// without the tag must never carry it.
const offWaiverText = "assertion 10 waived: canary slice, no qualification record"

// noSystem is a System that no call may reach: every method panics on the nil
// interface it embeds.
type noSystem struct{ System }

// refusedAtTen checks a refusal of an untagged start at outside-checks on
// assertion 10 with the status given ("not checked" or "failed"), and on no
// other assertion; the launched child was stopped once and closed once, and
// nothing is left open.
func refusedAtTen(t *testing.T, w *world, st Started, err error, status string) {
	t.Helper()
	var se *StepError
	if !errors.As(err, &se) || se.Step != StepOutside {
		t.Fatalf("error %v, want a refusal at %s", err, StepOutside)
	}
	msg := err.Error()
	if !strings.Contains(msg, "assertion 10 ("+assert.IDQualificationRecord+"): "+status) {
		t.Errorf("the refusal does not say assertion 10 is %s: %v", status, err)
	}
	for n := 1; n <= assert.NumAssertions; n++ {
		if n != 10 && strings.Contains(msg, fmt.Sprintf("assertion %d (", n)) {
			t.Errorf("the refusal names assertion %d, which holds: %v", n, err)
		}
	}
	if st.Waived || st.Waiver != "" || st.Child != nil {
		t.Errorf("a refused start returned %+v", st)
	}
	if w.lch.launches() != 1 {
		t.Fatalf("%d launches, want the one before the outside checks", w.lch.launches())
	}
	if k := w.lch.kids[0]; len(k.stops) != 1 || k.closes != 1 {
		t.Errorf("child stopped %v times, closed %d times", k.stops, k.closes)
	}
	assertNothingOpen(t, w)
}

// noWaiverWords checks that no text of a start or of a refusal speaks of a
// waiver or holds the waiver's text.
func noWaiverWords(t *testing.T, st Started, err error) {
	t.Helper()
	texts := []string{st.Waiver}
	texts = append(texts, st.Notes...)
	for _, r := range st.Results {
		texts = append(texts, r.Detail)
	}
	for _, r := range st.Steps {
		texts = append(texts, r.Error)
	}
	var se *StepError
	if errors.As(err, &se) {
		for _, r := range se.Steps {
			texts = append(texts, r.Error)
		}
	}
	if err != nil {
		texts = append(texts, err.Error())
	}
	if st.Waived {
		t.Error("Started says a waiver was applied")
	}
	for _, s := range texts {
		low := strings.ToLower(s)
		if strings.Contains(low, "waived") || strings.Contains(low, offWaiverText) {
			t.Errorf("a text of an untagged start speaks of a waiver: %q", s)
		}
	}
}

// TestSandboxstartUntagged holds the start sequence in a build without the
// ataniq_canary tag: canary inputs are refused before any step, assertion 10
// is never excused, and only a current qualification record from the
// holder's store lets a start through.
func TestSandboxstartUntagged(t *testing.T) {
	t.Run("CanaryInputsRefusedBeforeAnyStep", func(t *testing.T) {
		for name, set := range map[string]func(w *world){
			"valid otherwise": func(w *world) {},
			"invalid otherwise": func(w *world) {
				w.in.Version = 99
				w.in.StateRoot, w.in.RuntimeRoot = "relative", "relative"
				w.in.Project, w.in.LayoutRole = "", ""
			},
		} {
			t.Run(name, func(t *testing.T) {
				w := newWorld(t)
				set(w)
				w.in.Canary = true
				h := newFakeHookPorts(w)
				opts := w.opts
				opts.HookPorts = h
				st, err := RunWith(context.Background(), w.in, w.sys, w.lch, opts)
				if err == nil {
					t.Fatal("canary inputs were accepted")
				}
				var se *StepError
				if errors.As(err, &se) {
					t.Fatalf("refused at the step %s, not before any step: %v", se.Step, err)
				}
				if !strings.Contains(err.Error(), "before any step") || !strings.Contains(err.Error(), "without the ataniq_canary tag") {
					t.Errorf("the refusal does not say it: %v", err)
				}
				if st.Child != nil || st.Plan != nil || st.Steps != nil {
					t.Errorf("a refusal returned %+v", st)
				}
				if calls := w.sys.callList(); len(calls) != 0 {
					t.Errorf("the system was called: %v", calls)
				}
				if w.lch.launches() != 0 || len(h.ports) != 0 || len(h.reqs) != 0 {
					t.Errorf("%d launches, %d hook ports", w.lch.launches(), len(h.ports))
				}
				if n := len(w.rec.lookups()); n != 0 {
					t.Errorf("the record store was asked %d times", n)
				}
				// The gate reads nothing of the system, not even the
				// environment: a system that panics on any call is never
				// reached.
				if _, err := Run(context.Background(), w.in, noSystem{}, w.lch); err == nil || errors.As(err, &se) {
					t.Errorf("with a system no call may reach: %v", err)
				}
			})
		}
	})

	t.Run("NoExcuseForAssertionTen", func(t *testing.T) {
		w := newWorld(t)
		spec := specOf(t, w)
		good := fullReport(t, newWorld(t), spec)
		if got := modeJudgeProblems(t, good, spec, false); len(got) != 0 {
			t.Fatalf("test bug: the good report has problems %v", got)
		}
		rep := withResult(good, 10, assert.StatusNotChecked)
		for _, canary := range []bool{true, false} {
			waiver, probs := modeJudge(rep, spec, Inputs{Canary: canary})
			if waiver != "" {
				t.Errorf("canary %v: a waiver %q was applied", canary, waiver)
			}
			if len(probs) != 1 || !strings.Contains(probs[0], "assertion 10 ("+assert.IDQualificationRecord+"): not checked") {
				t.Errorf("canary %v: problems %v, want exactly assertion 10 not checked", canary, probs)
			}
		}
		if resultOf(t, rep.Results, 10).Status != assert.StatusNotChecked {
			t.Error("the judgement changed the report it was given")
		}
	})

	t.Run("NoStoreFailsAtAssertionTen", func(t *testing.T) {
		w := newWorld(t)
		w.opts.Records = nil
		st, err := w.run_()
		refusedAtTen(t, w, st, err, "not checked")
		if !strings.Contains(err.Error(), "no qualification record store") {
			t.Errorf("the refusal does not say there is no store: %v", err)
		}
		// Run gives no store either.
		w2 := newWorld(t)
		st2, err := Run(context.Background(), w2.in, w2.sys, w2.lch)
		refusedAtTen(t, w2, st2, err, "not checked")
		if n := len(w2.rec.lookups()); n != 0 {
			t.Errorf("Run asked the world's store %d times", n)
		}
	})

	t.Run("StoreErrorFailsAtAssertionTen", func(t *testing.T) {
		w := newWorld(t)
		w.rec.err = errors.New("the store cannot be read")
		st, err := w.run_()
		refusedAtTen(t, w, st, err, "not checked")
		if !strings.Contains(err.Error(), "the store cannot be read") {
			t.Errorf("the refusal does not carry the lookup's error: %v", err)
		}
		if n := len(w.rec.lookups()); n != 1 {
			t.Errorf("the store was asked %d times", n)
		}
	})

	t.Run("MissingRecordRefused", func(t *testing.T) {
		w := newWorld(t)
		w.rec.none = true
		st, err := w.run_()
		refusedAtTen(t, w, st, err, "failed")
		if !strings.Contains(err.Error(), string(assert.RecordMissing)) {
			t.Errorf("the refusal does not say the record is missing: %v", err)
		}
	})

	t.Run("CurrentRecordStarts", func(t *testing.T) {
		w := newWorld(t)
		st, err := w.run_()
		if err != nil {
			t.Fatal(err)
		}
		if st.Waived || st.Waiver != "" {
			t.Errorf("waived %v, waiver %q", st.Waived, st.Waiver)
		}
		if st.Child == nil || w.lch.launches() != 1 {
			t.Fatalf("child %v after %d launches", st.Child, w.lch.launches())
		}
		asks := w.rec.lookups()
		want := recordAsk{runtime: profile.Runtime(w.in.Runtime), version: w.in.RuntimeVersion, digest: st.ProfileDigest}
		if len(asks) != 1 || asks[0] != want {
			t.Errorf("the store was asked %+v, want once %+v", asks, want)
		}
		if ten := resultOf(t, st.Results, 10); ten.Status != assert.StatusOK {
			t.Errorf("assertion 10 is %s: %s", ten.Status, ten.Detail)
		}
		for _, r := range st.Results {
			if r.Status != assert.StatusOK {
				t.Errorf("assertion %d (%s) is %s: %s", r.Number, r.ID, r.Status, r.Detail)
			}
		}
		assertNothingOpen(t, w)
	})

	t.Run("StaleRecordRefused", func(t *testing.T) {
		for _, field := range []string{"digest", "version", "runtime", "expired", "future"} {
			t.Run(field, func(t *testing.T) {
				w := newWorld(t)
				w.rec.stale = field
				st, err := w.run_()
				refusedAtTen(t, w, st, err, "failed")
				if !strings.Contains(err.Error(), string(assert.RecordStale)) {
					t.Errorf("the refusal does not say the record is stale: %v", err)
				}
			})
		}
	})

	t.Run("OtherAssertionsStillRequired", func(t *testing.T) {
		type mutation struct {
			name   string
			number int
			set    func(w *world)
		}
		var cases []mutation
		for _, a := range assert.Assertions() {
			if !a.HasInside() {
				continue
			}
			for _, st := range []assert.Status{assert.StatusFailed, assert.StatusNotChecked} {
				a, st := a, st
				cases = append(cases, mutation{fmt.Sprintf("inside %d %s", a.Number, st), a.Number, func(w *world) {
					w.sys.probeStatus[a.Number] = st
				}})
			}
		}
		cases = append(cases,
			mutation{"outside 1: a holder path is a source", 1, func(w *world) {
				w.in.HolderPaths = []string{w.in.Sources.LeadSkills}
			}},
			mutation{"outside 3: the canary was reached", 3, func(w *world) { w.sys.hitCanary = true }},
			mutation{"outside 5: the sysctl is 1", 5, func(w *world) { w.sys.sysctl = "1\n" }},
			mutation{"outside 7: no statement that no lead has run", 7, func(w *world) { w.in.NoLeadHasRun = false }},
			mutation{"outside 9: the lock is not held", 9, func(w *world) { w.sys.lock.held = false }},
			mutation{"outside 9: lingering is off", 9, func(w *world) { w.sys.linger.on = false }},
		)
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				w := newWorld(t)
				c.set(w)
				st, err := w.run_()
				var se *StepError
				if !errors.As(err, &se) {
					t.Fatalf("error %v, want a step refusal with assertion %d broken", err, c.number)
				}
				if se.Step == StepOutside {
					msg := err.Error()
					if !strings.Contains(msg, fmt.Sprintf("assertion %d (", c.number)) {
						t.Errorf("the refusal does not name assertion %d: %v", c.number, err)
					}
					if c.number != 10 && strings.Contains(msg, "assertion 10 (") {
						t.Errorf("the current record was not counted: %v", err)
					}
				}
				noWaiverWords(t, st, err)
				if w.lch.launches() == 1 {
					if k := w.lch.kids[0]; len(k.stops) != 1 || k.closes != 1 {
						t.Errorf("child stopped %v, closed %d", k.stops, k.closes)
					}
				}
				assertNothingOpen(t, w)
			})
		}
	})

	t.Run("NoWaiverTextInStarted", func(t *testing.T) {
		w := newWorld(t)
		st, err := w.run_()
		if err != nil {
			t.Fatal(err)
		}
		noWaiverWords(t, st, nil)
		for name, set := range map[string]func(w *world){
			"no store":      func(w *world) { w.opts.Records = nil },
			"store error":   func(w *world) { w.rec.err = errors.New("the store cannot be read") },
			"no record":     func(w *world) { w.rec.none = true },
			"stale record":  func(w *world) { w.rec.stale = "digest" },
			"canary inputs": func(w *world) { w.in.Canary = true },
			"lock not held": func(w *world) { w.sys.lock.held = false },
		} {
			t.Run(name, func(t *testing.T) {
				w := newWorld(t)
				set(w)
				st, err := w.run_()
				if err == nil {
					t.Fatal("the start went through")
				}
				noWaiverWords(t, st, err)
			})
		}
	})
}

// modeJudgeProblems is the problems of the judgement, which must apply no
// waiver.
func modeJudgeProblems(t *testing.T, rep assert.Report, spec assert.Spec, canary bool) []string {
	t.Helper()
	waiver, probs := modeJudge(rep, spec, Inputs{Canary: canary})
	if waiver != "" {
		t.Errorf("a waiver %q was applied", waiver)
	}
	return probs
}
