package homewitness

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/checkpoint"
	"ataniq/internal/homeclient"
	"ataniq/internal/homegate"
)

// wvCase is one case of TestWitnessVerify. Every case records the refusals it
// saw, so that RefusalNamesNoPeerText can run them all again and hold each
// refusal to the closed list and against every text a peer chose.
type wvCase struct {
	name string
	run  func(t *testing.T, rec *recorder)
}

func transcriptOf(label string) homegate.Transcript {
	return homegate.Transcript(sha256.Sum256([]byte("homewitness test transcript " + label)))
}

func nonceOf(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }

func sessionOf(st checkpoint.State) homeclient.WitnessSession {
	return homeclient.WitnessSession{SessionKeyID: st.SessionKeyID, Fence: st.Fence}
}

func wantSession(t *testing.T, what string, got homeclient.WitnessSession, err error, want homeclient.WitnessSession) {
	t.Helper()
	if err != nil {
		t.Errorf("%s: %v", what, err)
		return
	}
	if got != want || got.SessionKeyID == "" || got.Fence == 0 {
		t.Errorf("%s: the session is not the claim's", what)
	}
}

var wvCases = []wvCase{
	{"MemoryReadVerifies", func(t *testing.T, rec *recorder) {
		w := newWorld(t, rec, tBoot)
		text := w.read(testID("an unbound read"))
		got, err := w.verifier(w.pin()).Verify(view(text, false), nil)
		wantSession(t, "the Memory read", got, err, sessionOf(w.state))
	}},

	{"NonceChallengeOfTheTranscript", func(t *testing.T, rec *recorder) {
		w := newWorld(t, rec, tBoot)
		ch := transcriptOf("one").Challenge(nonceOf(0x6e))
		text := w.read(checkpoint.ID(ch))
		got, err := w.verifier(w.pin()).Verify(view(text, true), &ch)
		wantSession(t, "the bound view", got, err, sessionOf(w.state))
	}},

	{"OtherNonceRefused", func(t *testing.T, rec *recorder) {
		w := newWorld(t, rec, tBoot)
		v := w.verifier(w.pin())
		ch := transcriptOf("one").Challenge(nonceOf(0x6e))
		text := w.read(checkpoint.ID(ch))
		otherNonce := transcriptOf("one").Challenge(nonceOf(0x6f))
		otherTranscript := transcriptOf("two").Challenge(nonceOf(0x6e))
		rec.forbid(hex.EncodeToString(otherNonce[:]), hex.EncodeToString(otherTranscript[:]))
		got, err := v.Verify(view(text, true), &otherNonce)
		wantCode(t, rec, "another nonce", got, err, CodeChallengeMismatch)
		got, err = v.Verify(view(text, true), &otherTranscript)
		wantCode(t, rec, "the nonce under another transcript", got, err, CodeChallengeMismatch)
	}},

	{"BoundViewWithoutChallengeRefused", func(t *testing.T, rec *recorder) {
		w := newWorld(t, rec, tBoot)
		v := w.verifier(w.pin())
		ch := transcriptOf("one").Challenge(nonceOf(0x6e))
		text := w.read(checkpoint.ID(ch))
		got, err := v.Verify(view(text, true), nil)
		wantCode(t, rec, "a bound view with no challenge", got, err, CodeChallengeMissing)
		// Before the receipt is parsed: a bad text gives the same refusal.
		got, err = v.Verify(view("not.a.receipt", true), nil)
		wantCode(t, rec, "a bound view with a bad text and no challenge", got, err, CodeChallengeMissing)
	}},

	{"UnboundViewNeedsNoChallenge", func(t *testing.T, rec *recorder) {
		w := newWorld(t, rec, tBoot)
		v := w.verifier(w.pin())
		read := [32]byte(testID("the home's own challenge"))
		text := w.read(checkpoint.ID(read))
		got, err := v.Verify(view(text, false), nil)
		wantSession(t, "an unbound view with no challenge", got, err, sessionOf(w.state))
		got, err = v.Verify(view(text, false), &read)
		wantSession(t, "an unbound view with its own challenge", got, err, sessionOf(w.state))
		other := [32]byte(testID("another challenge"))
		rec.forbid(hex.EncodeToString(other[:]))
		got, err = v.Verify(view(text, false), &other)
		wantCode(t, rec, "an unbound view with another challenge", got, err, CodeChallengeMismatch)
	}},

	{"OtherWitnessKeyRefused", func(t *testing.T, rec *recorder) {
		w := newWorld(t, rec, tBoot)
		text := w.read(testID("a read"))
		p := w.pin()
		p.Key = pubOf(testKey("another witness"))
		got, err := w.verifier(p).Verify(view(text, false), nil)
		wantCode(t, rec, "another witness key", got, err, CodeReceiptUnverified)
	}},

	{"OtherSlotRefused", func(t *testing.T, rec *recorder) {
		w := newWorld(t, rec, tBoot)
		text := w.read(testID("a read"))
		rec.forbid("hw-test-other-witness", "hw-test-other-authority", "hw-test-other-store")
		for what, edit := range map[string]func(p *Pin){
			"witness": func(p *Pin) { p.Slot.Witness = "hw-test-other-witness" },
			"authority": func(p *Pin) {
				p.Slot.Authority, p.Ledger.Authority = "hw-test-other-authority", "hw-test-other-authority"
			},
			"store": func(p *Pin) { p.Slot.Store, p.Ledger.Store = "hw-test-other-store", "hw-test-other-store" },
		} {
			p := w.pin()
			edit(&p)
			got, err := w.verifier(p).Verify(view(text, false), nil)
			wantCode(t, rec, "another slot "+what, got, err, CodeReceiptUnverified)
		}
	}},

	{"OtherSlotEpochRefused", func(t *testing.T, rec *recorder) {
		w := newWorld(t, rec, tBoot)
		text := w.read(testID("a read"))
		p := w.pin()
		p.SlotEpoch++
		got, err := w.verifier(p).Verify(view(text, false), nil)
		wantCode(t, rec, "another slot epoch", got, err, CodeSlotEpoch)
	}},

	{"OtherLedgerRefused", func(t *testing.T, rec *recorder) {
		w := newWorld(t, rec, tBoot)
		text := w.read(testID("a read"))
		rec.forbid("hw-test-other-incarnation", "hw-test-other-ledger-id")
		for what, edit := range map[string]func(p *Pin){
			"incarnation": func(p *Pin) { p.Ledger.Incarnation = "hw-test-other-incarnation" },
			"ledger ID":   func(p *Pin) { p.Ledger.LedgerID = "hw-test-other-ledger-id" },
		} {
			p := w.pin()
			edit(&p)
			got, err := w.verifier(p).Verify(view(text, false), nil)
			wantCode(t, rec, "another ledger "+what, got, err, CodeLedgerMismatch)
		}
	}},

	{"OtherHomeKeyRefused", func(t *testing.T, rec *recorder) {
		w := newWorld(t, rec, tBoot)
		text := w.read(testID("a read"))
		p := w.pin()
		p.HomeKey = pubOf(testKey("another home"))
		got, err := w.verifier(p).Verify(view(text, false), nil)
		wantCode(t, rec, "another home key", got, err, CodeHomeKeyMismatch)
	}},

	{"InhibitedRefused", func(t *testing.T, rec *recorder) {
		w := newWorld(t, rec, tBoot)
		w.mem.Inhibit(true)
		text := w.read(testID("an inhibited read"))
		got, err := w.verifier(w.pin()).Verify(view(text, false), nil)
		wantCode(t, rec, "an inhibited witness", got, err, CodeWitnessInhibited)
	}},

	{"NotRenewedRefused", func(t *testing.T, rec *recorder) {
		w := newWorld(t, rec, tBoot)
		v := w.verifier(w.pin())
		// The forger's default verifies: what the mutant changes is the cause.
		got, err := v.Verify(view(w.sign(w.forge()), false), nil)
		wantSession(t, "the forger's default", got, err, sessionOf(w.state))
		f := w.forge()
		f.renewed = false
		got, err = v.Verify(view(w.sign(f), false), nil)
		wantCode(t, rec, "a read that renewed nothing", got, err, CodeSessionNotCurrent)
	}},

	{"SessionNotCurrentRefused", func(t *testing.T, rec *recorder) {
		w := newWorld(t, rec, tBoot)
		v := w.verifier(w.pin())
		other := testKey("another session")
		otherID, err := checkpoint.KeyID(pubOf(other))
		must(t, err)
		rec.forbid(otherID)
		text := w.readBy(w.connect(other), testID("a read by another session"))
		got, err := v.Verify(view(text, false), nil)
		wantCode(t, rec, "a read by a session key that is not current", got, err, CodeSessionNotCurrent)
		f := w.forge()
		f.state.SessionKeyID = ""
		got, err = v.Verify(view(w.sign(f), false), nil)
		wantCode(t, rec, "a signed state with no session", got, err, CodeSessionNotCurrent)
		f = w.forge()
		f.session = otherID
		got, err = v.Verify(view(w.sign(f), false), nil)
		wantCode(t, rec, "a renewed read by another session key", got, err, CodeSessionNotCurrent)
	}},

	{"NotActiveRefused", func(t *testing.T, rec *recorder) {
		w := newWorld(t, rec, tBoot)
		v := w.verifier(w.pin())
		text := w.read(testID("a read"))
		for _, state := range []string{"none", checkpoint.Retired, ""} {
			vw := view(text, false)
			vw.State = state
			got, err := v.Verify(vw, nil)
			wantCode(t, rec, "a view in state "+state, got, err, CodeViewNotActive)
		}
		f := w.forge()
		f.state.Status, f.state.SessionKeyID = checkpoint.Retired, ""
		got, err := v.Verify(view(w.sign(f), false), nil)
		wantCode(t, rec, "a signed retired state", got, err, CodeViewNotActive)
	}},

	{"OtherBootRefused", func(t *testing.T, rec *recorder) {
		w := newWorld(t, rec, tBoot)
		v := w.verifier(w.pin())
		vw := view(w.read(testID("a read")), false)
		vw.BootID = tOtherBoot
		got, err := v.Verify(vw, nil)
		wantCode(t, rec, "a view of another boot", got, err, CodeBootMismatch)
		// A receipt with no signed boot verifies on any view boot.
		f := w.forge()
		f.boot = ""
		vw = view(w.sign(f), false)
		vw.BootID = tOtherBoot
		got, err = v.Verify(vw, nil)
		wantSession(t, "a forged receipt with no boot", got, err, sessionOf(w.state))
		// So does a witness's read after the older claim form, which names no boot.
		old := newWorld(t, rec, "")
		got, err = old.verifier(old.pin()).Verify(view(old.read(testID("an older-form read")), false), nil)
		wantSession(t, "a read after the older claim form", got, err, sessionOf(old.state))
	}},

	{"ReceiptTextRefused", func(t *testing.T, rec *recorder) {
		w := newWorld(t, rec, tBoot)
		v := w.verifier(w.pin())
		text := w.read(testID("a read"))
		dot := strings.IndexByte(text, '.')
		for what, bad := range map[string]string{
			"an empty text":  "",
			"a text with LF": text[:dot] + "\n" + text[dot:],
			"two dots":       text + ".x",
		} {
			rec.forbid(bad)
			got, err := v.Verify(view(bad, false), nil)
			wantCode(t, rec, what, got, err, CodeReceiptText)
		}
	}},
}

func TestWitnessVerify(t *testing.T) {
	rec := &recorder{}
	for _, c := range wvCases {
		t.Run(c.name, func(t *testing.T) { c.run(t, rec) })
	}

	t.Run("RefusalNamesNoPeerText", func(t *testing.T) {
		// Every case again, so that this one stands alone.
		all := &recorder{}
		for _, c := range wvCases {
			c.run(t, all)
		}
		codes := Codes()
		for _, err := range all.errs {
			var r *Refusal
			if !errors.As(err, &r) || !slices.Contains(codes, r.Code) || err.Error() != "homewitness: "+string(r.Code) {
				t.Errorf("a refusal is not a code of the closed list: %v", err)
				continue
			}
			if !errors.Is(err, ErrRefused) {
				t.Errorf("refusal %s does not wrap ErrRefused", r.Code)
			}
			for i, peer := range all.peer {
				if strings.Contains(err.Error(), peer) {
					t.Errorf("refusal %s holds peer text number %d", r.Code, i)
				}
			}
		}
		for _, c := range codes {
			if !slices.Contains(all.codes, c) {
				t.Errorf("no case gave the refusal %s", c)
			}
		}
		want := []Code{"view-not-active", "challenge-missing", "receipt-text", "receipt-unverified", "witness-inhibited",
			"challenge-mismatch", "slot-epoch", "ledger-mismatch", "home-key-mismatch", "session-not-current", "boot-mismatch"}
		if !slices.Equal(codes, want) {
			t.Errorf("Codes() is %v", codes)
		}
		seen := map[Code]bool{}
		for _, c := range codes {
			seen[c] = true
		}
		if len(seen) != 11 {
			t.Errorf("Codes() has %d distinct values", len(seen))
		}
		codes[0] = "changed"
		if Codes()[0] != CodeViewNotActive {
			t.Error("changing the returned slice changed the next call's")
		}
	})

	t.Run("NewRefusesBadPin", func(t *testing.T) {
		w := newWorld(t, rec, tBoot)
		good := w.pin()
		values := []string{tWitness, tAuthority, tStore, tIncarnation, tLedgerID, "hw-pin-other-authority", "hw-pin-other-store",
			hex.EncodeToString(good.Key), hex.EncodeToString(good.HomeKey)}
		for _, c := range []struct {
			member string
			edit   func(p *Pin)
		}{
			{"key", func(p *Pin) { p.Key = nil }},
			{"key", func(p *Pin) { p.Key = p.Key[:16] }},
			{"home_key", func(p *Pin) { p.HomeKey = nil }},
			{"home_key", func(p *Pin) { p.HomeKey = append(bytes.Clone(p.HomeKey), 0) }},
			{"home_key", func(p *Pin) { p.HomeKey = bytes.Clone(p.Key) }},
			{"slot.witness", func(p *Pin) { p.Slot.Witness = "" }},
			{"slot.authority", func(p *Pin) { p.Slot.Authority = "" }},
			{"slot.store", func(p *Pin) { p.Slot.Store = "" }},
			{"slot_epoch", func(p *Pin) { p.SlotEpoch = 0 }},
			{"ledger.authority", func(p *Pin) { p.Ledger.Authority = "" }},
			{"ledger.store", func(p *Pin) { p.Ledger.Store = "" }},
			{"ledger.incarnation", func(p *Pin) { p.Ledger.Incarnation = "" }},
			{"ledger.ledger_id", func(p *Pin) { p.Ledger.LedgerID = "" }},
			{"slot.authority", func(p *Pin) { p.Slot.Authority = "hw-pin-other-authority" }},
			{"slot.store", func(p *Pin) { p.Slot.Store = "hw-pin-other-store" }},
		} {
			p := good
			c.edit(&p)
			v, err := New(p)
			if v != nil || !errors.Is(err, ErrBadPin) || !strings.HasSuffix(err.Error(), ": "+c.member) {
				t.Errorf("a bad %s: %v", c.member, err)
				continue
			}
			for i, value := range values {
				if strings.Contains(err.Error(), value) {
					t.Errorf("the refusal of a bad %s holds pin value number %d", c.member, i)
				}
			}
		}
		key := bytes.Clone(good.Key)
		p := good
		p.Key = key
		v, err := New(p)
		must(t, err)
		wantID, err := checkpoint.KeyID(good.Key)
		must(t, err)
		if v.KeyID() != wantID {
			t.Error("KeyID() is not checkpoint.KeyID of the pinned key")
		}
		// New copied the key: a change of the caller's slice changes nothing.
		key[0] ^= 1
		got, err := v.Verify(view(w.read(testID("after the pin changed")), false), nil)
		wantSession(t, "a view after the caller's key changed", got, err, sessionOf(w.state))
	})
}
