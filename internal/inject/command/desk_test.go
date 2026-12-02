package command

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

// clock returns a function that gives a later time at each call.
func clock() func() time.Time {
	n := 0
	return func() time.Time { n++; return at(time.Duration(n) * time.Second) }
}

// deskScenario mixes desk sends and other commands: a desk send delivered, a
// supervisor command delivered, a desk message refused, and a desk send made
// uncertain, noted, dropped and noted again, which holds its queue.
func deskScenario(t *testing.T, r *deskRig, now func() time.Time) {
	t.Helper()
	m := r.m
	r.send(t, "d1", deskP, 1, leadA, Turn{}, now())
	mustSubmit(t, m, "m1", Supervisor(), leadA, now())
	bad := bind(deskP, 0, leadA, "d0")
	if _, err := m.SubmitDesk(deskMsg("d0", leadA), bad, now()); err == nil {
		t.Fatal("a binding with epoch 0 was admitted")
	}
	for _, id := range []string{"d1", "m1"} {
		d := mustBegin(t, m, leadA, now())
		if d.ID != id {
			t.Fatalf("dispatched %s, want %s", d.ID, id)
		}
		mustFence(t, m, id, WrittenPasteAndEnter, OutcomeSubmitted, now())
		if err := m.ConfirmDelivery(id, "file:"+id, now()); err != nil {
			t.Fatal(err)
		}
	}
	r.send(t, "d2", deskP, 1, leadB, Turn{}, now())
	mustBegin(t, m, leadB, now())
	mustFence(t, m, "d2", WrittenUnknown, OutcomeDied, now())
	if err := m.ConfirmDelivery("d2", "file:d2:1", now()); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Resolve(Resolution{ID: "d2", Decision: DecisionDrop, Operator: "alice", SeenLate: 1}, now()); err != nil {
		t.Fatal(err)
	}
	if err := m.ConfirmDelivery("d2", "file:d2:2", now()); err != nil {
		t.Fatal(err)
	}
	if err := m.ReleaseHold(leadB, "alice", seenOf(m, leadB), now()); err != nil {
		t.Fatal(err)
	}
	r.send(t, "d3", deskP, 1, leadA, Turn{}, now())
	r.holdAll(t, deskP, 1, "", ReasonConnectionEnded, now(), "d3")
	r.mustRelease(t, "d3", "d3r", bind(deskP, 2, leadA, "d3r"), now())
}

// isDeskID tells the desk sends of the scenarios by their ids.
func isDeskID(id string) bool { return strings.HasPrefix(id, "d") }

func init() {
	n4("DeskRecordsAreFormTwo", func(t *testing.T) {
		r := newDesk(t)
		deskScenario(t, r, clock())
		desk, other := 0, 0
		for _, rec := range r.j.recs {
			switch {
			case isDeskID(rec.ID):
				desk++
				if rec.V != 2 || rec.Text != "" {
					t.Errorf("desk record %+v", rec)
				}
				if (rec.Desk != nil) != (rec.From == "" && rec.To == StateAccepted || rec.Type == RecordHeldRelease) {
					t.Errorf("desk member on %+v", rec)
				}
			default:
				other++
				if rec.V != 0 || rec.Desk != nil {
					t.Errorf("record %+v", rec)
				}
			}
		}
		if desk < 12 || other < 6 {
			t.Fatalf("%d desk and %d other records", desk, other)
		}
	})

	n4("PlainRestoreRefusesDeskJournal", func(t *testing.T) {
		r := newDesk(t)
		mustSubmit(t, r.m, "m1", Supervisor(), leadA, at(0))
		r.send(t, "d1", deskP, 1, leadA, Turn{}, at(time.Second))
		_, err := Restore(testLimits(), &fakeJournal{}, r.j.recs, at(time.Hour))
		var re *RestoreError
		if !errors.As(err, &re) || re.Seq != 3 || !strings.Contains(err.Error(), "RestoreDesk") {
			t.Fatalf("Restore: %v", err)
		}
		m, j := newTest(t)
		for name, call := range deskCalls(m) {
			if err := call(); !errors.Is(err, ErrNoDesk) {
				t.Errorf("%s on a machine from New: %v", name, err)
			}
		}
		if len(j.recs) != 0 {
			t.Fatalf("desk calls wrote %d records", len(j.recs))
		}
	})

	n4("DeskRateKeyedByPrincipal", func(t *testing.T) {
		r := newDesk(t)
		now := at(0)
		for i := 0; i < 6; i++ {
			mustSubmit(t, r.m, "a"+strconv.Itoa(i), Daemon(), SupervisorTarget(), now)
		}
		for i := 0; i < 6; i++ {
			r.send(t, "d"+strconv.Itoa(i), deskP, 1, leadA, Turn{}, now)
		}
		_, err := r.m.SubmitDesk(deskMsg("d6", leadA), bind(deskP, 1, leadA, "d6"), now)
		wantRefusal(t, err, ReasonRate)
		_, err = r.m.Submit(msg("a6", Daemon(), SupervisorTarget()), now)
		wantRefusal(t, err, ReasonRate)
		for i := 0; i < 6; i++ {
			r.send(t, "e"+strconv.Itoa(i), otherP, 1, leadB, Turn{}, now)
		}
		r.send(t, "d7", deskP, 1, leadA, Turn{}, now.Add(time.Minute))
	})

	n4("BadBindingRefusedAtAdmission", func(t *testing.T) {
		long := strings.Repeat("x", 257)
		for name, mod := range map[string]func(*DeskBinding){
			"empty issuer":        func(b *DeskBinding) { b.Principal.Issuer = "" },
			"issuer with a space": func(b *DeskBinding) { b.Principal.Issuer = "a b" },
			"client with a quote": func(b *DeskBinding) { b.Principal.ClientID = `a"b` },
			"long client":         func(b *DeskBinding) { b.Principal.ClientID = long },
			"epoch 0":             func(b *DeskBinding) { b.Epoch = 0 },
			"empty target":        func(b *DeskBinding) { b.Target = "" },
			"launch backslash":    func(b *DeskBinding) { b.Launch = `l\1` },
			"long launch":         func(b *DeskBinding) { b.Launch = long },
			"empty session":       func(b *DeskBinding) { b.BoundSession = "" },
			"session with a tab":  func(b *DeskBinding) { b.BoundSession = "7:\tk" },
			"upper admission ID":  func(b *DeskBinding) { b.AdmissionID = strings.ToUpper(b.AdmissionID) + "" },
			"short admission ID":  func(b *DeskBinding) { b.AdmissionID = b.AdmissionID[:31] },
			"text as admission":   func(b *DeskBinding) { b.AdmissionID = "held text sk-secret" },
		} {
			r := newDesk(t)
			b := bind(deskP, 1, leadA, "d1")
			b.AdmissionID = "0123456789abcdef0123456789abcdef"
			mod(&b)
			_, err := r.m.SubmitDesk(deskMsg("d1", leadA), b, at(0))
			ref := asRefusal(t, err)
			if ref.Reason != ReasonBadBinding {
				t.Errorf("%s: refused %s (%s)", name, ref.Reason, ref.Detail)
			}
			if len(r.j.recs) != 1 {
				t.Fatalf("%s: %d records", name, len(r.j.recs))
			}
			rec := r.j.recs[0]
			if rec.V != 2 || rec.Desk != nil || rec.To != StateRefused || rec.Reason != ReasonBadBinding {
				t.Errorf("%s: refusal record %+v", name, rec)
			}
			// The detail, in the record and in the error, names the members
			// that are valid and never copies one that is not.
			for _, detail := range []string{rec.Detail, ref.Detail, ref.Error()} {
				p := b.Principal
				valid := journalSafe(p.Issuer, maxDeskField) && journalSafe(p.ClientID, maxDeskField)
				if valid != strings.Contains(detail, p.String()) {
					t.Errorf("%s: detail %q and the principal", name, detail)
				}
				for _, member := range []string{p.Issuer, p.ClientID} {
					if !journalSafe(member, maxDeskField) && member != "" && strings.Contains(detail, member) {
						t.Errorf("%s: detail %q copies the principal member %q", name, detail, member)
					}
				}
				if lowerHex(b.AdmissionID, 32) != strings.Contains(detail, "admission "+b.AdmissionID) {
					t.Errorf("%s: detail %q and the admission ID", name, detail)
				}
				for _, bad := range []string{"sk-secret", "held text"} {
					if strings.Contains(detail, bad) {
						t.Errorf("%s: detail %q copies the admission ID", name, detail)
					}
				}
				if !strings.Contains(detail, "not valid") {
					t.Errorf("%s: detail %q does not say what is wrong", name, detail)
				}
			}
			if len(r.m.View().Targets) != 0 || len(r.texts.m) != 0 || len(r.texts.calls) != 0 {
				t.Errorf("%s: something was queued or stored", name)
			}
		}
		r := newDesk(t)
		m := deskMsg("d1", leadA)
		m.From = Supervisor()
		_, err := r.m.SubmitDesk(m, bind(deskP, 1, leadA, "d1"), at(0))
		wantRefusal(t, err, ReasonEdge)
		if rec := r.j.recs[0]; rec.V != 2 || rec.Reason != ReasonEdge {
			t.Errorf("refusal record %+v", rec)
		}
	})

	n4("TextStoreFailureAdmitsNothing", func(t *testing.T) {
		r := newDesk(t)
		r.texts.putErr = errStore
		if _, err := r.m.SubmitDesk(deskMsg("d1", leadA), bind(deskP, 1, leadA, "d1"), at(0)); !errors.Is(err, errStore) {
			t.Fatalf("SubmitDesk with a failing store: %v", err)
		}
		if len(r.j.recs) != 0 || len(r.m.View().Targets) != 0 {
			t.Fatal("a failed store admitted something")
		}
		r.texts.putErr = nil
		r.j.failNext = true
		_, err := r.m.SubmitDesk(deskMsg("d1", leadA), bind(deskP, 1, leadA, "d1"), at(0))
		wantJournalError(t, err)
		if _, ok := r.texts.m["d1"]; ok || len(r.m.View().Targets) != 0 {
			t.Fatal("the text of a send whose record failed is still stored")
		}
		r.send(t, "d1", deskP, 1, leadA, Turn{}, at(time.Second))
	})
}

// deskCalls are the desk calls of a machine, for a machine without parts.
func deskCalls(m *Machine) map[string]func() error {
	return map[string]func() error{
		"SubmitDesk": func() error {
			_, err := m.SubmitDesk(deskMsg("d1", leadA), bind(deskP, 1, leadA, "d1"), at(0))
			return err
		},
		"HoldSends":   func() error { _, err := m.HoldSends(deskP, 1, "", ReasonWindowClosed, at(0)); return err },
		"DropHeld":    func() error { return m.DropHeld("d1", deskP, "alice", at(0)) },
		"HeldText":    func() error { _, err := m.HeldText("d1", deskP, at(0)); return err },
		"ObserveTurn": func() error { return m.ObserveTurn(leadA, "launch-a-1", TurnStarted) },
		"ReleaseHeld": func() error {
			_, err := m.ReleaseHeld(Release{ID: "d1", NewID: "d1r", Operator: "alice", Binding: bind(deskP, 2, leadA, "d1r")}, at(0))
			return err
		},
	}
}
