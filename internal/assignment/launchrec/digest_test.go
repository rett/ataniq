package launchrec_test

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/assignment/wire"
	"ataniq/internal/homegate"
	"ataniq/internal/homegate/frame"
)

func bindBody(decision string) homegate.BindLaunchBody {
	return homegate.BindLaunchBody{
		RequestID:         fxHex("0a1b2c3d", 32),
		Key:               homegate.Raw(`{"home":"` + fxAuthority + `","project":"demo","role":"lead"}`),
		Head:              homegate.Raw(`{"binding_id":"bind-demo-1","generation":"4","key":{"home":"` + fxAuthority + `","project":"demo","role":"lead"},"phase":"confirmed","revision":"9","transfer_id":""}`),
		PublicDigest:      fxHex("1d2c3b4a", 64),
		Role:              fxLead,
		Decision:          homegate.Raw(decision),
		Unit:              homegate.Raw(`null`),
		ProfileDigest:     fxHex("b0b1b2b3", 64),
		BootID:            fxBoot,
		Supersedes:        homegate.Raw(`null`),
		RegistryLaunchSeq: frame.Counter(3),
	}
}

const seatDecision = `{"card_id":"cc-20261128-0001","card_sha256":"5c1d9e075c1d9e075c1d9e075c1d9e075c1d9e075c1d9e075c1d9e075c1d9e07","decided_at":"2026-11-28T10:45:01Z","kind":"seat-start"}`

func digestOf(t *testing.T, body []byte) string {
	t.Helper()
	d, err := launchrec.RequestDigest(body)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func init() {
	launchRecord("RequestDigestExcludesSeq", func(t *testing.T) {
		b := bindBody(seatDecision)
		bare, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		with := func(seq frame.Counter) []byte {
			raw, err := json.Marshal(homegate.BindLaunchRequest{Seq: seq, BindLaunchBody: b})
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(raw, []byte(`"seq":"`)) {
				t.Fatalf("the request has no seq: %s", raw)
			}
			return raw
		}
		want := digestOf(t, bare)
		if len(want) != 64 {
			t.Fatalf("digest %q", want)
		}
		if raw, _ := hex.DecodeString(want); len(raw) != 32 {
			t.Fatalf("digest %q is not 32 bytes of hex", want)
		}
		for _, seq := range []frame.Counter{1, 9, 0, 1 << 40} {
			if got := digestOf(t, with(seq)); got != want {
				t.Errorf("seq %d changes the digest", seq)
			}
		}
		// The member may be a string or a number in what arrived: it is dropped.
		for _, in := range []string{`{"seq":"1","a":1}`, `{"seq":"9","a":1}`, `{"seq":9,"a":1}`, `{"a":1}`, ` { "a" : 1 , "seq" : "x" } `, "{\"a\":1,\n\"seq\":\"1\"}"} {
			if got, err := launchrec.RequestDigest([]byte(in)); err != nil || got != digestOf(t, []byte(`{"a":1}`)) {
				t.Errorf("%q: %q, %v", in, got, err)
			}
		}
		// Another member, another digest.
		for name, change := range map[string]func(*homegate.BindLaunchBody){
			"request_id": func(b *homegate.BindLaunchBody) { b.RequestID = fxHex("1b2c3d4e", 32) },
			"role":       func(b *homegate.BindLaunchBody) { b.Role = "demo/coord/x" },
			"boot_id":    func(b *homegate.BindLaunchBody) { b.BootID = strings.Replace(fxBoot, "0f", "1f", 1) },
			"profile":    func(b *homegate.BindLaunchBody) { b.ProfileDigest = fxHex("c0c1c2c3", 64) },
			"head":       func(b *homegate.BindLaunchBody) { b.Head = homegate.Raw(`{"generation":"5"}`) },
			"unit":       func(b *homegate.BindLaunchBody) { b.Unit = homegate.Raw(`{"name":"x","tuple":"y"}`) },
			"supersedes": func(b *homegate.BindLaunchBody) { b.Supersedes = homegate.Raw(`{"role_epoch":"1"}`) },
			"parent":     func(b *homegate.BindLaunchBody) { b.Parent = homegate.Raw(`{"role_epoch":"1"}`) },
			"registry":   func(b *homegate.BindLaunchBody) { b.RegistryLaunchSeq = 4 },
		} {
			other := bindBody(seatDecision)
			change(&other)
			raw, err := json.Marshal(other)
			if err != nil {
				t.Fatal(err)
			}
			if digestOf(t, raw) == want {
				t.Errorf("a change of %s does not change the digest", name)
			}
		}
		// Re-spacing and re-ordering the same body gives the same digest.
		var members map[string]json.RawMessage
		if err := json.Unmarshal(with(5), &members); err != nil {
			t.Fatal(err)
		}
		var keys []string
		for k := range members {
			keys = append(keys, k)
		}
		for i := 0; i < len(keys); i++ { // a fixed, reversed order
			for j := i + 1; j < len(keys); j++ {
				if keys[i] < keys[j] {
					keys[i], keys[j] = keys[j], keys[i]
				}
			}
		}
		var respaced strings.Builder
		respaced.WriteString("{\n")
		for i, k := range keys {
			if i > 0 {
				respaced.WriteString(",\n")
			}
			respaced.WriteString("  \"" + k + "\" :   " + string(members[k]))
		}
		respaced.WriteString("\n}\n")
		if got := digestOf(t, []byte(respaced.String())); got != want {
			t.Errorf("the re-spaced, re-ordered body has another digest")
		}
		// A value computed outside Go: the canonical body of this request is
		// {"a":"x","b":2} (printf '%s' '{"a":"x","b":2}' | sha256sum).
		if got := digestOf(t, []byte(`{"seq":"4","b":2,"a":"x"}`)); got != "768ca668c0f84dd39bf269e25c9a3f0af4812e41026b6fead9a2666078ef16f6" {
			t.Errorf("the digest of the outside vector is %s", got)
		}
		// Refused: anything but one JSON object within the limit.
		big := append(append([]byte(`{"a":"`), bytes.Repeat([]byte("x"), launchrec.MaxRequestBytes)...), `"}`...)
		for name, in := range map[string][]byte{
			"empty": nil, "array": []byte(`[]`), "string": []byte(`"x"`), "number": []byte(`1`), "null": []byte(`null`), "true": []byte(`true`),
			"duplicate member": []byte(`{"a":1,"a":2}`), "duplicate seq": []byte(`{"seq":"1","seq":"2"}`),
			"inexact number": []byte(`{"a":1.5}`), "huge number": []byte(`{"a":9007199254740993}`), "trailing": []byte(`{} x`),
			"two objects": []byte(`{}{}`), "unpaired surrogate": []byte(`{"a":"\ud800"}`), "oversize": big, "truncated": []byte(`{"a":`),
		} {
			if _, err := launchrec.RequestDigest(in); err == nil {
				t.Errorf("%s: accepted", name)
			} else {
				refused(t, err, launchrec.ReasonMalformed)
			}
		}
		if _, err := launchrec.RequestDigest(big[:launchrec.MaxRequestBytes]); err == nil {
			t.Error("a truncated oversize body was accepted")
		}
	})

	launchRecord("DecisionInDigest", func(t *testing.T) {
		raw := func(decision string) []byte {
			b, err := json.Marshal(bindBody(decision))
			if err != nil {
				t.Fatal(err)
			}
			return b
		}
		seen := map[string]string{digestOf(t, raw(seatDecision)): "decision"}
		add := func(name, decision string) {
			t.Helper()
			d := digestOf(t, raw(decision))
			if prev, ok := seen[d]; ok {
				t.Errorf("%s has the digest of %s", name, prev)
			}
			seen[d] = name
		}
		var base map[string]string
		if err := json.Unmarshal([]byte(seatDecision), &base); err != nil {
			t.Fatal(err)
		}
		other := map[string]string{
			"card_id": "cc-20261128-0009", "card_sha256": fxHex("6d2eaf18", 64),
			"decided_at": "2026-11-28T10:45:02Z", "kind": "seat-renew",
		}
		for member, value := range other {
			changed := map[string]string{}
			for k, v := range base {
				changed[k] = v
			}
			changed[member] = value
			b, _ := json.Marshal(changed)
			add("another "+member, string(b))
		}
		add("null", `null`)
		add("a member dropped", `{"card_id":"cc-20261128-0001","kind":"seat-start"}`)
		add("an empty object", `{}`)

		// The record's own decision is in what the home signs, so that changing
		// it breaks the signature.
		lines := fixtureLines(t)
		r, err := launchrec.Decode(lines[0])
		if err != nil {
			t.Fatal(err)
		}
		before, err := launchrec.SigningBytes(r)
		if err != nil {
			t.Fatal(err)
		}
		changes := map[string]func(*launchrec.Record){
			"card_id":     func(r *launchrec.Record) { r.Decision.CardID = "cc-20261128-0009" },
			"card_sha256": func(r *launchrec.Record) { r.Decision.CardSHA256 = fxHex("6d2eaf18", 64) },
			"decided_at":  func(r *launchrec.Record) { r.Decision.DecidedAt = "2026-11-28T10:45:02Z" },
			"null":        func(r *launchrec.Record) { r.Decision = nil },
		}
		for name, change := range changes {
			c := cloneRecord(r)
			change(&c)
			after, err := launchrec.SigningBytes(c)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Equal(before, after) {
				t.Errorf("a change of %s does not change SigningBytes", name)
			}
			line, err := launchrec.Encode(c)
			if err != nil {
				t.Fatal(err)
			}
			_, err = launchrec.VerifySignature(fxPub(t), line)
			refused(t, err, launchrec.ReasonBadSignature)
		}
		if _, err := launchrec.VerifySignature(fxPub(t), lines[0]); err != nil {
			t.Fatal(err)
		}
	})

	launchRecord("SigningBytesShape", func(t *testing.T) {
		line := fixtureLines(t)[0]
		r, err := launchrec.Decode(line)
		if err != nil {
			t.Fatal(err)
		}
		msg, err := launchrec.SigningBytes(r)
		if err != nil {
			t.Fatal(err)
		}
		prefix := launchrec.Namespace + "\x00"
		if !strings.HasPrefix(string(msg), prefix) {
			t.Fatal("SigningBytes does not start with the namespace and a NUL")
		}
		body := msg[len(prefix):]
		var members map[string]json.RawMessage
		if err := json.Unmarshal(body, &members); err != nil {
			t.Fatal(err)
		}
		if _, ok := members["signature"]; ok {
			t.Error("the signature member is in the signed bytes")
		}
		if len(members) != 25 {
			t.Errorf("%d members are signed, want 25", len(members))
		}
		canon, err := wire.CanonicalizeLimit(body, launchrec.MaxRecordBytes)
		if err != nil || !bytes.Equal(canon, body) {
			t.Error("the signed bytes are not canonical")
		}
		// The signature's value, empty or not, does not change them.
		r.Signature = ""
		if again, err := launchrec.SigningBytes(r); err != nil || !bytes.Equal(again, msg) {
			t.Errorf("SigningBytes depends on the signature: %v", err)
		}
	})
}
