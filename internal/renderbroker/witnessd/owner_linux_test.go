package witnessd

import (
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
		}, rbrecord.OwnerSignature},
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
			code, refused := rbstate.WitnessRefusalCode(err)
			if code != tc.want || (err == nil) != (tc.want == "") || refused != (tc.want != "") {
				t.Fatalf("prepare returned %v, want %q", err, tc.want)
			}
		})
	}
}
