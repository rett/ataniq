package clientapi

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestReceiptLookup(t *testing.T) {
	launch := "launch/7/" + strings.Repeat("a", 32)
	card := "cc-" + strings.Repeat("b", 32)
	for _, q := range []ReceiptLookup{
		{OpLeadStart, LeadCommand{Version: 1, CommandID: "first", WindowEpoch: 7, Card: card}},
		{OpLeadStart, LeadCommand{Version: 1, CommandID: "again", Launch: launch, WindowEpoch: 8, Card: card}},
		{OpLeadStop, LeadCommand{Version: 1, CommandID: "stop", Launch: launch, WindowEpoch: 8}},
		{OpBrakeStop, LeadCommand{Version: 1, CommandID: "brake", Launch: launch}},
	} {
		raw, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := DecodeReceiptLookup(raw); err != nil || got != q {
			t.Fatalf("lookup %s decoded as %+v, %v", raw, got, err)
		}
	}
	valid := fmt.Sprintf(`{"op":"lead.brake-stop","command":{"v":1,"launch":%q,"command_id":"a"}}`, launch)
	for _, raw := range []string{
		strings.Replace(valid, `"op"`, `"issuer":"other","op"`, 1),
		strings.Replace(valid, `"op"`, `"op":"lead.stop","op"`, 1),
		strings.Replace(valid, `"v"`, `"v":1,"v"`, 1),
		strings.Replace(valid, `"v"`, `"window_epoch":1,"v"`, 1),
		strings.Replace(valid, OpBrakeStop, OpLeadStop, 1),
		strings.Replace(valid, OpBrakeStop, OpReceiptLookup, 1),
		`{"op":"lead.start-request","command":{"v":1,"launch":"","window_epoch":1,"nonce":"0123456789abcdef"}}`,
		`{"op":"lead.start","command":null}`,
	} {
		if _, err := DecodeReceiptLookup([]byte(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}
