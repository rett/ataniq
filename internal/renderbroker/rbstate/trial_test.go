package rbstate

import (
	"testing"

	"ataniq/internal/renderbroker/rbrecord"
)

// The trial tests launch on renv-a registered as a qualification-trial
// envelope (trialEnvelope), whose attempts the admission records with no
// qualification.

func TestTrial(t *testing.T) {
	t.Run("no zero-charge release", func(t *testing.T) {
		e := newAdmitEnv(t, trialEnvelope)
		e.m.transport.script(answered(402, `{"detail": "Insufficient credits"}`))
		r := e.provided(t, e.send(t, "att-1", "intent-1", nil, false), 1,
			rbrecord.ProviderRejectedBillingUnknown, "uncertain", "open")
		if r.Units.Reserved != 1 || r.Cumulative != (rbrecord.Counters{Calls: 1, ReservedOpen: 1}) {
			t.Fatalf("receipt %+v", r)
		}
		s, _ := e.m.docs(t)
		a := e.attempt(t, "att-1")
		if a.Qualification != nil || zeroChargeQualified(s, a) || a.Phase != PhaseUncertain || a.Reserved != 1 {
			t.Fatalf("attempt %+v", a)
		}
	})

	t.Run("no recovery poll", func(t *testing.T) {
		e := newAdmitEnv(t, trialEnvelope)
		timedOut(t, e, "job-1")
		n := e.m.transport
		n.script()
		want(t, e.unchanged(t, func() Answer { return e.b.Complete(e.pollHandle(t)) }), "error",
			rbrecord.TrialRecoveryUnqualified)
		sends(t, n)
	})

	t.Run("a trial settles on its first operation, after a pause too", func(t *testing.T) {
		e := newAdmitEnv(t, trialEnvelope)
		n := e.m.transport
		n.script(submitted("job-1"), ready("job-1", resultURL))
		n.suspend = true
		paused := e.send(t, "att-1", "intent-1", nil, false)
		if paused.Kind != "polling" || paused.Handle == nil {
			t.Fatalf("answer %+v", paused)
		}
		n.script(fetched("image/png", outputPNG))
		r := e.provided(t, e.b.Complete(*paused.Handle), 1, "", "settled", "open")
		sends(t, n, "fetch")
		if r.Units.Settled != 1 || r.Units.Reserved != 0 || r.Cumulative != (rbrecord.Counters{Calls: 1, Settled: 1}) {
			t.Fatalf("receipt %+v", r)
		}
	})

	t.Run("recovery needs the attempt's qualification", func(t *testing.T) {
		ordinary := &rbrecord.Envelope{Purpose: "ordinary"}
		trial := &rbrecord.Envelope{Purpose: "qualification-trial"}
		qualified := &Attempt{Qualification: ptr("sha256:q")}
		for _, tc := range []struct {
			name string
			env  *rbrecord.Envelope
			a    *Attempt
			code rbrecord.Code
		}{
			{"an ordinary attempt under a qualification", ordinary, qualified, ""},
			{"an attempt admitted with no qualification", ordinary, &Attempt{}, rbrecord.TrialRecoveryUnqualified},
			{"a trial attempt", trial, &Attempt{}, rbrecord.TrialRecoveryUnqualified},
			{"a trial attempt that names a qualification", trial, qualified, rbrecord.TrialRecoveryUnqualified},
		} {
			if got := trialRecovery(tc.env, tc.a); got != tc.code {
				t.Errorf("%s: %q, want %q", tc.name, got, tc.code)
			}
		}
	})
}
