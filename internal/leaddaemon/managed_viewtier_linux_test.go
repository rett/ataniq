package leaddaemon

import (
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"testing"

	"ataniq/internal/clientapi"
	"ataniq/internal/homeclient"
)

// testViewTierSnapshotFields pins what the view tier sees of the home's
// snapshot (J-L4): per row, the members of clientapi.DirectoryRow as they are
// today, and a stale reason that is the short launch-blocked word; never the
// witness state, a receipt, a boot ID, a digest, an envelope or a chain hash.
// A view age is not a member yet: adding one is a deliberate wire change.
func testViewTierSnapshotFields(t *testing.T) {
	markers := []string{
		"MARKER-witness-state", "MARKER-fresh-receipt", "MARKER-boot-id", "MARKER-ledger-digest",
		"MARKER-chain-hash", "MARKER-public-digest", "MARKER-envelope", "MARKER-activation",
	}
	rows := []string{"alpha", "beta"}
	v := hdvView(hdvRow(t, rows[0]), hdvRow(t, rows[1]))
	for i := range v.Snapshot.Rows {
		v.Snapshot.Rows[i].PublicDigest = markers[5]
		v.Snapshot.Rows[i].Envelope = markers[6]
	}
	v.Snapshot.Witness.State = markers[0]
	v.Snapshot.Witness.FreshReceipt = markers[1]
	v.Snapshot.Witness.BootID = markers[2]
	v.Snapshot.Ledger.Digest = markers[3]
	v.Snapshot.LaunchLog.ChainHash = markers[4]
	v.Snapshot.Activation.Present, v.Snapshot.Activation.Digest = true, markers[7]
	v.Stale, v.Reason = true, homeclient.ReasonWitnessStale

	h, f := newDirectoryFixtureAt(t, hdvAuthority)
	f.snap = HomeDirectorySnapshots{View: func() homeclient.View { return v }}.DirectorySnapshot()
	stream := openDirectoryStream(t, h)
	resp := stream.ask(stream.target, clientapi.OpDirectoryList)
	if !resp.OK {
		t.Fatalf("directory.list = %+v", resp)
	}
	var result struct {
		Rows []map[string]json.RawMessage `json:"rows"`
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil || len(result.Rows) != 2 {
		t.Fatalf("rows %s: %v", resp.Result, err)
	}
	want := []string{
		"authority", "binding_id", "conversation_available", "conversation_id", "display_name", "generation",
		"launch", "lead_role", "project_id", "stale", "stale_reason", "target",
	}
	// The pinned set is clientapi.DirectoryRow's set.
	var zero map[string]json.RawMessage
	b, _ := json.Marshal(clientapi.DirectoryRow{})
	if err := json.Unmarshal(b, &zero); err != nil || !slices.Equal(sortedKeys(zero), want) {
		t.Fatalf("clientapi.DirectoryRow has the members %v; the view tier's set is pinned at %v", sortedKeys(zero), want)
	}
	// These launched rows have no managed coordinators. The registry
	// proves zero and supplies no provider dialog evidence.
	want = append(want, "coordinator_count")
	sort.Strings(want)
	for _, r := range result.Rows {
		if string(r["coordinator_count"]) != "0" {
			t.Fatalf("coordinator count = %s", r["coordinator_count"])
		}
		if got := sortedKeys(r); !slices.Equal(got, want) {
			t.Fatalf("a row has the members %v, want %v", got, want)
		}
		if string(r["stale"]) != "true" || string(r["stale_reason"]) != `"`+homeclient.ReasonWitnessStale+`"` {
			t.Fatalf("a row's staleness is %s %s", r["stale"], r["stale_reason"])
		}
	}
	// No marker in the list or in the capabilities, view.open's included.
	caps, err := ViewOpen{}.Wrap(h).Capabilities(stream.ctx)
	if err != nil {
		t.Fatal(err)
	}
	capsJSON, _ := json.Marshal(caps)
	helloJSON, _ := json.Marshal(stream.caps)
	for _, m := range markers {
		for what, text := range map[string]string{"list": string(resp.Result), "capabilities": string(capsJSON), "hello": string(helloJSON)} {
			if strings.Contains(text, m) {
				t.Fatalf("the %s holds %s", what, m)
			}
		}
	}
}

func sortedKeys(m map[string]json.RawMessage) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
