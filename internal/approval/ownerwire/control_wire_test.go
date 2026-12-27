package ownerwire

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/approval/record"
)

// The seat's own types of seat.control, copied by hand from package seatlink
// (control.go and controldecide.go), which this package does not import: a
// result the gate encodes must decode into them with unknown fields refused,
// as the seat reads it.
type (
	seatCtlStateResult struct {
		Desks []struct {
			Principal string `json:"principal"`
			Account   string `json:"account"`
			Locked    bool   `json:"locked"`
			BrakeOff  bool   `json:"brake_off"`
			Window    *struct {
				Epoch      int    `json:"epoch"`
				Opened     string `json:"opened"`
				Leads      int    `json:"leads"`
				Operations int    `json:"operations"`
			} `json:"window"`
		} `json:"desks"`
		Pending []struct {
			ID        string `json:"id"`
			Kind      string `json:"kind"`
			Code      string `json:"code"`
			Principal string `json:"principal"`
			Asked     string `json:"asked"`
			ExpiresAt string `json:"expires_at"`
		} `json:"pending"`
		Credentials []struct {
			ID     string `json:"id"`
			Kind   string `json:"kind"`
			Paired string `json:"paired"`
			New    bool   `json:"new"`
		} `json:"credentials"`
	}
	seatCtlShowResult struct {
		Card      []byte `json:"card"`
		SHA256    string `json:"sha256"`
		ExpiresAt string `json:"expires_at"`
		State     string `json:"state"`
	}
	seatCtlActResult struct {
		Card string `json:"card"`
	}
	seatCtlChallengeResult struct {
		ChallengeID string `json:"challenge_id"`
		Challenge   []byte `json:"challenge"`
		Nonce       []byte `json:"nonce"`
		ExpiresAt   string `json:"expires_at"`
	}
	seatCtlDecideResult struct {
		State string `json:"state"`
		Line  string `json:"line"`
	}
)

// seatReads decodes b as the seat's standard decoder does, unknown fields
// refused.
func seatReads(b []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

const (
	controlDisplayID = "0123456789abcdef"
	ctlCard          = "cc-0123456789abcdef0123456789abcdef"
	ctlDigest        = "5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d"
	ctlCred          = "0011223344556677"
	ctlChalID        = "8899aabbccddeeff"
	ctlTime          = "2026-11-28T10:42:07Z"
	ctlLater         = "2026-11-28T10:47:07Z"
)

// ctlAssertion is an assertion of the wire's lengths, and its JSON.
func ctlAssertion() (Assertion, string) {
	a := Assertion{CredentialID: bytes.Repeat([]byte{1}, 16), AuthenticatorData: bytes.Repeat([]byte{2}, 37),
		ClientDataJSON: []byte(`{}`), Signature: bytes.Repeat([]byte{3}, 8)}
	return a, `{"authenticator_data":"AgICAgICAgICAgICAgICAgICAgICAgICAgICAgICAgICAgICAg==","client_data_json":"e30=","credential_id":"AQEBAQEBAQEBAQEBAQEBAQ==","signature":"AwMDAwMDAwM="}`
}

func TestControlWire(t *testing.T) {
	assertion, assertionJSON := ctlAssertion()

	t.Run("EachVerbStrict", func(t *testing.T) {
		// The params: the seat's form (json.Marshal of its types, in the
		// order of their fields, an act's epoch written 0), the value read,
		// and the canonical form this package writes.
		for _, tc := range []struct {
			seat, canon string
			want        SeatControlParams
		}{
			{`{"verb":"state"}`, `{"verb":"state"}`, SeatControlParams{Verb: "state"}},
			{`{"verb":"show","card":"` + ctlCard + `"}`, `{"card":"` + ctlCard + `","verb":"show"}`, SeatControlParams{Verb: "show", Card: ctlCard}},
			{`{"verb":"act","credential":"` + controlDisplayID + `","act":"lock","principal":"desk:owner","epoch":0}`, `{"act":"lock","credential":"` + controlDisplayID + `","principal":"desk:owner","verb":"act"}`,
				SeatControlParams{Verb: "act", Credential: controlDisplayID, Act: "lock", Principal: "desk:owner"}},
			{`{"verb":"act","credential":"` + controlDisplayID + `","act":"close","principal":"desk:owner","epoch":3}`, `{"act":"close","credential":"` + controlDisplayID + `","epoch":3,"principal":"desk:owner","verb":"act"}`,
				SeatControlParams{Verb: "act", Credential: controlDisplayID, Act: "close", Principal: "desk:owner", Epoch: 3}},
			{`{"verb":"challenge","card":"` + ctlCard + `","card_sha256":"` + ctlDigest + `","decision":"approve","credential":"` + ctlCred + `"}`,
				`{"card":"` + ctlCard + `","card_sha256":"` + ctlDigest + `","credential":"` + ctlCred + `","decision":"approve","verb":"challenge"}`,
				SeatControlParams{Verb: "challenge", Card: ctlCard, CardSHA256: ctlDigest, Decision: "approve", Credential: ctlCred}},
			{`{"verb":"decide","challenge_id":"` + ctlChalID + `","card":"` + ctlCard + `","card_sha256":"` + ctlDigest + `","decision":"deny","assertion":` + assertionJSON + `}`,
				`{"assertion":` + assertionJSON + `,"card":"` + ctlCard + `","card_sha256":"` + ctlDigest + `","challenge_id":"` + ctlChalID + `","decision":"deny","verb":"decide"}`,
				SeatControlParams{Verb: "decide", ChallengeID: ctlChalID, Card: ctlCard, CardSHA256: ctlDigest, Decision: "deny", Assertion: assertion}},
			{`{"verb":"notices","after":7}`, `{"after":7,"verb":"notices"}`, SeatControlParams{Verb: "notices", After: 7}},
			{`{"verb":"notices"}`, `{"verb":"notices"}`, SeatControlParams{Verb: "notices"}},
		} {
			got, err := DecodeSeatControlParams([]byte(tc.seat))
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Errorf("%s: %+v %v", tc.seat, got, err)
				continue
			}
			out, err := EncodeSeatControlParams(got)
			if err != nil || string(out) != tc.canon {
				t.Errorf("%s: encoded %s %v", tc.seat, out, err)
			}
			again, err := DecodeSeatControlParams(out)
			if err != nil || !reflect.DeepEqual(again, tc.want) {
				t.Errorf("%s: read again %+v %v", tc.seat, again, err)
			}
		}

		// The results: the value, the canonical form written by hand from
		// the seat's field names, and the seat's own type it must decode into.
		card := []byte(`{"id":"` + ctlCard + `"}`)
		for _, tc := range []struct {
			r     SeatControlResult
			canon string
			seat  any
		}{
			{SeatControlResult{Verb: "state", State: &SeatControlState{
				Desks: []ControlDesk{
					{Principal: "desk:owner", Account: "ataniq-desk-owner", Window: &ControlWindow{Epoch: 3, Opened: ctlTime, Leads: 2, Operations: 7}},
					{Principal: "desk:other", Account: "ataniq_desk", Locked: true, BrakeOff: true},
				},
				Pending:     []ControlPending{{ID: ctlCard, Kind: "window", Code: "K7Q-4MZ", Principal: "desk:owner", Asked: ctlTime, ExpiresAt: ctlLater}},
				Credentials: []ControlCredential{{ID: ctlCred, Kind: "passkey", Paired: ctlTime, New: true}},
			}}, `{"credentials":[{"id":"` + ctlCred + `","kind":"passkey","new":true,"paired":"` + ctlTime + `"}],` +
				`"desks":[{"account":"ataniq-desk-owner","brake_off":false,"locked":false,"principal":"desk:owner","window":{"epoch":3,"leads":2,"opened":"` + ctlTime + `","operations":7}},` +
				`{"account":"ataniq_desk","brake_off":true,"locked":true,"principal":"desk:other"}],` +
				`"pending":[{"asked":"` + ctlTime + `","code":"K7Q-4MZ","expires_at":"` + ctlLater + `","id":"` + ctlCard + `","kind":"window","principal":"desk:owner"}]}`,
				&seatCtlStateResult{}},
			{SeatControlResult{Verb: "state", State: &SeatControlState{}}, `{"credentials":[],"desks":[],"pending":[]}`, &seatCtlStateResult{}},
			{SeatControlResult{Verb: "show", Shown: &SeatControlShown{Card: card, SHA256: sha(card), ExpiresAt: ctlLater, State: "pending"}},
				`{"card":"eyJpZCI6ImNjLTAxMjM0NTY3ODlhYmNkZWYwMTIzNDU2Nzg5YWJjZGVmIn0=","expires_at":"` + ctlLater + `","sha256":"` + sha(card) + `","state":"pending"}`,
				&seatCtlShowResult{}},
			{SeatControlResult{Verb: "act", Acted: &SeatControlActed{}}, `{"card":""}`, &seatCtlActResult{}},
			{SeatControlResult{Verb: "act", Acted: &SeatControlActed{Card: ctlCard}}, `{"card":"` + ctlCard + `"}`, &seatCtlActResult{}},
			{SeatControlResult{Verb: "challenge", Challenge: &SeatControlChallenge{ChallengeID: ctlChalID, Challenge: bytes.Repeat([]byte{4}, 32), Nonce: bytes.Repeat([]byte{5}, 32), ExpiresAt: ctlLater}},
				`{"challenge":"BAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQ=","challenge_id":"` + ctlChalID + `","expires_at":"` + ctlLater + `","nonce":"BQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQU="}`,
				&seatCtlChallengeResult{}},
			{SeatControlResult{Verb: "decide", Decided: &SeatControlDecided{State: "approved", Line: "window opened for 2 leads"}},
				`{"line":"window opened for 2 leads","state":"approved"}`, &seatCtlDecideResult{}},
			{SeatControlResult{Verb: "notices", Notices: &SeatControlNotices{Notices: []ControlNotice{
				{Seq: 1, Kind: "brake", Principal: "desk:owner", At: ctlTime, Project: "tools", Role: "lead"},
				{Seq: 2, Kind: "second-connection", Principal: "desk:owner", At: ctlLater},
			}, Dropped: 1}},
				`{"dropped":1,"notices":[{"at":"` + ctlTime + `","kind":"brake","principal":"desk:owner","project":"tools","role":"lead","seq":1},` +
					`{"at":"` + ctlLater + `","kind":"second-connection","principal":"desk:owner","seq":2}]}`, nil},
		} {
			out, err := EncodeSeatControlResult(tc.r)
			if err != nil || string(out) != tc.canon {
				t.Errorf("%s: encoded %s %v", tc.r.Verb, out, err)
				continue
			}
			back, err := DecodeSeatControlResult(tc.r.Verb, out)
			if err != nil {
				t.Errorf("%s: read again: %v", tc.r.Verb, err)
			} else if again, err := EncodeSeatControlResult(back); err != nil || string(again) != tc.canon {
				t.Errorf("%s: round trip %s %v", tc.r.Verb, again, err)
			}
			if tc.seat != nil {
				if err := seatReads(out, tc.seat); err != nil {
					t.Errorf("%s: the seat's type does not read %s: %v", tc.r.Verb, out, err)
				}
			}
		}
	})

	t.Run("UnknownVerbRefused", func(t *testing.T) {
		for _, p := range []string{`{"verb":"send"}`, `{"verb":"decide-all"}`, `{"verb":""}`, `{"verb":"STATE"}`, `{}`} {
			if _, err := DecodeSeatControlParams([]byte(p)); err == nil {
				t.Errorf("%s was read", p)
			}
		}
		if _, err := EncodeSeatControlParams(SeatControlParams{Verb: "grant"}); err == nil {
			t.Error("a verb that is not one was written")
		}
		if _, err := DecodeSeatControlResult("grant", []byte(`{"card":""}`)); err == nil {
			t.Error("a result of a verb that is not one was read")
		}
		if _, err := EncodeSeatControlResult(SeatControlResult{Verb: "grant", Acted: &SeatControlActed{}}); err == nil {
			t.Error("a result of a verb that is not one was written")
		}
	})

	t.Run("UnknownFieldRefused", func(t *testing.T) {
		for _, p := range []string{
			`{"verb":"state","x":1}`,
			`{"verb":"state","verb":"state"}`,
			`{"verb":"state","card":"` + ctlCard + `"}`,
			`{"verb":"show","card":"` + ctlCard + `","principal":"desk:owner"}`,
			`{"verb":"show","card":"ap-feature-x"}`,
			`{"verb":"act","credential":"` + controlDisplayID + `","act":"lock","principal":"desk:owner","epoch":2}`,
			`{"verb":"act","credential":"` + controlDisplayID + `","act":"close","principal":"desk:owner","epoch":0}`,
			`{"verb":"act","credential":"` + controlDisplayID + `","act":"open","principal":"desk:owner"}`,
			`{"verb":"act","credential":"` + controlDisplayID + `","act":"lock","principal":"Desk:Owner"}`,
			`{"verb":"act","credential":"` + controlDisplayID + `","act":"lock","principal":"desk:owner","card":"` + ctlCard + `"}`,
			`{"verb":"challenge","card":"` + ctlCard + `","card_sha256":"` + ctlDigest + `","decision":"approve","credential":"xyz"}`,
			`{"verb":"challenge","card":"` + ctlCard + `","card_sha256":"` + ctlDigest + `","decision":"approve","credential":"` + ctlCred + `","challenge_id":"` + ctlChalID + `"}`,
			`{"verb":"decide","challenge_id":"zz","card":"` + ctlCard + `","card_sha256":"` + ctlDigest + `","decision":"deny","assertion":` + assertionJSON + `}`,
			`{"verb":"decide","challenge_id":"` + ctlChalID + `","card":"` + ctlCard + `","card_sha256":"` + ctlDigest + `","decision":"deny"}`,
			`{"verb":"decide","challenge_id":"` + ctlChalID + `","card":"` + ctlCard + `","card_sha256":"` + ctlDigest + `","decision":"deny","assertion":` + assertionJSON + `,"credential":"` + ctlCred + `"}`,
			`{"verb":"notices","after":-1}`,
			`{"verb":"notices","after":1.5}`,
			`{"verb":"notices","after":null}`,
			// A member of another verb written as its zero value is still
			// given: presence, not the value, decides.
			`{"verb":"state","epoch":0}`,
			`{"verb":"state","after":0}`,
			`{"verb":"show","card":"` + ctlCard + `","epoch":0}`,
			`{"verb":"show","card":"` + ctlCard + `","after":0}`,
			`{"verb":"act","credential":"` + controlDisplayID + `","act":"lock","principal":"desk:owner","after":0}`,
			`{"verb":"act","credential":"` + controlDisplayID + `","act":"close","principal":"desk:owner","epoch":3,"after":0}`,
			`{"verb":"notices","epoch":0}`,
			`{"verb":"challenge","card":"` + ctlCard + `","card_sha256":"` + ctlDigest + `","decision":"approve","credential":"` + ctlCred + `","epoch":0}`,
			`{"verb":"challenge","card":"` + ctlCard + `","card_sha256":"` + ctlDigest + `","decision":"approve","credential":"` + ctlCred + `","after":0}`,
		} {
			if _, err := DecodeSeatControlParams([]byte(p)); err == nil {
				t.Errorf("%s was read", p)
			}
		}
		for verb, r := range map[string]string{
			"act":    `{"card":"","x":1}`,
			"decide": `{"line":"ok","state":"approved","state":"denied"}`,
			"state":  `{"desks":[],"pending":[],"credentials":[],"more":true}`,
		} {
			if _, err := DecodeSeatControlResult(verb, []byte(r)); err == nil {
				t.Errorf("%s %s was read", verb, r)
			}
		}
	})

	t.Run("KeyAdd", func(t *testing.T) {
		p := ControlPending{ID: ctlCard, Kind: "key-add", Code: "P8A-6HJ", Asked: ctlTime, ExpiresAt: ctlLater}
		r := SeatControlResult{Verb: "state", State: &SeatControlState{Desks: []ControlDesk{}, Credentials: []ControlCredential{}, Pending: []ControlPending{p}}}
		b, err := EncodeSeatControlResult(r)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := DecodeSeatControlResult("state", b); err != nil || got.State.Pending[0] != p {
			t.Fatalf("key-add state: %s (%v)", b, err)
		}
		for _, bad := range []string{strings.Replace(string(b), `"principal":""`, `"principal":"desk:owner"`, 1),
			strings.Replace(string(b), "key-add", "key-ad", 1)} {
			if _, err := DecodeSeatControlResult("state", []byte(bad)); err == nil {
				t.Errorf("accepted %s", bad)
			}
		}
		if _, err := DecodeSeatControlParams([]byte(`{"verb":"act","credential":"` + ctlCred + `","act":"key-add","principal":"desk:owner"}`)); err == nil {
			t.Fatal("a seat act could request an add")
		}
	})

	// A waiting card goes with its own short code or the state is not
	// written, nor read: the daemon holds no card without one.
	t.Run("PendingCode", func(t *testing.T) {
		state := func(code string) SeatControlResult {
			return SeatControlResult{Verb: "state", State: &SeatControlState{Pending: []ControlPending{{ID: ctlCard, Kind: "window", Code: code,
				Principal: "desk:owner", Asked: ctlTime, ExpiresAt: ctlLater}}}}
		}
		good, err := EncodeSeatControlResult(state("0AZ-9YV"))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := DecodeSeatControlResult("state", good); err != nil || got.State.Pending[0].Code != "0AZ-9YV" {
			t.Fatalf("read again: %+v %v", got, err)
		}
		for _, code := range []string{"", "K7Q4MZ", "K7Q-4M", "K7Q-4MZ1", "K7Q4-MZ", "k7q-4mz", "I7Q-4MZ", "K7L-4MZ", "K7Q-OMZ", "K7Q-4MU", "K7Q-4M ", "K7Q-4\u00c4"} {
			if out, err := EncodeSeatControlResult(state(code)); err == nil {
				t.Errorf("the code %q was written: %s", code, out)
			}
			if _, err := DecodeSeatControlResult("state", []byte(strings.Replace(string(good), "0AZ-9YV", code, 1))); err == nil {
				t.Errorf("the code %q was read", code)
			}
		}
		if _, err := DecodeSeatControlResult("state", []byte(strings.Replace(string(good), `"code":"0AZ-9YV",`, "", 1))); err == nil {
			t.Error("a waiting card with no code was read")
		}
	})

	t.Run("ResultsWithinSeatCaps", func(t *testing.T) {
		desk := ControlDesk{Principal: "desk:owner", Account: "ataniq-desk-owner"}
		pending := ControlPending{ID: ctlCard, Kind: "window", Code: "K7Q-4MZ", Principal: "desk:owner", Asked: ctlTime, ExpiresAt: ctlLater}
		cred := ControlCredential{ID: ctlCred, Kind: "passkey", Paired: ctlTime}
		state := func(d, p, c int) SeatControlResult {
			return SeatControlResult{Verb: "state", State: &SeatControlState{
				Desks: slices.Repeat([]ControlDesk{desk}, d), Pending: slices.Repeat([]ControlPending{pending}, p),
				Credentials: slices.Repeat([]ControlCredential{cred}, c)}}
		}
		if _, err := EncodeSeatControlResult(state(8, 16, 16)); err != nil {
			t.Fatalf("a state at the caps: %v", err)
		}
		decided := func(state, line string) SeatControlResult {
			return SeatControlResult{Verb: "decide", Decided: &SeatControlDecided{State: state, Line: line}}
		}
		if _, err := EncodeSeatControlResult(decided("approved", strings.Repeat("a", 1024))); err != nil {
			t.Fatalf("a line of 1024 bytes: %v", err)
		}
		bad := map[string]SeatControlResult{
			"9 desks":          state(9, 0, 0),
			"17 pending":       state(0, 17, 0),
			"17 credentials":   state(0, 0, 17),
			"a 1025-byte line": decided("approved", strings.Repeat("a", 1025)),
			"no line":          decided("approved", ""),
			"a bad word":       decided("Approved", "ok"),
			"a long word":      decided(strings.Repeat("a", 65), "ok"),
			"a bad kind": {Verb: "state", State: &SeatControlState{Pending: []ControlPending{{ID: ctlCard, Kind: "Window", Code: "K7Q-4MZ",
				Principal: "desk:owner", Asked: ctlTime, ExpiresAt: ctlLater}}}},
			"a bad principal": {Verb: "state", State: &SeatControlState{Desks: []ControlDesk{{Principal: "desk owner", Account: "a"}}}},
			"epoch 0":         {Verb: "state", State: &SeatControlState{Desks: []ControlDesk{{Principal: "desk:owner", Account: "a", Window: &ControlWindow{Opened: ctlTime}}}}},
			"a big count": {Verb: "state", State: &SeatControlState{Desks: []ControlDesk{{Principal: "desk:owner", Account: "a",
				Window: &ControlWindow{Epoch: 1, Opened: ctlTime, Operations: MaxControlCount + 1}}}}},
			"bytes not their digest": {Verb: "show", Shown: &SeatControlShown{Card: []byte(`{}`), SHA256: ctlDigest, ExpiresAt: ctlLater, State: "pending"}},
			"an act of no card":      {Verb: "act", Acted: &SeatControlActed{Card: "ap-x"}},
			"a short challenge":      {Verb: "challenge", Challenge: &SeatControlChallenge{ChallengeID: ctlChalID, Challenge: []byte{1}, Nonce: bytes.Repeat([]byte{5}, 32), ExpiresAt: ctlLater}},
			"33 notices": {Verb: "notices", Notices: &SeatControlNotices{Notices: func() []ControlNotice {
				var ns []ControlNotice
				for i := range 33 {
					ns = append(ns, ControlNotice{Seq: int64(i + 1), Kind: "brake", Principal: "desk:owner", At: ctlTime})
				}
				return ns
			}()}},
			"notices out of order": {Verb: "notices", Notices: &SeatControlNotices{Notices: []ControlNotice{
				{Seq: 2, Kind: "brake", Principal: "desk:owner", At: ctlTime}, {Seq: 1, Kind: "brake", Principal: "desk:owner", At: ctlTime}}}},
			"another member":   {Verb: "state", State: &SeatControlState{}, Acted: &SeatControlActed{}},
			"no member":        {Verb: "state"},
			"the wrong member": {Verb: "show", Acted: &SeatControlActed{}},
		}
		for name, r := range bad {
			if out, err := EncodeSeatControlResult(r); err == nil {
				t.Errorf("%s was written: %s", name, out)
			}
		}
	})

	t.Run("OpNotInGateOperations", func(t *testing.T) {
		if OpSeatControl != "seat.control" {
			t.Fatalf("OpSeatControl %q", OpSeatControl)
		}
		if slices.Contains(GateOperations(), OpSeatControl) || slices.Contains(Operations(), OpSeatControl) {
			t.Fatal("seat.control is listed among the operations of the socket or of the Qargi gate")
		}
	})
}

// sha is the digest of b.
func sha(b []byte) string { return record.Digest(b) }
