package activation

import (
	"crypto/ed25519"
	"errors"
	"strings"
	"testing"
)

// verifiedFixture is the fixture record as Verify returns it.
func verifiedFixture(t *testing.T) Verified {
	t.Helper()
	file := fixtureFile(t)
	return Verified{Record: fixtureRecord(), Digest: Digest(file), KeyID: "SHA256:fixture"}
}

func wantDetail(t *testing.T, err error, reason Reason, sentinel error, detail string) {
	t.Helper()
	wantRefused(t, err, reason)
	if !errors.Is(err, sentinel) {
		t.Fatalf("%v is not its sentinel", err)
	}
	if !strings.Contains(err.(*Error).Detail, detail) {
		t.Fatalf("detail %q does not name %q", err.(*Error).Detail, detail)
	}
}

func withWitness(r Record, change func(*Witness)) Witness {
	w := r.Witness
	change(&w)
	return w
}

func withHome(r Record, change func(*Home)) Home {
	h := r.Home
	change(&h)
	return h
}

func init() {
	register("EpochRollbackRefused", func(t *testing.T) {
		v := verifiedFixture(t) // epoch 3
		for _, c := range []struct {
			seen Seen
			ok   bool
		}{
			{Seen{}, true},
			{Seen{Epoch: 2, Digest: v.Digest}, true},
			{Seen{Epoch: 3, Digest: v.Digest}, true},
			{Seen{Epoch: 4}, false},
			{Seen{Epoch: 4, Digest: v.Digest}, false},
			{Seen{Epoch: 1 << 63}, false},
		} {
			err := v.CheckEpoch(c.seen)
			if c.ok != (err == nil) {
				t.Fatalf("seen %+v: %v", c.seen, err)
			}
			if err != nil {
				wantDetail(t, err, ReasonRollback, ErrRollback, "activation_epoch")
			}
		}
		// Seen 5 against records of epoch 4, 5 and 6.
		for epoch, ok := range map[uint64]bool{4: false, 5: true, 6: true} {
			w := v
			w.Record.ActivationEpoch = epoch
			if err := w.CheckEpoch(Seen{Epoch: 5, Digest: w.Digest}); ok != (err == nil) {
				t.Fatalf("seen 5, record %d: %v", epoch, err)
			}
		}
	})

	register("EpochStoredStateMalformedRefused", func(t *testing.T) {
		// A stored state that is not the zero value must be a whole one: an epoch
		// above 0 and the 64 lower-hex digest of the record that carried it. A
		// partial or malformed one is refused whatever the record's epoch, so two
		// records of one epoch can never both pass for want of a stored digest.
		v := verifiedFixture(t)
		v.Record.ActivationEpoch = 5
		good := Seen{Epoch: 5, Digest: v.Digest}
		if err := v.CheckEpoch(good); err != nil {
			t.Fatal(err)
		}
		for name, seen := range map[string]Seen{
			"epoch and no digest":      {Epoch: 5},
			"a lower epoch, no digest": {Epoch: 4},
			"a short digest":           {Epoch: 4, Digest: "x"},
			"an upper-case digest":     {Epoch: 4, Digest: strings.ToUpper(v.Digest)},
			"a long digest":            {Epoch: 4, Digest: v.Digest + "0"},
			"a digest, epoch zero":     {Digest: v.Digest},
			"a non-hex digest":         {Epoch: 5, Digest: strings.Repeat("g", 64)},
		} {
			t.Run(name, func(t *testing.T) {
				wantDetail(t, v.CheckEpoch(seen), ReasonRollback, ErrRollback, "stored")
			})
		}
	})

	register("EpochReuseRefused", func(t *testing.T) {
		v := verifiedFixture(t)
		v.Record.ActivationEpoch = 5
		err := v.CheckEpoch(Seen{Epoch: 5, Digest: strings.Repeat("a", 64)})
		wantDetail(t, err, ReasonRollback, ErrRollback, "epoch reused")
		if err := v.CheckEpoch(Seen{Epoch: 5, Digest: v.Digest}); err != nil {
			t.Fatal(err)
		}
	})

	register("PinsMismatchRefused", func(t *testing.T) {
		r := fixtureRecord()
		if err := r.CheckInstance(r.Instance.Authority, r.Instance.Incarnation); err != nil {
			t.Fatal(err)
		}
		if err := r.CheckHome(r.Home); err != nil {
			t.Fatal(err)
		}
		if err := r.CheckWitness(r.Witness); err != nil {
			t.Fatal(err)
		}
		key := seedKey(t, "witness-key.seed").Public().(ed25519.PublicKey)
		if got := WitnessKeySHA256(key); got != r.Witness.PublicKeySHA256 || got != witnessKeyHash {
			t.Fatalf("witness key hash %s", got)
		}
		more := func(s string) string { return s + "x" }
		for name, err := range map[string]error{
			"instance.authority":        r.CheckInstance(more(r.Instance.Authority), r.Instance.Incarnation),
			"instance.incarnation":      r.CheckInstance(r.Instance.Authority, more(r.Instance.Incarnation)),
			"home.key_id":               r.CheckHome(withHome(r, func(h *Home) { h.KeyID = more(h.KeyID) })),
			"home.ledger_id":            r.CheckHome(withHome(r, func(h *Home) { h.LedgerID = more(h.LedgerID) })),
			"home.store":                r.CheckHome(withHome(r, func(h *Home) { h.Store = more(h.Store) })),
			"home.incarnation":          r.CheckHome(withHome(r, func(h *Home) { h.Incarnation = more(h.Incarnation) })),
			"witness.slot.witness":      r.CheckWitness(withWitness(r, func(w *Witness) { w.Slot.Witness = more(w.Slot.Witness) })),
			"witness.slot.authority":    r.CheckWitness(withWitness(r, func(w *Witness) { w.Slot.Authority = more(w.Slot.Authority) })),
			"witness.slot.store":        r.CheckWitness(withWitness(r, func(w *Witness) { w.Slot.Store = more(w.Slot.Store) })),
			"witness.slot_epoch":        r.CheckWitness(withWitness(r, func(w *Witness) { w.SlotEpoch++ })),
			"witness.public_key_sha256": r.CheckWitness(withWitness(r, func(w *Witness) { w.PublicKeySHA256 = more(w.PublicKeySHA256) })),
		} {
			wantDetail(t, err, ReasonMismatch, ErrMismatch, name)
		}
		// The zero values of the caller are mismatches too.
		wantRefused(t, r.CheckInstance("", ""), ReasonMismatch)
		wantRefused(t, r.CheckHome(Home{}), ReasonMismatch)
		wantRefused(t, r.CheckWitness(Witness{}), ReasonMismatch)
	})

	register("ProjectOutsideScope", func(t *testing.T) {
		r := fixtureRecord()
		for _, s := range r.Scope {
			if err := r.CheckScope(s.Home, s.Project); err != nil {
				t.Fatal(err)
			}
		}
		for _, c := range []struct{ home, project string }{
			{r.Scope[2].Home, "alpha"}, // a listed project under another home
			{r.Scope[0].Home, "gamma"}, // another project under the listed home
			{r.Scope[0].Home, "alph"},
			{r.Scope[0].Home, "alphaa"},
			{r.Scope[0].Home, ""},
			{"", "alpha"},
			{"", ""},
			{strings.ToUpper(r.Scope[0].Home), "alpha"},
		} {
			wantDetail(t, r.CheckScope(c.home, c.project), ReasonOutOfScope, ErrOutOfScope, "scope")
		}
	})

	register("PhaseOneRefusesSend", func(t *testing.T) {
		r := fixtureRecord()
		for phase, allowed := range map[int][]Op{
			1: {OpView, OpStart, OpStop, OpBrake},
			2: {OpView, OpStart, OpStop, OpBrake, OpSend, OpInterrupt},
		} {
			r.Phase = phase
			for _, op := range []Op{OpView, OpStart, OpStop, OpBrake, OpSend, OpInterrupt} {
				ok := false
				for _, a := range allowed {
					ok = ok || a == op
				}
				err := r.CheckPhase(op)
				if ok != (err == nil) {
					t.Fatalf("phase %d, %s: %v", phase, op, err)
				}
				if err != nil {
					wantDetail(t, err, ReasonPhase, ErrPhase, "phase")
				}
			}
			for _, op := range []Op{"", "delete", "SEND", "send ", "views"} {
				wantRefused(t, r.CheckPhase(op), ReasonPhase)
			}
		}
		// A record that was not decoded has no valid phase, and allows nothing.
		r.Phase = 0
		wantRefused(t, r.CheckPhase(OpView), ReasonPhase)
	})

	register("BuildHashMismatch", func(t *testing.T) {
		b := fixtureRecord().Builds
		own := map[Executable]string{
			ExeAtaniqd: b.Ataniqd, ExeHolder: b.Holder, ExeLauncher: b.Launcher,
			ExeProbe: b.Probe, ExeHook: b.Hook, ExeHome: b.Home,
		}
		if len(own) != 6 || len(executables) != 6 {
			t.Fatal("expected six executables")
		}
		for exe, hash := range own {
			if err := b.Check(exe, hash); err != nil {
				t.Fatalf("%s: %v", exe, err)
			}
			for other, otherHash := range own {
				if other != exe {
					wantDetail(t, b.Check(exe, otherHash), ReasonBuildMismatch, ErrBuildMismatch, "builds."+string(exe))
				}
			}
			// An upper-case digest, a short one, a long one and an empty one.
			for _, bad := range []string{strings.ToUpper(hash), hash[1:], hash + "0", ""} {
				wantDetail(t, b.Check(exe, bad), ReasonBuildMismatch, ErrBuildMismatch, "builds."+string(exe))
			}
		}
		for _, exe := range []Executable{"", "release", "ataniq-console", "ATANIQD", "ataniqd "} {
			wantRefused(t, b.Check(exe, b.Ataniqd), ReasonBuildMismatch)
		}
	})
}
