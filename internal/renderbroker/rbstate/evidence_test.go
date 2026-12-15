package rbstate

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestWitnessEvidence(t *testing.T) {
	reconcile := json.RawMessage(`{"kind":"reconcile","owner_record_sha256":"rec","sequence":2}`)
	stop := json.RawMessage(`{"kind":"stop","sequence":3}`)
	release := json.RawMessage(`{"kind":"release","owner_record_sha256":"rel","sequence":4}`)
	entry := &Entry{
		Receipts: []json.RawMessage{json.RawMessage(`{"sequence":1}`), reconcile, stop, release},
		OwnerRecords: map[string]json.RawMessage{
			"rec": json.RawMessage(`{"decision":{"charged_units":2},"attempt":{"prior_receipt":{"sequence":1}}}`),
			"rel": json.RawMessage(`{"decision":"release"}`),
			"old": json.RawMessage(`{}`),
		},
	}
	var got Evidence
	before := &Summary{Head: &Head{Sequence: 1}}
	final := ReleaseState{Summary: Summary{Head: &Head{Sequence: 4}}}
	if err := got.add("released", before, &final.Summary, entry); err != nil {
		t.Fatal(err)
	}
	// A new envelope starts at sequence one. The summary bounds the
	// evidence even if the entry has more receipts.
	if err := got.add("new", nil, before, entry); err != nil {
		t.Fatal(err)
	}
	if err := got.add("unchanged", before, before, entry); err != nil {
		t.Fatal(err)
	}
	want := Evidence{
		Prior:        map[string][]json.RawMessage{"released": {entry.Receipts[0]}},
		Receipts:     map[string][]json.RawMessage{"released": {reconcile, stop, release}, "new": {entry.Receipts[0]}},
		OwnerRecords: map[string]json.RawMessage{"rec": entry.OwnerRecords["rec"], "rel": entry.OwnerRecords["rel"]},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got evidence %+v, want %+v", got, want)
	}
}
