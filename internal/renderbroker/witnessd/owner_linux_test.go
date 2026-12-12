package witnessd

import (
	"errors"
	"testing"

	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbstate"
)

func TestWitnessRegistrationProof(t *testing.T) {
	const id = "renv-new"
	for _, tc := range []struct {
		name string
		edit func(*rbstate.WitnessEntry, *rbstate.Evidence)
		want rbrecord.Code
	}{
		{"valid", func(*rbstate.WitnessEntry, *rbstate.Evidence) {}, ""},
		{"missing envelope", func(_ *rbstate.WitnessEntry, ev *rbstate.Evidence) {
			ev.Registration = nil
		}, CodeHistory},
		{"different witnessed configuration", func(_ *rbstate.WitnessEntry, ev *rbstate.Evidence) {
			ev.Registration.Config.Version += "x"
		}, rbrecord.StoreStale},
		{"another accepting pin", func(entry *rbstate.WitnessEntry, _ *rbstate.Evidence) {
			entry.OwnerPin = pinFor(fixtureKey)
		}, rbrecord.StoreStale},
		{"different envelope digest", func(entry *rbstate.WitnessEntry, _ *rbstate.Evidence) {
			entry.Current.Digest = hash("other envelope")
		}, rbrecord.StoreStale},
		{"spent at registration", func(entry *rbstate.WitnessEntry, _ *rbstate.Evidence) {
			entry.Current.Counters.Calls++
		}, rbrecord.StoreStale},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := genesis()
			sum := summary(0, false)
			ev := registrationEvidence(t, id, sum, "", nil)
			next := base.with(id, &rbstate.WitnessEntry{Current: sum}).doc()
			tc.edit(next.Envelopes[id], &ev)
			doc, err := next.Encode()
			if err != nil {
				t.Fatal(err)
			}
			body, err := encodeRequest(request{Kind: KindPrepare, Witness: doc, Evidence: ev})
			if err != nil {
				t.Fatal(err)
			}
			req, err := decodeRequest(body)
			if err != nil {
				t.Fatal(err)
			}
			err = CheckPrepare(base.doc(), next, fixtureKey.public(), req.Evidence)
			if err != nil {
				// The broker must receive the same definitive refusal over IPC.
				_, err = decodeReply(encodeRefusal(codeOf(err)))
			}
			if tc.want == CodeHistory {
				if _, refused := rbstate.WitnessRefusalCode(err); !errors.Is(err, ErrHistory) || refused {
					t.Fatalf("prepare without registration evidence returned %v, want plain history failure", err)
				}
				return
			}
			code, refused := rbstate.WitnessRefusalCode(err)
			if code != tc.want || (err == nil) != (tc.want == "") || refused != (tc.want != "") {
				t.Fatalf("prepare returned %v, want %q", err, tc.want)
			}
		})
	}
}
func TestRegistrationUsesWitnessedPolicyDigest(t *testing.T) {
	const id = "renv-new"
	sum := summary(0, false)
	ev := registrationEvidence(t, id, sum, "", nil)
	current := genesis().doc()
	next := genesis().with(id, &rbstate.WitnessEntry{Current: sum}).doc()
	// Before a policy rotation the incoming pin has no authority.
	config := fixtureConfig()
	config.OwnerPin = *pinFor(newOwnerKey())
	prior, err := rbstate.PolicyOf(&rbstate.StoreDoc{Config: config})
	if err != nil {
		t.Fatal(err)
	}
	current.Policy.Config = prior.Config
	if code := checkRegistration(current, next, ev.Registration); code != rbrecord.StoreStale {
		t.Fatalf("registration before rotation: %q", code)
	}
	rotated := genesis().doc()
	if err := CheckPrepare(current, rotated, fixtureKey.public(), rbstate.Evidence{}); err != nil {
		t.Fatalf("policy update: %v", err)
	}
	if err := CheckPrepare(rotated, next, fixtureKey.public(), ev); err != nil {
		t.Fatalf("registration after rotation: %v", err)
	}
}
