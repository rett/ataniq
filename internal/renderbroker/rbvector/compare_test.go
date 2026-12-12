package rbvector

import (
	"maps"
	"path/filepath"
	"testing"
)

func TestVectorSendRefusalRecord(t *testing.T) {
	c := loadCase(t, "10-envelope-expired", filepath.Join(vectors, "flux-3-1/10-envelope-expired.json"))
	receipts := c.Answers[len(c.Answers)-1]["receipts"].([]any)
	record := maps.Clone(receipts[0].(Object))
	check := signed("render-receipt/1")
	for _, code := range []string{"TRANSPORT_REFUSED", "WALL_CLOCK_SPENT"} {
		record["code"] = code
		if err := check(record); err != nil || record["code"] != code {
			t.Fatalf("checking %s: %v, code is now %v", code, err, record["code"])
		}
	}
	record["unknown"] = nil
	if err := check(record); err == nil {
		t.Fatal("accepted an unknown receipt member")
	}
	delete(record, "unknown")
	record["code"] = "UNLISTED"
	if err := check(record); err == nil {
		t.Fatal("accepted an unknown receipt code")
	}
}
