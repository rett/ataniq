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

	"ataniq/internal/intake/verify"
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
	g.record(func(r *verify.Result) { r.PolicyDigest = policyDigest })
	review := Request{BaseRef: upstreamRef, TipRef: leadRef, Ordinary: docsOnly, OrdinaryID: policyDigest, Strict: true}
	rev, err := Inspect(context.Background(), s.source(), review)
	if err != nil {
		t.Fatal(err)
	}
	plan := verify.PlanDigest(testGates)
	req := g.req(rev)
	req.Review = review
	for name, mod := range map[string]func(*IntegrateRequest){
		"a form outside the two":         func(r *IntegrateRequest) { r.Form = "Ordinary" },
		"another form":                   func(r *IntegrateRequest) { r.Form = "lead" },
		"a form without a digest":        func(r *IntegrateRequest) { r.PolicyDigest = "" },
		"a digest without a form":        func(r *IntegrateRequest) { r.Form = "" },
		"a digest that is not a SHA-256": func(r *IntegrateRequest) { r.PolicyDigest = strings.Repeat("E", 64) },
		"a short digest":                 func(r *IntegrateRequest) { r.PolicyDigest = "abc" },
		"a digest of another policy":     func(r *IntegrateRequest) { r.PolicyDigest = strings.Repeat("f", 64) },
		"no plan digest":                 func(r *IntegrateRequest) { r.PlanDigest = "" },
		"a plan digest that is no hash":  func(r *IntegrateRequest) { r.PlanDigest = "plan" },
		"the newest pass ran another plan": func(r *IntegrateRequest) {
			r.PlanDigest = verify.PlanDigest([]verify.Gate{{Name: "other", Argv: []string{"/bin/sh", "-c", "true"}}})
		},
	} {
		bad := req
		bad.Form, bad.PolicyDigest, bad.PlanDigest = FormOrdinary, policyDigest, plan
		mod(&bad)
		_, err := Integrate(context.Background(), s.source(), bad)
		if err == nil {
			t.Errorf("%s: integrated", name)
		}
		if name == "the newest pass ran another plan" && !errors.Is(err, ErrNotVerified) {
			t.Errorf("%s: %v, want ErrNotVerified", name, err)
		}
		if got := g.id(upstreamRef); got != s.base {
			t.Fatalf("%s: the target moved to %s", name, got)
		}
	}
	// The lookup a command uses to show the pass is Integrate's own.
	newest, err := NewestVerification(g.store, testProject, rev)
	if err != nil || newest.PlanDigest != plan || newest.Tip != s.tip {
		t.Fatalf("NewestVerification: %v, %+v", err, newest)
	}
	req.Form, req.PolicyDigest, req.PlanDigest = FormOrdinary, policyDigest, plan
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
	plain.Form, plain.PolicyDigest, plain.Verification.PolicyDigest = "", "", ""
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
		"unknown field":       strings.Replace(string(data), `"form":"owner"`, `"form":"owner","forms":"x"`, 1),
		"form not one of two": strings.Replace(string(data), `"form":"owner"`, `"form":"Owner"`, 1),
		"digest not a hash":   strings.Replace(string(data), policyDigest, "xyz", 1),
		"form alone":          strings.Replace(string(data), `,"policy_digest":"`+policyDigest+`"`, "", 1),
		"digest alone":        strings.Replace(string(data), `,"form":"owner"`, "", 1),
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
	bad.Form = "lead"
	if err := g.store.putIntake(bad); !errors.Is(err, ErrStore) {
		t.Errorf("a record with a bad form: %v", err)
	}
	bad = full
	bad.PolicyDigest = ""
	if err := g.store.putIntake(bad); !errors.Is(err, ErrStore) {
		t.Errorf("a record with a form and no digest: %v", err)
	}
}
