//go:build linux

package intake

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/intake/verify"
)

// TestVerificationRecordTreeAndNoGate: the tree and the word that no gate ran
// go from a result under a policy into the record and back. Without a policy,
// and when empty, both are left out, so the bytes are those of a record
// without them. What check refuses is refused at write and at read.
func TestVerificationRecordTreeAndNoGate(t *testing.T) {
	tip, tree := idOf('a'), idOf('b')
	// write stores one result alone in a folder and returns the record, as
	// it was returned and as it is read back, and the text of its file.
	write := func(mod ...func(*verify.Result)) (VerificationRecord, string) {
		t.Helper()
		st, dir := newTestStore(t)
		res := failResult(tip)
		for _, m := range mod {
			m(&res)
		}
		rec, err := st.PutVerification(testProject, res, testGates)
		if err != nil {
			t.Fatal(err)
		}
		got, err := st.Verifications(tip)
		if err != nil || len(got) != 1 || got[0].Tree != rec.Tree || got[0].NoGateRan != rec.NoGateRan {
			t.Fatalf("read back: %v, %+v, want %+v", err, got, rec)
		}
		data, err := os.ReadFile(only(t, dir, ".json"))
		if err != nil {
			t.Fatal(err)
		}
		return rec, string(data)
	}
	both := func(r *verify.Result) { r.Tree, r.NoGateRan = tree, true }

	rec, full := write(underPolicy, both)
	if rec.Tree != tree || !rec.NoGateRan {
		t.Errorf("record %+v", rec)
	}
	treeLine, noneLine := `  "tree": "`+tree+"\",\n", "  \"no_gate_ran\": true,\n"
	_, empty := write(underPolicy)
	if strings.Replace(strings.Replace(full, treeLine, "", 1), noneLine, "", 1) != empty ||
		strings.Contains(empty, "tree") || strings.Contains(empty, "no_gate_ran") {
		t.Errorf("a record with both is\n%s\nand one without\n%s", full, empty)
	}
	// TestVerificationRecordPolicyDigest holds the bytes of plain.
	_, plain := write()
	rec, dropped := write(both)
	if rec.Tree != "" || rec.NoGateRan || dropped != plain {
		t.Errorf("without a policy: record %+v, file\n%s\nwant\n%s", rec, dropped, plain)
	}

	for name, c := range map[string]struct {
		mod  func(*VerificationRecord)
		word string
	}{
		"a short tree":                 {func(v *VerificationRecord) { v.Tree = "abc" }, "record tree"},
		"a tree in capitals":           {func(v *VerificationRecord) { v.Tree = idOf('B') }, "record tree"},
		"a tree of the other format":   {func(v *VerificationRecord) { v.Tree = strings.Repeat("b", 64) }, "record tree"},
		"a tree without a policy":      {func(v *VerificationRecord) { v.PolicyDigest, v.NoGateRan = "", false }, "without a policy"},
		"no gate without a policy":     {func(v *VerificationRecord) { v.PolicyDigest, v.Tree = "", "" }, "without a policy"},
		"no gate together with passed": {func(v *VerificationRecord) { v.Passed, v.Exit = true, 0 }, "of a pass"},
	} {
		var bad VerificationRecord
		if err := json.Unmarshal([]byte(full), &bad); err != nil {
			t.Fatal(err)
		}
		c.mod(&bad)

		// At write. PutVerification drops both members without a policy,
		// so those two cases reach a write inside an intake record only.
		st, dir := newTestStore(t)
		err := st.putIntake(IntakeRecord{Version: recordVersion, Time: testNow, Project: testProject,
			TargetRef: upstreamRef, TipRef: leadRef, Base: idOf('c'), Tip: tip,
			ReviewDigest: strings.Repeat("d", 64), Verification: bad})
		if !errors.Is(err, ErrStore) || !strings.Contains(err.Error(), c.word) {
			t.Errorf("%s: written in an intake record: %v", name, err)
		}
		if bad.PolicyDigest != "" {
			res := failResult(tip)
			res.Passed, res.Exit = bad.Passed, bad.Exit
			res.PolicyDigest, res.Tree, res.NoGateRan = bad.PolicyDigest, bad.Tree, bad.NoGateRan
			if _, err := st.PutVerification(testProject, res, testGates); !errors.Is(err, ErrStore) || !strings.Contains(err.Error(), c.word) {
				t.Errorf("%s: written: %v", name, err)
			}
		}
		if files, err := filepath.Glob(filepath.Join(dir, "*")); err != nil || len(files) != 0 {
			t.Errorf("%s: %v, files %q", name, err, files)
		}

		// At read.
		text, err := json.Marshal(bad)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(text, &VerificationRecord{}); err == nil || !strings.Contains(err.Error(), c.word) {
			t.Errorf("%s: read: %v", name, err)
		}
	}
}
