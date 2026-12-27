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

// otherNonce has the right form and is none that the test bench gives out.
const otherNonce = "ffffffffffffffffffffffffffffffff"

// badNonces are near the right form.
var badNonces = map[string]string{
	"31 digits":            "7d1f0c52a9e84b36a5c3e2f10b9d8e7",
	"33 digits":            "7d1f0c52a9e84b36a5c3e2f10b9d8e760",
	"upper case":           "7D1F0C52A9E84B36A5C3E2F10B9D8E76",
	"one upper-case digit": "7d1f0c52a9e84b36a5c3e2f10b9d8E76",
	"a letter beyond f":    "7d1f0c52a9e84b36a5c3e2f10b9d8g76",
	"16 digits":            "7d1f0c52a9e84b36",
	"64 digits":            strings.Repeat("7d1f0c52", 8),
	"a line end":           "7d1f0c52a9e84b36a5c3e2f10b9d8e76\n",
	"nothing":              "",
}

// TestNonceForm is about a nonce of another form that the file name and the
// field agree on. The file name is judged first, so both are tried.
func TestNonceForm(t *testing.T) {
	l := newLab(t)
	good := l.feature("one", map[string]string{"one.txt": "1\n"})
	for what, nonce := range badNonces {
		r := good
		r.Nonce = nonce
		_, err := parseRequest(nonce, []byte(form(r)))
		if f, ok := err.(*refusal); !ok || f.word != Malformed || f.detail != "nonce" {
			t.Errorf("%s: %v, want malformed (nonce)", what, err)
		}
		l.ask(file{modeFile, nonce + ".json", form(r)})
		if o := l.check()[0]; o.Word != Malformed || o.Detail != "tree" || o.Nonce != "" {
			t.Errorf("%s as a file name: %+v", what, o)
		}
	}
	r := good
	r.Nonce = otherNonce
	l.ask(file{modeFile, otherNonce + ".json", form(r)})
	l.want(l.check(), Ready)
}

// TestParseRequest is the other half of check a: the text of the request.
func TestParseRequest(t *testing.T) {
	const a, b, c = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "cccccccccccccccccccccccccccccccccccccccc"
	const nonce = "7d1f0c52a9e84b36a5c3e2f10b9d8e76"
	feature := form(Request{Version: 1, Nonce: nonce, Kind: KindFeature, Branch: "feature/a.b_c-1", Old: noneID, New: b})
	develop := form(Request{Version: 1, Nonce: nonce, Kind: KindDevelop, Branch: "develop", Old: a, New: b, Head: c, Feature: "feature/a", Members: []string{a, c}})
	for _, text := range []string{feature, develop, strings.Replace(feature, `"none"`, `"`+a+`"`, 1),
		strings.Replace(develop, `"members":["`+a+`","`+c+`"],`, "", 1), feature + "\n",
		strings.Replace(feature, "a.b_c-1", strings.Repeat("a", 63), 1),
		strings.Replace(develop, "feature/a", "feature/"+strings.Repeat("a", 63), 1)} {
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
		{feature, nonce, otherNonce, "nonce"},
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
		{feature, "feature/a.b_c-1", "feature/" + strings.Repeat("a", 64), "branch-too-long"},
		{feature, "feature/a.b_c-1", "feature/" + strings.Repeat("a", 60) + ".lock", "branch"},
		{develop, "feature/a", "feature/" + strings.Repeat("a", 64), "branch-too-long"},
		{develop, `"develop"`, `"master"`, "branch"},
		{develop, "feature/a", "develop", "branch"},
		{feature, "feature/a.b_c-1", RequestsBranch, "branch"},
		{feature, "feature/a.b_c-1", DevelopNextBranch, "branch"},
		{feature, "feature/a.b_c-1", "feature/" + DevelopNextBranch, "branch"},
		{develop, `"develop"`, `"` + DevelopNextBranch + `"`, "branch"},
		{develop, "feature/a", DevelopNextBranch, "branch"},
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
