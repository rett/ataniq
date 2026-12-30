package clientapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestDeskReceiptLaunchEvidence(t *testing.T) {
	const id = "submitted"
	const launch = "launch/1/0123456789abcdef0123456789abcdef"
	for _, tc := range []struct {
		name, field string
		valid       bool
	}{
		{"absent", "", true},
		{"full ID", `,"launch":"` + launch + `"`, true},
		{"malformed ID", `,"launch":"invalid"`, false},
		{"empty", `,"launch":""`, false},
		{"null", `,"launch":null`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := fmt.Sprintf(`{"command_id":%q,"admission":"a","receipt":{"result":"not-done"%s}}`, id, tc.field)
			r, err := DecodeDeskReceipt([]byte(raw), id)
			if tc.valid {
				if err != nil || r.Result != "not-done" || (tc.field != "" && r.Launch != launch) {
					t.Fatalf("receipt = %+v, %v", r, err)
				}
			} else if r != (LeadReceipt{}) || !errors.Is(err, ErrBadResponse) || !strings.Contains(err.Error(), "Outcome unknown for command "+id) {
				t.Fatalf("expected reconciliation, got %+v, %v", r, err)
			}
		})
	}
}

// Only the refusal of a send to a locked launch names the uncertain message, and
// only as a message ID that is not its own.
func TestDeskReceiptUncertainID(t *testing.T) {
	const id = "submitted"
	const unsettled = `"result":"not-done","reason":"unsettled"`
	long := strings.Repeat("k", 64)
	for _, tc := range []struct {
		name, receipt, want string
		valid               bool
	}{
		{"absent", unsettled, "", true},
		{"one character", unsettled + `,"uncertain_id":"k"`, "k", true},
		{"64 characters", unsettled + `,"uncertain_id":"` + long + `"`, long, true},
		{"done", `"result":"done","uncertain_id":"k"`, "", false},
		{"done, unsettled", `"result":"done","reason":"unsettled","uncertain_id":"k"`, "", false},
		{"uncertain", `"result":"uncertain","reason":"unsettled","uncertain_id":"k"`, "", false},
		{"not ready", `"result":"not-done","reason":"not-ready","uncertain_id":"k"`, "", false},
		{"no reason", `"result":"not-done","uncertain_id":"k"`, "", false},
		{"empty", unsettled + `,"uncertain_id":""`, "", false},
		{"null", unsettled + `,"uncertain_id":null`, "", false},
		{"number", unsettled + `,"uncertain_id":7`, "", false},
		{"upper case", unsettled + `,"uncertain_id":"K"`, "", false},
		{"blank", unsettled + `,"uncertain_id":"k k"`, "", false},
		{"control character", unsettled + `,"uncertain_id":"k\u001b"`, "", false},
		{"65 characters", unsettled + `,"uncertain_id":"k` + long + `"`, "", false},
		{"its own", unsettled + `,"uncertain_id":"` + id + `"`, "", false},
		{"twice", unsettled + `,"uncertain_id":"k","uncertain_id":"k"`, "", false},
		{"another case", unsettled + `,"Uncertain_id":"k"`, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := fmt.Sprintf(`{"command_id":%q,"admission":"a","receipt":{%s}}`, id, tc.receipt)
			r, err := DecodeDeskReceipt([]byte(raw), id)
			if tc.valid {
				if want := (LeadReceipt{Result: "not-done", Reason: SendUnsettled, UncertainID: tc.want}); err != nil || r != want {
					t.Fatalf("receipt = %+v, %v, want %+v", r, err, want)
				}
			} else if r != (LeadReceipt{}) || !errors.Is(err, ErrBadResponse) || !strings.Contains(err.Error(), "Outcome unknown for command "+id) {
				t.Fatalf("expected reconciliation, got %+v, %v", r, err)
			}
		})
	}
	// A receipt that names nothing has the bytes it always had.
	b, err := json.Marshal(LeadReceipt{Result: "not-done", Reason: SendUnsettled, Launch: "l"})
	if want := `{"result":"not-done","reason":"unsettled","launch":"l"}`; err != nil || string(b) != want {
		t.Fatalf("encoded %s, %v, want %s", b, err, want)
	}
}

func TestDeskStopStatus(t *testing.T) {
	const launch = "launch/1/0123456789abcdef0123456789abcdef"
	const base = `{"v":1,"target":"selected","launch":"` + launch + `","window_epoch":3,"expires_at":"2026-11-01T12:00:00Z"}`
	explicit := strings.Replace(base, "}", `,"coordinator_count":0}`, 1)
	for _, raw := range []string{base, explicit} {
		s, err := DecodeDeskStopStatus([]byte(raw), "selected", launch)
		if err != nil || s.Epoch != 3 || (s.Coordinators != nil) != (raw == explicit) {
			t.Fatalf("status = %+v, %v", s, err)
		}
		if _, err := DecodeDeskWindowStatus([]byte(raw), "selected", launch); err == nil {
			t.Fatal("root status accepted as seat status")
		}
	}
	for _, bad := range []string{
		strings.Replace(base, `"v":1`, `"v":2`, 1),
		strings.Replace(base, "selected", "other", 1),
		strings.Replace(base, "launch/1/", "launch/2/", 1),
		strings.Replace(base, launch, "", 1),
		strings.Replace(base, ":3,", ":0,", 1),
		strings.Replace(base, "window_epoch", "Window_epoch", 1),
		strings.Replace(base, "2026-11-01T12:00:00Z", "0001-01-01T00:00:00Z", 1),
		strings.Replace(base, `,"expires_at":"2026-11-01T12:00:00Z"`, "", 1),
		strings.Replace(base, "}", `,"window_epoch":3}`, 1),
		strings.Replace(base, "}", `,"pending_id":""}`, 1),
		strings.Replace(base, "}", `,"reason":"hidden"}`, 1),
		strings.Replace(base, "}", `,"coordinator_count":null}`, 1),
		strings.Replace(base, "}", `,"coordinator_count":-1}`, 1),
	} {
		if _, err := DecodeDeskStopStatus([]byte(bad), "selected", launch); !errors.Is(err, ErrBadResponse) {
			t.Errorf("accepted %s", bad)
		}
	}
}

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

func TestDeskWindowRequestDuration(t *testing.T) {
	const fields = `"request_id":"11111111111111111111111111111111","short_code":"K7Q-4MZ","expires_at":"2026-11-01T12:00:00Z"`
	for _, field := range []string{"", `,"remaining_ns":-1`, `,"remaining_ns":null`, `,"remaining_ns":1.5`, `,"remaining_ns":9223372036854775808`} {
		if _, err := DecodeDeskCard(OpWindowRequest, []byte("{"+fields+field+"}")); err == nil {
			t.Errorf("accepted window.request duration field %q", field)
		}
	}
}

func TestDeskWindowGrantEvidence(t *testing.T) {
	const launch = "launch/1/0123456789abcdef0123456789abcdef"
	const other = "launch/2/0123456789abcdef0123456789abcdef"
	const opening = "11111111111111111111111111111111"
	const approved = "cc-" + opening
	const pending = "cc-22222222222222222222222222222222"
	const expires = "2026-11-01T12:00:00Z"
	open := map[string]any{"v": 1, "launch": launch, "target": "selected", "window_epoch": 7,
		"window_request_id": opening, "pending_id": "", "window_launch": launch, "expires_at": expires}
	grant := maps.Clone(open)
	grant["approved_card_id"], grant["grant_expires_at"] = approved, expires
	closed := map[string]any{"v": 1, "launch": launch, "target": "selected", "window_epoch": 0, "window_request_id": "", "pending_id": ""}
	for _, tc := range []struct {
		name          string
		base, changes map[string]any
		valid         bool
	}{
		{"open", open, nil, true},
		{"grant", grant, nil, true},
		{"separate pending and approved", grant, map[string]any{"pending_id": pending, "short_code": "R2D-9XK", "pending_expires_at": expires}, true},
		{"window awaits rebind", closed, map[string]any{"window_launch": other}, true},
		{"closed legacy", closed, nil, true},
		{"duration without pending request", closed, map[string]any{"pending_remaining_ns": 1}, false},
		{"missing window duration", closed, map[string]any{"pending_id": opening, "pending_expires_at": expires}, false},
		{"negative window duration", closed, map[string]any{"pending_id": opening, "pending_expires_at": expires, "pending_remaining_ns": -1}, false},
		{"elapsed window duration", closed, map[string]any{"pending_id": opening, "pending_expires_at": expires, "pending_remaining_ns": 0}, true},
		{"legacy epoch lacks launch", open, map[string]any{"window_launch": nil}, false},
		{"grant lacks launch", grant, map[string]any{"window_launch": nil}, false},
		{"grant lacks window expiry", grant, map[string]any{"expires_at": nil}, false},
		{"grant lacks deadline", grant, map[string]any{"grant_expires_at": nil}, false},
		{"grant lacks identity", grant, map[string]any{"approved_card_id": nil}, false},
		{"grant lacks epoch", closed, map[string]any{"approved_card_id": approved, "grant_expires_at": expires}, false},
		{"card is pending and approved", grant, map[string]any{"pending_id": approved}, false},
		{"grant lacks prefix", grant, map[string]any{"approved_card_id": opening}, false},
		{"malformed grant ID", grant, map[string]any{"approved_card_id": "cc-short"}, false},
		{"empty grant ID", open, map[string]any{"approved_card_id": ""}, false},
		{"zero grant deadline", grant, map[string]any{"grant_expires_at": "0001-01-01T00:00:00Z"}, false},
		{"null grant deadline", grant, map[string]any{"grant_expires_at": json.RawMessage("null")}, false},
		{"malformed launch", closed, map[string]any{"window_launch": "invalid"}, false},
		{"null launch", closed, map[string]any{"window_launch": json.RawMessage("null")}, false},
		{"matching launch lacks epoch", closed, map[string]any{"window_launch": launch}, false},
		{"epoch on another launch", open, map[string]any{"window_launch": other}, false},
		{"locked with held launch", closed, map[string]any{"locked": true, "window_launch": other}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := maps.Clone(tc.base)
			for k, v := range tc.changes {
				if v == nil {
					delete(m, k)
				} else {
					m[k] = v
				}
			}
			raw, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			s, err := DecodeDeskWindowStatus(raw, "selected", launch)
			if tc.valid {
				if err != nil || s.PendingID != m["pending_id"] || (m["window_launch"] != nil && (s.WindowLaunch == nil || *s.WindowLaunch != m["window_launch"])) ||
					(m["approved_card_id"] != nil && (s.ApprovedCardID != approved || s.GrantExpiresAt == nil || s.GrantExpiresAt.Format(time.RFC3339) != expires)) {
					t.Fatalf("status = %+v, %v", s, err)
				}
			} else if !errors.Is(err, ErrBadResponse) || !reflect.DeepEqual(s, DeskWindowStatus{}) {
				t.Fatalf("accepted contradictory status %s", raw)
			}
		})
	}
}
