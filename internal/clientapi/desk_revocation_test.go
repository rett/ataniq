package clientapi

import (
	"encoding/json"
	"fmt"
	"testing"
)

func TestDeskRevocationReceipt(t *testing.T) {
	reject := func(t *testing.T, op, raw string) {
		t.Helper()
		if r, err := DecodeRevocationReceipt(op, json.RawMessage(raw)); err != ErrBadResponse || r != (RevocationReceipt{}) {
			t.Fatalf("expected only ErrBadResponse: %+v, %v", r, err)
		}
	}
	for _, tc := range []struct{ name, op, effect string }{{"Closed", OpWindowClose, "closed"}, {"Locked", OpDeskLock, "locked"}} {
		t.Run(tc.name, func(t *testing.T) {
			for _, journal := range []string{"available", "unavailable"} {
				raw := fmt.Sprintf(`{"effect":%q,"journal":%q}`, tc.effect, journal)
				r, err := DecodeRevocationReceipt(tc.op, json.RawMessage(raw))
				if err != nil || r != (RevocationReceipt{Effect: tc.effect, Journal: journal}) {
					t.Fatalf("receipt: %+v, %v", r, err)
				}
			}
		})
	}
	t.Run("EffectMustMatchOperation", func(t *testing.T) {
		for _, tc := range []struct{ op, effect string }{{OpDeskLock, `"closed"`}, {OpWindowClose, `"locked"`}, {OpLeadStop, `"closed"`}, {OpWindowClose, `"Closed"`}, {OpWindowClose, `true`}} {
			reject(t, tc.op, `{"effect":`+tc.effect+`,"journal":"available"}`)
		}
	})
	t.Run("JournalWordsClosed", func(t *testing.T) {
		for _, word := range []string{`"Available"`, `""`, `"ok"`, `null`, `7`} {
			reject(t, OpWindowClose, `{"effect":"closed","journal":`+word+`}`)
		}
	})
	t.Run("StrictMembers", func(t *testing.T) {
		for _, raw := range []string{`{"effect":"closed"}`, `{"effect":"closed","journal":"available","extra":"test"}`, `{"journal":"available","effect":"closed","effect":"closed"}`, `{"Effect":"closed","journal":"available"}`, `{"effect":"closed","journal":"available"} []`, `[]`} {
			reject(t, OpWindowClose, raw)
		}
	})
}
