package ownerwire

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"strings"
	"testing"

	"ataniq/internal/approval/record"
)

const (
	controlCardID  = "cc-20261128-0001"
	controlCardSHA = "d8d5abf966399ba0ab463abc91acaaf9ad2de572cfc11a4f1711a92e407f6e52" // SHA-256 of "a control card"
)

// controlHash is the construction of the contract written out a second time,
// with the domain as a parameter, so that a test can put the same fields
// under the other two domains.
func controlHash(domain, instance, id, sha, decision string, nonce []byte) []byte {
	h := sha256.New()
	h.Write([]byte(domain))
	for _, f := range []string{instance, id, sha, decision} {
		var n [4]byte
		binary.BigEndian.PutUint32(n[:], uint32(len(f)))
		h.Write(n[:])
		h.Write([]byte(f))
	}
	h.Write(nonce)
	return h.Sum(nil)
}

func TestN4(t *testing.T) {
	nonce := byteRun(0x20, 32)

	// The vectors of the contract, computed by a program that shares no code
	// with this package.
	t.Run("GoldenVectors", func(t *testing.T) {
		for decision, want := range map[string]string{
			record.DecisionApprove: "1b81f4c7f4b890018850748f85603c8109c6fdd6849003a623c1219502bbb1ae",
			record.DecisionDeny:    "0260d2c9635a42fa7dff3a18286e827aad14ae104111641334efa78e21160ebb",
		} {
			c, err := ControlChallenge(vectorInstance, controlCardID, controlCardSHA, decision, nonce)
			if err != nil {
				t.Fatal(err)
			}
			if got := hex.EncodeToString(c); got != want {
				t.Errorf("the %s challenge is %s, want %s", decision, got, want)
			}
		}
		if ControlDomain != "ataniq.seat.control/1" {
			t.Errorf("the domain is %q", ControlDomain)
		}
	})

	// The challenge binds every one of its inputs: a change of any one gives
	// another challenge. In particular the card's digest, which holds the
	// short code, the hash of the connection and the kind.
	t.Run("ChallengeBindsEveryField", func(t *testing.T) {
		want, err := ControlChallenge(vectorInstance, controlCardID, controlCardSHA, record.DecisionApprove, nonce)
		if err != nil {
			t.Fatal(err)
		}
		otherSHA := strings.Repeat("ab", 32)
		otherNonce := bytes.Clone(nonce)
		otherNonce[31] ^= 1
		for name, got := range map[string]func() ([]byte, error){
			"another card id": func() ([]byte, error) {
				return ControlChallenge(vectorInstance, "cc-20261128-0002", controlCardSHA, record.DecisionApprove, nonce)
			},
			"another digest": func() ([]byte, error) {
				return ControlChallenge(vectorInstance, controlCardID, otherSHA, record.DecisionApprove, nonce)
			},
			"a deny": func() ([]byte, error) {
				return ControlChallenge(vectorInstance, controlCardID, controlCardSHA, record.DecisionDeny, nonce)
			},
			"another instance": func() ([]byte, error) {
				return ControlChallenge(otherSHA, controlCardID, controlCardSHA, record.DecisionApprove, nonce)
			},
			"another nonce": func() ([]byte, error) {
				return ControlChallenge(vectorInstance, controlCardID, controlCardSHA, record.DecisionApprove, otherNonce)
			},
		} {
			c, err := got()
			if err != nil {
				t.Errorf("%s: %v", name, err)
				continue
			}
			if bytes.Equal(c, want) {
				t.Errorf("%s: the same challenge", name)
			}
		}
	})

	// A challenge is made only from inputs of the right form.
	t.Run("Refusals", func(t *testing.T) {
		for name, tt := range map[string]struct {
			instance, id, sha, decision string
			nonce                       []byte
			code                        record.Code
		}{
			"a pending id":         {vectorInstance, "ap-20261128-0001", controlCardSHA, record.DecisionApprove, nonce, record.CodeDecisionInvalid},
			"no id":                {vectorInstance, "", controlCardSHA, record.DecisionApprove, nonce, record.CodeDecisionInvalid},
			"a bare prefix":        {vectorInstance, "cc-", controlCardSHA, record.DecisionApprove, nonce, record.CodeDecisionInvalid},
			"an id in capitals":    {vectorInstance, "cc-ABC", controlCardSHA, record.DecisionApprove, nonce, record.CodeDecisionInvalid},
			"an id of 49 bytes":    {vectorInstance, "cc-" + strings.Repeat("a", 49), controlCardSHA, record.DecisionApprove, nonce, record.CodeDecisionInvalid},
			"a short digest":       {vectorInstance, controlCardID, controlCardSHA[:63], record.DecisionApprove, nonce, record.CodeDecisionInvalid},
			"a digest in capitals": {vectorInstance, controlCardID, strings.ToUpper(controlCardSHA), record.DecisionApprove, nonce, record.CodeDecisionInvalid},
			"no decision":          {vectorInstance, controlCardID, controlCardSHA, "", nonce, record.CodeDecisionInvalid},
			"another decision":     {vectorInstance, controlCardID, controlCardSHA, "allow", nonce, record.CodeDecisionInvalid},
			"a short instance":     {vectorInstance[:63], controlCardID, controlCardSHA, record.DecisionApprove, nonce, record.CodeRecordInvalid},
			"a nonce of 31 bytes":  {vectorInstance, controlCardID, controlCardSHA, record.DecisionApprove, nonce[:31], record.CodeRecordInvalid},
			"no nonce":             {vectorInstance, controlCardID, controlCardSHA, record.DecisionApprove, nil, record.CodeRecordInvalid},
		} {
			c, err := ControlChallenge(tt.instance, tt.id, tt.sha, tt.decision, tt.nonce)
			refused(t, err, tt.code, name)
			if c != nil {
				t.Errorf("%s: a challenge came with the refusal", name)
			}
		}
		if !ValidControlCardID("cc-a") || !ValidControlCardID("cc-"+strings.Repeat("a", 48)) {
			t.Error("a valid control card id is refused")
		}
	})

	// A control card is not a Qargi approval and a Qargi approval is not a
	// control card: the ids have different prefixes, and neither challenge
	// takes the other's id.
	t.Run("CrossKindRefused", func(t *testing.T) {
		if ControlCardIDPrefix == "ap-" || ValidControlCardID("ap-20261128-0001") || record.ValidPendingID(controlCardID) {
			t.Error("a control card id and a pending id are not told apart")
		}
		frame := DecisionFrame{ID: controlCardID, BindingSHA256: controlCardSHA, Decision: record.DecisionApprove, SignedOff: []record.SignOff{}}
		_, err := DecisionChallenge(vectorInstance, frame, nonce)
		refused(t, err, record.CodeDecisionInvalid, "a decision challenge for a control card id")
		_, err = ControlChallenge(vectorInstance, "ap-20261128-0001", controlCardSHA, record.DecisionApprove, nonce)
		refused(t, err, record.CodeDecisionInvalid, "a control challenge for a pending id")
	})

	// A login assertion, or a Qargi decision's, signs a challenge in another
	// domain, so it cannot be taken for the owner's decision on a control
	// card. Whatever the fields, the three domains give different bytes, and
	// no domain opens another.
	t.Run("LoginAssertionRefused", func(t *testing.T) {
		control, err := ControlChallenge(vectorInstance, controlCardID, controlCardSHA, record.DecisionApprove, nonce)
		if err != nil {
			t.Fatal(err)
		}
		login, err := LoginChallenge(vectorInstance, nonce)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(login, control) {
			t.Error("a login challenge is a control challenge")
		}
		for _, d := range []string{DecisionDomain, LoginDomain, KeyRemoveDomain} {
			if got := controlHash(d, vectorInstance, controlCardID, controlCardSHA, record.DecisionApprove, nonce); bytes.Equal(got, control) {
				t.Errorf("the control fields under %s give the control challenge", d)
			}
		}
		for _, d := range []string{DecisionDomain, LoginDomain, KeyRemoveDomain} {
			if d == ControlDomain || strings.HasPrefix(d, ControlDomain) || strings.HasPrefix(ControlDomain, d) {
				t.Errorf("the domains %q and %q are not separate", d, ControlDomain)
			}
		}
		// The same nonce and the same instance, with a decision's own frame.
		frame := DecisionFrame{ID: "ap-20261128-0001", BindingSHA256: controlCardSHA, Decision: record.DecisionApprove, SignedOff: []record.SignOff{}}
		decision, err := DecisionChallenge(vectorInstance, frame, nonce)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(decision, control) || bytes.Equal(decision, login) {
			t.Error("a decision challenge is a control or a login challenge")
		}
	})
}
