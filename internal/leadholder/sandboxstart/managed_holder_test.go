//go:build linux

package sandboxstart

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/startwire"
)

// refusedWith checks a refusal: the reason in the error and in the last
// status, no release asked and none written, and both connections and
// start.sock closed.
func (r *hRig) refusedWith(err error, reason wire.StartReason, afterRelease bool) {
	t := r.t
	t.Helper()
	var me *ManagedError
	if !errors.As(err, &me) || me.Reason != reason {
		t.Fatalf("RunHolder gave %v, want %s", err, reason)
	}
	if last := r.status.last(); last != (wire.StartStatus{Phase: wire.StartRefused, Reason: reason}) {
		t.Errorf("last status %+v", last)
	}
	if !afterRelease && (r.rel.asks != 0 || len(r.frame) != 0) {
		t.Errorf("%d asks, frame %q", r.rel.asks, r.frame)
	}
	took := slices.Contains(r.phases(), wire.StartPreparing) // the holder took the starter's connection
	if r.link.closes == 0 || (r.gate != nil && r.gate.closes == 0) || (took && r.hStarter.closes == 0) {
		t.Errorf("not closed: link %d, gate %v, starter %v", r.link.closes, r.gate, r.hStarter)
	}
}

// editSpec changes the spec of ready.
func editSpec(t *testing.T, edit func(*assert.Spec)) func(*startwire.Ready) {
	return func(rdy *startwire.Ready) {
		s, err := assert.DecodeSpecBytes(rdy.Spec)
		if err != nil {
			t.Fatal(err)
		}
		edit(&s)
		if rdy.Spec, err = assert.EncodeSpec(s); err != nil {
			t.Fatal(err)
		}
	}
}

func TestManagedHolderStart(t *testing.T) {
	for _, c := range []struct {
		name   string
		reason wire.StartReason
		setup  func(t *testing.T, r *hRig)
	}{
		{"PlanWithoutGateNoLaunch", wire.StartPlanMismatch, func(t *testing.T, r *hRig) { r.hcfg.build = dropGate }},
		{"DigestDisagreementRefused", wire.StartPlanMismatch, func(t *testing.T, r *hRig) {
			r.editReady = func(rdy *startwire.Ready) { rdy.Plan.Digest = strings.Repeat("1", 64) }
		}},
		{"SpecWithoutCanaryRefused", wire.StartSpecRefused, func(t *testing.T, r *hRig) {
			r.editReady = editSpec(t, func(s *assert.Spec) { s.LoopbackTCP = "127.0.0.1:1" })
		}},
		{"SpecWithOtherHolderPathsRefused", wire.StartSpecRefused, func(t *testing.T, r *hRig) {
			r.editReady = editSpec(t, func(s *assert.Spec) { s.HolderPaths = s.HolderPaths[1:] })
		}},
		{"SpecSeccompNotThePinsRefused", wire.StartSpecRefused, func(t *testing.T, r *hRig) {
			// Assertion 5's outside half reads the expectation from the spec.
			r.editReady = editSpec(t, func(s *assert.Spec) { s.SeccompExpected = !s.SeccompExpected })
		}},
		{"OldBwrapLineRefused", wire.StartStarterRefused, func(t *testing.T, r *hRig) {
			r.editReady = func(rdy *startwire.Ready) { rdy.Versions.Bwrap = "bubblewrap 0.4.0" }
		}},
		{"NoLockRefused", wire.StartStarterRefused, func(t *testing.T, r *hRig) { r.editReady = func(rdy *startwire.Ready) { rdy.LockHeld = false } }},
		{"StarterGoneRefuses", wire.StartWorkloadSilent, func(t *testing.T, r *hRig) { r.starterGone = true }},
		{"NoStarterRefuses", wire.StartWorkloadSilent, func(t *testing.T, r *hRig) { r.noStarter = true; r.clock.fire(starterLimit) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newHRig(t)
			c.setup(t, r)
			_, err := r.run()
			r.refusedWith(err, c.reason, false)
			if c.name == "PlanWithoutGateNoLaunch" && len(r.phases()) != 1 {
				t.Errorf("phases %v: a connection was served", r.phases())
			}
		})
	}
	t.Run("RefusalCarriesNoPeerText", func(t *testing.T) {
		const mark = "zqmark"
		for _, setup := range []func(r *hRig){
			func(r *hRig) {
				r.endInstead = &startwire.End{V: startwire.Version, Code: startwire.CodeCheckFailed, Step: "check", Detail: mark}
			},
			func(r *hRig) {
				r.editReady = func(rdy *startwire.Ready) {
					rdy.Notes, rdy.Versions.Pasta, rdy.LockHeld = []string{mark}, "pasta "+mark, false
				}
			},
		} {
			r := newHRig(t)
			setup(r)
			_, err := r.run()
			r.refusedWith(err, wire.StartStarterRefused, false)
			text := err.Error()
			for _, s := range r.status.set {
				text += string(s.Phase) + string(s.Reason)
			}
			var me *ManagedError
			errors.As(err, &me)
			if strings.Contains(text, mark) || strings.Contains(me.Err.Error(), mark) {
				t.Errorf("the refusal carries the peer's text: %s", text)
			}
		}
	})
}
