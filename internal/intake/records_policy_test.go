//go:build linux

package intake

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestIntakeRecordPolicyFields: the form and the policy digest are written
// and read back, left out of the JSON when empty, refused when not well
// formed (by Integrate before it moves anything, and when written or read),
// and a record written before they existed still reads.
func TestIntakeRecordPolicyFields(t *testing.T) {
	policyDigest := strings.Repeat("e", 64)

	// Integrate writes both into the record it stores.
	s := newScene(t)
	s.put("docs/a.md", "a\n")
	s.commit("docs\n")
	s.finish()
	g := newRig(t, s)
	g.record(nil)
	review := Request{BaseRef: upstreamRef, TipRef: leadRef, Ordinary: docsOnly, OrdinaryID: policyDigest, Strict: true}
	rev, err := Inspect(context.Background(), s.source(), review)
	if err != nil {
		t.Fatal(err)
	}
	req := g.req(rev)
	req.Review = review
	for name, mod := range map[string]func(*IntegrateRequest){
		"a form that is not a name":      func(r *IntegrateRequest) { r.Form = "Ordinary" },
		"a digest that is not a SHA-256": func(r *IntegrateRequest) { r.PolicyDigest = strings.Repeat("E", 64) },
		"a short digest":                 func(r *IntegrateRequest) { r.PolicyDigest = "abc" },
	} {
		bad := req
		bad.Form, bad.PolicyDigest = "ordinary", policyDigest
		mod(&bad)
		if _, err := Integrate(context.Background(), s.source(), bad); err == nil {
			t.Errorf("%s: integrated", name)
		}
		if got := g.id(upstreamRef); got != s.base {
			t.Fatalf("%s: the target moved to %s", name, got)
		}
	}
	req.Form, req.PolicyDigest = "ordinary", policyDigest
	rec, err := Integrate(context.Background(), s.source(), req)
	if err != nil {
		t.Fatalf("Integrate: %v", err)
	}
	if rec.Form != "ordinary" || rec.PolicyDigest != policyDigest || rec.ReviewDigest != rev.Digest() {
		t.Errorf("record: %+v", rec)
	}
	stored := g.intakes()
	if len(stored) != 1 || stored[0].Form != "ordinary" || stored[0].PolicyDigest != policyDigest {
		t.Fatalf("stored: %+v", stored)
	}
	files, err := filepath.Glob(filepath.Join(g.dir, "*-intake-*.json"))
	if err != nil || len(files) != 1 {
		t.Fatalf("%v, intake files %q", err, files)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(`"form": "ordinary"`)) || !bytes.Contains(data, []byte(`"policy_digest": "`+policyDigest+`"`)) {
		t.Errorf("the file does not hold the fields:\n%s", data)
	}

	// Empty fields are left out, and such a record, as every older one,
	// reads back with both empty.
	plain := stored[0]
	plain.Form, plain.PolicyDigest = "", ""
	data, err = json.Marshal(plain)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(`"form"`)) || bytes.Contains(data, []byte(`"policy_digest"`)) {
		t.Errorf("empty fields are written: %s", data)
	}
	var back IntakeRecord
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatalf("a record without the fields: %v", err)
	}
	if back.Form != "" || back.PolicyDigest != "" || back.ReviewDigest != plain.ReviewDigest {
		t.Errorf("read back: %+v", back)
	}
	full := plain
	full.Form, full.PolicyDigest = "owner", policyDigest
	data, err = json.Marshal(full)
	if err != nil {
		t.Fatal(err)
	}
	back = IntakeRecord{}
	if err := json.Unmarshal(data, &back); err != nil || back.Form != "owner" || back.PolicyDigest != policyDigest {
		t.Errorf("round trip: %v, %+v", err, back)
	}

	// A record in the form of the base: the JSON the base wrote.
	old := strings.Replace(strings.Replace(string(data), `,"form":"owner"`, "", 1), `,"policy_digest":"`+policyDigest+`"`, "", 1)
	if strings.Contains(old, "form") || strings.Contains(old, "policy_digest") {
		t.Fatalf("the old form still has a field: %s", old)
	}
	back = IntakeRecord{}
	if err := json.Unmarshal([]byte(old), &back); err != nil || back.Form != "" || back.PolicyDigest != "" {
		t.Errorf("a record of the old form: %v, %+v", err, back)
	}

	// The strict reader still refuses an unknown field, and a value of
	// either field that is not well formed.
	for name, text := range map[string]string{
		"unknown field":     strings.Replace(string(data), `"form":"owner"`, `"form":"owner","forms":"x"`, 1),
		"form not a name":   strings.Replace(string(data), `"form":"owner"`, `"form":"Owner"`, 1),
		"digest not a hash": strings.Replace(string(data), policyDigest, "xyz", 1),
	} {
		if text == string(data) {
			t.Fatalf("%s: the edit did not apply", name)
		}
		if err := json.Unmarshal([]byte(text), &IntakeRecord{}); err == nil {
			t.Errorf("%s: read", name)
		}
	}
	// And a record with such a value is not written.
	bad := full
	bad.Form = "a b"
	if err := g.store.putIntake(bad); !errors.Is(err, ErrStore) {
		t.Errorf("a record with a bad form: %v", err)
	}
}
