package pushrequest

import (
	"encoding/json"
	"strings"
	"testing"
)

// form writes a request with exactly the keys of its kind.
func form(r Request) string {
	m := map[string]any{"version": r.Version, "nonce": r.Nonce, "kind": r.Kind, "branch": r.Branch, "old": r.Old, "new": r.New}
	if r.Kind == KindDevelop {
		m["head"], m["feature"] = r.Head, r.Feature
		if r.Members != nil {
			m["members"] = r.Members
		}
	}
	data, _ := json.Marshal(m)
	return string(data)
}

// TestParseRequest is the other half of check a: the text of the request.
func TestParseRequest(t *testing.T) {
	const a, b, c = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "cccccccccccccccccccccccccccccccccccccccc"
	const nonce = "nonce00000000001"
	feature := form(Request{Version: 1, Nonce: nonce, Kind: KindFeature, Branch: "feature/a.b_c-1", Old: noneID, New: b})
	develop := form(Request{Version: 1, Nonce: nonce, Kind: KindDevelop, Branch: "develop", Old: a, New: b, Head: c, Feature: "feature/a", Members: []string{a, c}})
	for _, text := range []string{feature, develop, strings.Replace(feature, `"none"`, `"`+a+`"`, 1),
		strings.Replace(develop, `"members":["`+a+`","`+c+`"],`, "", 1), feature + "\n"} {
		if r, err := parseRequest(nonce, []byte(text)); err != nil || r.New != b {
			t.Errorf("%s: %v", text, err)
		}
	}
	for _, tc := range []struct{ text, old, new, detail string }{
		{"", "", "", "form"},
		{"[]", "", "", "form"},
		{feature, "{", `{"kind":"push-feature",`, "form"},
		{feature, "{", `{"KIND":"push-develop",`, "form"},
		{feature, `"new"`, `"New"`, "form"},
		{feature, "{", `{"force":true,`, "form"},
		{feature, "{", `{"head":"` + a + `",`, "form"},
		{feature, `"none"`, "null", "form"},
		{feature, "}", "}{}", "form"},
		{feature, `"push-feature"`, `"push-master"`, "kind"},
		{feature, `"push-feature"`, `""`, "kind"},
		{feature, `"push-feature"`, `"letters"`, "kind"},
		{feature, `"version":1`, `"version":2`, "version"},
		{feature, nonce, "nonce00000000002", "nonce"},
		{feature, b, "develop", "commit"},
		{feature, b, "bbbbbbb", "commit"},
		{feature, b, strings.Repeat("b", 64), "commit"},
		{feature, b, strings.ToUpper(b), "commit"},
		{feature, `"none"`, `"` + b + `"`, "commit"},
		{feature, `"none"`, `""`, "commit"},
		{feature, "feature/a.b_c-1", "develop", "branch"},
		{feature, "feature/a.b_c-1", "master", "branch"},
		{feature, "feature/a.b_c-1", "release/1.0", "branch"},
		{feature, "feature/a.b_c-1", "feature/a b", "branch"},
		{feature, "feature/a.b_c-1", "feature/-a", "branch"},
		{feature, "feature/a.b_c-1", "-feature/a", "branch"},
		{feature, "feature/a.b_c-1", "feature/", "branch"},
		{feature, "feature/a.b_c-1", "feature/a/b", "branch"},
		{feature, "feature/a.b_c-1", "feature/a..b", "branch"},
		{feature, "feature/a.b_c-1", "feature/a.lock", "branch"},
		{feature, "feature/a.b_c-1", "feature/a.", "branch"},
		{feature, "feature/a.b_c-1", "feature/a:master", "branch"},
		{feature, "feature/a.b_c-1", `feature/a\n`, "branch"},
		{feature, "feature/a.b_c-1", "refs/heads/feature/a", "branch"},
		{feature, "feature/a.b_c-1", "feature/" + strings.Repeat("a", 101), "branch"},
		{develop, `"develop"`, `"master"`, "branch"},
		{develop, "feature/a", "develop", "branch"},
		{develop, `"old":"` + a + `"`, `"old":"none"`, "commit"},
		{develop, `"head":"` + c, `"head":"` + a, "commit"},
		{develop, `"head":"` + c, `"head":"` + b, "commit"},
		{develop, `"head":"` + c + `",`, "", "form"},
		{develop, `["` + a, `["` + b + `","` + a, "members"},
		{develop, `["` + a, `["` + c, "members"},
		{develop, `["` + a, `["feature/a`, "members"},
	} {
		text := tc.text
		if tc.old != "" {
			if !strings.Contains(text, tc.old) {
				t.Fatalf("the case %q changes nothing", tc.old)
			}
			text = strings.Replace(text, tc.old, tc.new, 1)
		}
		_, err := parseRequest(nonce, []byte(text))
		r, ok := err.(*refusal)
		if !ok || r.word != Malformed || r.detail != tc.detail {
			t.Errorf("%s: %v, want malformed (%s)", text, err, tc.detail)
		}
	}
	for _, kind := range []string{"letter", "letter-owner"} {
		_, err := parseRequest(nonce, []byte(`{"kind":"`+kind+`","anything":[1]}`))
		if r, ok := err.(*refusal); !ok || r.word != NotSupported {
			t.Errorf("%s: %v", kind, err)
		}
	}
}
