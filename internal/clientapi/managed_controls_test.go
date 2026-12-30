package clientapi

import (
	"encoding/json"
	"testing"
)

func TestManagedControlStatusDecode(t *testing.T) {
	for _, raw := range []string{
		`{"managed_controls":null}`,
		`{"Managed_Controls":{}}`,
		`{"managed_controls":{},"managed_controls":{}}`,
	} {
		if optionalObjectOK([]byte(raw), "managed_controls") {
			t.Fatal(raw)
		}
	}
	for _, raw := range []string{
		`{}`,
		`{"journal":"ready","desk":"ready","admin":"ready","seat_gate":"maybe"}`,
		`{"journal":"ready","desk":"ready","admin":"ready","Seat_gate":"ready"}`,
		`{"journal":"unknown","desk":"ready","admin":"ready","seat_gate":"ready"}`,
		`{"journal":"ready","desk":"ready","admin":"ready","seat_gate":"disabled","seat_gate":"ready"}`,
	} {
		var c ManagedControls
		if json.Unmarshal([]byte(raw), &c) == nil {
			t.Fatal(raw)
		}
	}
}
