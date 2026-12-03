package clientapi

import (
	"strings"
	"testing"
)

func TestDeskWindowFacts(t *testing.T) {
	const empty = `{"v":1,"target":"selected","launch":"","window_epoch":0,"window_request_id":"","pending_id":"","dialog_waiting":false}`
	s, err := DecodeDeskWindowStatus([]byte(empty), "selected", "")
	if err != nil || s.Coordinators != nil {
		t.Fatalf("absent count = %+v, %v", s, err)
	}
	for _, bad := range []string{
		strings.Replace(empty, "selected", "other", 1),
		strings.Replace(empty, `"launch":""`, `"launch":null`, 1),
		strings.Replace(empty, `"window_epoch":0`, `"window_epoch":9`, 1),
		strings.Replace(empty, `"dialog_waiting":false`, `"dialog_waiting":false,"dialog_waiting":true`, 1),
		strings.Replace(empty, "}", `,"coordinator_count":-1}`, 1),
		strings.Replace(empty, "}", `,"coordinator_count":null}`, 1),
	} {
		if _, err := DecodeDeskWindowStatus([]byte(bad), "selected", ""); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}
func TestDeskRejectsMalformedCard(t *testing.T) {
	const card = `{"card_id":"cc-11111111111111111111111111111111","short_code":"K7Q-4MZ","expires_at":"2026-11-01T12:00:00Z"}`
	for _, bad := range []string{
		strings.Replace(card, "cc-", "", 1), strings.Replace(card, "K7Q", "I7Q", 1),
		strings.Replace(card, "K7Q-4MZ", `K7Q\n4MZ`, 1),
		strings.Replace(card, "short_code", "SHORT_CODE", 1), strings.Replace(card, "}", `,"short_code":"K7Q-4MZ"}`, 1),
	} {
		if _, err := DecodeDeskCard(OpStartRequest, []byte(bad)); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}
