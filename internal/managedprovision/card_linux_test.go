//go:build linux

package managedprovision

import (
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
)

// goldenCardSHA256 pins testdata/inputs-card.golden: the SHA-256 the start
// card shows as the definition's digest.
const goldenCardSHA256 = "cc163380700595e63de31441a8fa9e7facf8cb72875aef6fbee31acaaa4bf393"

// goldenCardText is the card member of the golden, written out here.
const goldenCardText = `{"definition":{"revision":"1"},"provider":{"name":"example","build":"sample 1.2.3","permission_mode":"default","class":"ask","remote_control_off":true,"workspace_hooks_off":true,"hook_settings_read_only":true},"sandbox":{"profile":"sample-profile","revision":"1","egress":"sample-egress","egress_revision":"1"},"budget":"sample budget"}`

func cardSample() Card {
	return Card{
		Definition: CardDefinition{Revision: "1"},
		Provider: CardProvider{Name: "example", Build: "sample 1.2.3", PermissionMode: "default", Class: "ask",
			RemoteControlOff: true, WorkspaceHooksOff: true, HookSettingsReadOnly: true},
		Sandbox: CardSandbox{Profile: "sample-profile", Revision: "1", Egress: "sample-egress", EgressRevision: "1"},
		Budget:  "sample budget",
	}
}

func cardGolden(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("testdata/inputs-card.golden")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// cardFile is the version 2 golden with its card member replaced by body, raw.
func cardFile(t *testing.T, body string) string {
	t.Helper()
	g := cardGolden(t)
	return g[:strings.Index(g, `,"card":`)] + `,"card":` + body + "}\n"
}

// cardDraft makes the version 2 file of the sample with the card c.
func cardDraft(c Card) ([]byte, error) {
	return DraftCard(sampleProject, sampleWorkspace, []byte(goldenInputs()), sampleAgent(), sampleProfile, c)
}

// goldenInputs is the inner inputs object of the version 1 golden.
func goldenInputs() string {
	b, err := os.ReadFile("testdata/inputs.golden")
	if err != nil {
		panic(err)
	}
	g := string(b)
	i, j := strings.Index(g, `"inputs":`)+len(`"inputs":`), strings.Index(g, `,"agent":`)
	return g[i:j]
}

// kv is one member of an ordered JSON object; v is the raw JSON of a leaf or a
// nested []kv.
type kv struct {
	k string
	v any
}

func render(o []kv) string {
	parts := make([]string, len(o))
	for i, m := range o {
		if sub, ok := m.v.([]kv); ok {
			parts[i] = `"` + m.k + `":` + render(sub)
		} else {
			parts[i] = `"` + m.k + `":` + m.v.(string)
		}
	}
	return "{" + strings.Join(parts, ",") + "}"
}

func cardTree() []kv {
	return []kv{
		{"definition", []kv{{"revision", `"1"`}}},
		{"provider", []kv{{"name", `"example"`}, {"build", `"sample 1.2.3"`}, {"permission_mode", `"default"`}, {"class", `"ask"`},
			{"remote_control_off", `true`}, {"workspace_hooks_off", `true`}, {"hook_settings_read_only", `true`}}},
		{"sandbox", []kv{{"profile", `"sample-profile"`}, {"revision", `"1"`}, {"egress", `"sample-egress"`}, {"egress_revision", `"1"`}}},
		{"budget", `"sample budget"`},
	}
}

// edit applies f to the object at path (empty: the card itself) and returns the
// edited copy.
func edit(o []kv, path []string, f func([]kv) []kv) []kv {
	if len(path) == 0 {
		return f(append([]kv(nil), o...))
	}
	out := append([]kv(nil), o...)
	for i, m := range out {
		if sub, ok := m.v.([]kv); ok && m.k == path[0] {
			out[i].v = edit(sub, path[1:], f)
		}
	}
	return out
}

// leafPaths are the path of every member of the card, groups and leaves.
func leafPaths() (paths [][]string) {
	var walk func(o []kv, prefix []string)
	walk = func(o []kv, prefix []string) {
		for _, m := range o {
			p := append(append([]string(nil), prefix...), m.k)
			paths = append(paths, p)
			if sub, ok := m.v.([]kv); ok {
				walk(sub, p)
			}
		}
	}
	walk(cardTree(), nil)
	return
}

// setLeaf returns the card tree with the leaf at path set to the raw JSON.
func setLeaf(path []string, raw string) []kv {
	return edit(cardTree(), path[:len(path)-1], func(o []kv) []kv {
		for i := range o {
			if o[i].k == path[len(path)-1] {
				o[i].v = raw
			}
		}
		return o
	})
}

func quote(s string) string { return `"` + s + `"` }

func init() {
	inputsCases["CardGoldenRoundTrip"] = func(t *testing.T) {
		g, v1 := cardGolden(t), golden(t)
		if render(cardTree()) != goldenCardText {
			t.Fatal("the test's card tree is not the golden's card")
		}
		if want := strings.Replace(strings.TrimSuffix(v1, "}\n"), `{"version":1,`, `{"version":2,`, 1) + `,"card":` + goldenCardText + "}\n"; g != want {
			t.Error("the version 2 golden is not inputs.golden with the version changed and the card added")
		}
		if !strings.HasSuffix(g, "\n") || strings.Count(g, "\n") != 1 || strings.Contains(g, "\r") {
			t.Error("the golden is not one line with one final LF")
		}
		m, err := Decode([]byte(g))
		if err != nil || m.Card == nil || !reflect.DeepEqual(*m.Card, cardSample()) {
			t.Fatalf("Decode = %+v, %v", m.Card, err)
		}
		again, err := Encode(m)
		drafted, err2 := cardDraft(cardSample())
		if err != nil || err2 != nil || string(again) != g || string(drafted) != g {
			t.Errorf("a form differs from the golden: %v %v", err, err2)
		}
		if got := Digest([]byte(g)); got != goldenCardSHA256 {
			t.Errorf("Digest = %s, want the pin", got)
		}
	}
	inputsCases["VersionOneUnchanged"] = func(t *testing.T) {
		g := golden(t)
		m, err := Decode([]byte(g))
		if err != nil || m.Card != nil {
			t.Fatalf("Decode = %+v, %v, want no card", m.Card, err)
		}
		again, err := Encode(m)
		drafted, err2 := Draft(sampleProject, sampleWorkspace, m.Inputs, sampleAgent(), sampleProfile)
		if err != nil || err2 != nil || string(again) != g || string(drafted) != g {
			t.Errorf("a form differs from the golden: %v %v", err, err2)
		}
		if got := Digest([]byte(g)); got != goldenSHA256 {
			t.Errorf("Digest = %s, want the version 1 pin", got)
		}
	}
	inputsCases["CardOnlyInVersionTwo"] = func(t *testing.T) {
		g1, g2 := golden(t), cardGolden(t)
		for name, s := range map[string]string{
			"version 1 with a card":      strings.Replace(g2, `{"version":2,`, `{"version":1,`, 1),
			"version 1 with a null card": strings.TrimSuffix(g1, "}\n") + `,"card":null}` + "\n",
			"version 2 without a card":   strings.Replace(g1, `{"version":1,`, `{"version":2,`, 1),
			"version 2 with a null card": strings.Replace(strings.TrimSuffix(g1, "}\n")+`,"card":null}`+"\n", `{"version":1,`, `{"version":2,`, 1),
			"version 3 with a card":      strings.Replace(g2, `{"version":2,`, `{"version":3,`, 1),
			"version 0 with a card":      strings.Replace(g2, `{"version":2,`, `{"version":0,`, 1),
		} {
			_, err := Decode([]byte(s))
			refused(t, name, err, ErrInvalid)
		}
	}
	inputsCases["CardFormRefused"] = func(t *testing.T) {
		decodes := func(what string, body string) {
			t.Helper()
			_, err := Decode([]byte(cardFile(t, body)))
			refused(t, what, err, ErrInvalid)
		}
		for _, p := range leafPaths() {
			name := strings.Join(p, ".")
			decodes("missing "+name, render(edit(cardTree(), p[:len(p)-1], func(o []kv) (out []kv) {
				for _, m := range o {
					if m.k != p[len(p)-1] {
						out = append(out, m)
					}
				}
				return
			})))
			decodes("null "+name, render(setLeaf(p, "null")))
		}
		for _, p := range [][]string{nil, {"definition"}, {"provider"}, {"sandbox"}} {
			decodes("an unknown member in "+strings.Join(p, "."), render(edit(cardTree(), p, func(o []kv) []kv { return append(o, kv{"zzmark", "1"}) })))
			if len(p) == 0 || p[0] != "definition" {
				decodes("members out of order in "+strings.Join(p, "."), render(edit(cardTree(), p, func(o []kv) []kv { o[0], o[1] = o[1], o[0]; return o })))
			}
		}
		decodes("a repeated member", strings.Replace(goldenCardText, `"budget":"sample budget"`, `"budget":"sample budget","budget":"sample budget"`, 1))
		decodes("another case", strings.Replace(goldenCardText, `"budget"`, `"Budget"`, 1))

		type member struct {
			name  string
			path  []string
			draft func(*Card, string)
		}
		revisions := []member{
			{"definition.revision", []string{"definition", "revision"}, func(c *Card, v string) { c.Definition.Revision = v }},
			{"sandbox.revision", []string{"sandbox", "revision"}, func(c *Card, v string) { c.Sandbox.Revision = v }},
			{"sandbox.egress_revision", []string{"sandbox", "egress_revision"}, func(c *Card, v string) { c.Sandbox.EgressRevision = v }},
		}
		mode := member{"provider.permission_mode", []string{"provider", "permission_mode"}, func(c *Card, v string) { c.Provider.PermissionMode = v }}
		words := []member{
			{"provider.name", []string{"provider", "name"}, func(c *Card, v string) { c.Provider.Name = v }},
			{"provider.class", []string{"provider", "class"}, func(c *Card, v string) { c.Provider.Class = v }},
		}
		labels := []member{
			{"provider.build", []string{"provider", "build"}, func(c *Card, v string) { c.Provider.Build = v }},
			{"sandbox.profile", []string{"sandbox", "profile"}, func(c *Card, v string) { c.Sandbox.Profile = v }},
			{"sandbox.egress", []string{"sandbox", "egress"}, func(c *Card, v string) { c.Sandbox.Egress = v }},
			{"budget", []string{"budget"}, func(c *Card, v string) { c.Budget = v }},
		}
		both := func(m member, what, v string) {
			t.Helper()
			c := cardSample()
			m.draft(&c, v)
			_, err := cardDraft(c)
			refused(t, "draft with "+what+" in "+m.name, err, ErrInvalid)
			decodes(what+" in "+m.name, render(setLeaf(m.path, quote(v))))
		}
		for _, m := range revisions {
			for _, v := range []string{"01", "-1", "1.0", "x", "", "+1", "18446744073709551616", " 1"} {
				both(m, "revision "+v, v)
			}
		}
		for _, m := range append(words, mode) {
			for _, v := range []string{"a b", strings.Repeat("a", 33), "", "a_b", "a/b", "a.b", "a\u212ab"} {
				both(m, "word "+v, v)
			}
		}
		// Capitals are for the mode alone.
		for _, m := range words {
			for _, v := range []string{"Upper", "sampleEdits", "Z"} {
				both(m, "word "+v, v)
			}
		}
		both(mode, "33 capitals", strings.Repeat("A", 33))
		for _, m := range labels {
			for _, v := range []string{"", strings.Repeat("a", 97), `a"b`, `a\b`, "a<b", "a>b", "a&b", "a\x01b", "a\x7fb", "aéb", "a\nb"} {
				both(m, "label "+strings.ToValidUTF8(v, "?"), v)
			}
		}
		// The bounds themselves are accepted, by Draft and by Decode.
		for _, c := range []Card{
			func() Card {
				c := cardSample()
				c.Definition.Revision, c.Sandbox.Revision, c.Sandbox.EgressRevision = "0", "18446744073709551615", "0"
				return c
			}(),
			func() Card {
				c := cardSample()
				w := strings.Repeat("a", 32)
				c.Provider.Name, c.Provider.PermissionMode, c.Provider.Class = w, strings.Repeat("0-", 16), w
				l := strings.Repeat("x y", 32)
				c.Provider.Build, c.Sandbox.Profile, c.Sandbox.Egress, c.Budget = l, l, l, l
				return c
			}(),
			func() Card {
				c := cardSample()
				c.Provider.PermissionMode = "ABCDEFGHIJKLMNOPQRSTUVWXYZ-a0z9b"
				return c
			}(),
		} {
			raw, err := cardDraft(c)
			if err != nil {
				t.Errorf("a bound is refused: %v", err)
				continue
			}
			if m, err := Decode(raw); err != nil || !reflect.DeepEqual(*m.Card, c) {
				t.Errorf("a bound does not round-trip: %v", err)
			}
		}
	}
	inputsCases["CardRulesMustBeTrue"] = func(t *testing.T) {
		for _, rule := range []string{"remote_control_off", "workspace_hooks_off", "hook_settings_read_only"} {
			c := cardSample()
			switch rule {
			case "remote_control_off":
				c.Provider.RemoteControlOff = false
			case "workspace_hooks_off":
				c.Provider.WorkspaceHooksOff = false
			default:
				c.Provider.HookSettingsReadOnly = false
			}
			_, err := cardDraft(c)
			refused(t, "draft with "+rule+" false", err, ErrInvalid)
			_, err = Decode([]byte(cardFile(t, render(setLeaf([]string{"provider", rule}, "false")))))
			refused(t, "decode with "+rule+" false", err, ErrInvalid)
			_, err = Decode([]byte(cardFile(t, render(setLeaf([]string{"provider", rule}, `"true"`)))))
			refused(t, "decode with "+rule+` "true"`, err, ErrInvalid)
		}
	}
	inputsCases["CardErrorsCarryNoValue"] = func(t *testing.T) {
		bad := map[string]func(*Card){
			"revision":   func(c *Card) { c.Definition.Revision = "zzmark" },
			"sandbox":    func(c *Card) { c.Sandbox.Revision = "zzmark01" },
			"egress rev": func(c *Card) { c.Sandbox.EgressRevision = "zzmark/" },
			"name":       func(c *Card) { c.Provider.Name = "zzmarkUPPER" },
			"mode":       func(c *Card) { c.Provider.PermissionMode = "zzmark mode" },
			"class":      func(c *Card) { c.Provider.Class = "zzmark/class" },
			"build":      func(c *Card) { c.Provider.Build = `zzmark"` },
			"profile":    func(c *Card) { c.Sandbox.Profile = "zzmark<" },
			"egress":     func(c *Card) { c.Sandbox.Egress = "zzmark" + strings.Repeat("a", 96) },
			"budget":     func(c *Card) { c.Budget = "zzmark\\" },
			"rule":       func(c *Card) { c.Provider.RemoteControlOff = false; c.Budget = "zzmark" },
		}
		for name, f := range bad {
			c := cardSample()
			f(&c)
			_, err := cardDraft(c)
			refused(t, "draft: "+name, err, ErrInvalid)
		}
		for name, body := range map[string]string{
			"null":          strings.Replace(goldenCardText, `"budget":"sample budget"`, `"budget":null`, 1),
			"an unknown":    strings.Replace(goldenCardText, `"budget":"sample budget"`, `"zzmark":"zzmark"`, 1),
			"a marked word": strings.Replace(goldenCardText, `"name":"example"`, `"name":"zzmark/Name"`, 1),
			"a marked rule": strings.Replace(goldenCardText, `"class":"ask","remote_control_off":true`, `"class":"zzmark","remote_control_off":false`, 1),
		} {
			_, err := Decode([]byte(cardFile(t, body)))
			refused(t, "decode: "+name, err, ErrInvalid)
		}
	}
	inputsCases["ReadTakesVersionTwo"] = func(t *testing.T) {
		tr := newTree(t)
		tr.put(inputsRel, []byte(cardGolden(t)), 0o644)
		m, raw, err := Read(tr.rule, "/"+inputsRel)
		if err != nil || m.Card == nil || !reflect.DeepEqual(*m.Card, cardSample()) || string(raw) != cardGolden(t) || Digest(raw) != goldenCardSHA256 {
			t.Fatalf("Read = %+v, %v", m.Card, err)
		}
		other := newTree(t)
		other.put(inputsRel, []byte(cardGolden(t)), 0o644)
		other.rule.Owner++
		_, _, err = Read(other.rule, "/"+inputsRel)
		refused(t, "another owner", err, ErrRule)
		loose := newTree(t)
		loose.put(inputsRel, []byte(cardGolden(t)), 0o664)
		_, _, err = Read(loose.rule, "/"+inputsRel)
		refused(t, "mode 0664", err, ErrRule)
		linked := newTree(t)
		linked.put(inputsRel+".real", []byte(cardGolden(t)), 0o644)
		linked.must(os.Symlink("lead.json.real", linked.at(inputsRel)))
		_, _, err = Read(linked.rule, "/"+inputsRel)
		refused(t, "a link", err, ErrRule)
		// A version 2 file for another project at the path is the path's key error.
		wrong := newTree(t)
		wrong.must(os.Mkdir(wrong.at("inputs/other"), 0o755))
		wrong.put("inputs/other/lead.json", []byte(cardGolden(t)), 0o644)
		_, _, err = Read(wrong.rule, "/inputs/other/lead.json")
		refused(t, "another project", err, ErrKey)
		if errors.Is(err, ErrInvalid) {
			t.Error("another project is not a format error")
		}
	}
}
