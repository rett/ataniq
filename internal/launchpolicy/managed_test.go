package launchpolicy

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/pack/packtest"
)

// The cases of TestN4 are registered by the files of the package, so that a
// slice of the work brings its own cases and the one test name stays.
type n4Case struct {
	name string
	run  func(*testing.T)
}

var n4Cases []n4Case

func n4(name string, run func(*testing.T)) { n4Cases = append(n4Cases, n4Case{name, run}) }

func TestN4(t *testing.T) {
	for _, c := range n4Cases {
		t.Run(c.name, c.run)
	}
}

// ctl builds one control row; kv are further members, as key and value pairs.
func ctl(by string, kv ...any) obj {
	c := obj{"by": by, "evidence": obj{"source": "doc", "ref": "manual/1"}}
	for i := 0; i < len(kv); i += 2 {
		c[kv[i].(string)] = kv[i+1]
	}
	return c
}

// exactForm is an exact option required for both kinds.
func exactForm(id, token string) obj {
	return obj{"id": id, "shape": "exact", "token": token, "kinds": obj{"lead": "required", "coordinator": "required"}, "evidence": obj{"source": "doc", "ref": "manual/1"}}
}

// fileRole adds a files row whose one required entry turns a feature off.
func fileRole(d obj, role string) {
	rows := append(d["files"].([]any), obj{"path_role": role, "allowed": []any{}, "required": []any{obj{"path": []any{"off", role}, "type": "bool", "text": "true"}}})
	slices.SortFunc(rows, func(a, b any) int {
		return strings.Compare(a.(obj)["path_role"].(string), b.(obj)["path_role"].(string))
	})
	d["files"] = rows
}

// addRefused adds a refused exact option, keeping the list sorted.
func addRefused(d obj, token string) {
	rows := append(d["refused"].([]any), obj{"token": token, "reason": "remote"})
	slices.SortFunc(rows, func(a, b any) int {
		x, y := a.(obj), b.(obj)
		return strings.Compare(cmpText(x), cmpText(y))
	})
	d["refused"] = rows
}
func cmpText(o obj) string {
	s, _ := o["token"].(string)
	p, _ := o["prefix"].(string)
	return s + p
}

// managedDocument is the alpha policy with the rows a managed member names: a
// files row per file role and an exact option per form role.
func managedDocument(t *testing.T) obj {
	t.Helper()
	d := tree(t, packtest.AlphaPolicy())
	for _, role := range []string{"hooks", "perm", "plan", "rc"} {
		fileRole(d, role)
	}
	addForm(d, exactForm("ask-off", "--ask-off"))
	addForm(d, exactForm("rc-off", "--rc-off"))
	addRefused(d, "--remote-control")
	d["managed"] = obj{
		"remote_control":             ctl("file", "path_role", "rc", "path", []any{"off", "rc"}, "spellings", []any{"--remote-control"}),
		"workspace_hooks":            ctl("file", "path_role", "hooks", "path", []any{"off", "hooks"}),
		"workspace_permission_rules": ctl("file", "path_role", "perm", "path", []any{"off", "perm"}),
		"dialogs": obj{
			"mcp":           ctl("none"),
			"plan_approval": ctl("file", "path_role", "plan", "path", []any{"off", "plan"}),
			"question":      ctl("form", "form", "ask-off"),
			"trust":         ctl("absent"),
		},
	}
	return d
}

func byRCForm(d obj)           { managedRulesOf(d)["remote_control"] = ctl("form", "form", "rc-off") }
func managedRulesOf(d obj) obj { return d["managed"].(obj) }
func dialogsOf(d obj) obj      { return managedRulesOf(d)["dialogs"].(obj) }

func init() {
	n4("ManagedMemberStrict", func(t *testing.T) {
		if _, err := Decode(wire(t, managedDocument(t)), packtest.AlphaHelp()); err != nil {
			t.Fatal(err)
		}
		cases := map[string]func(obj){
			"unknown member":           func(d obj) { managedRulesOf(d)["extra"] = true },
			"unknown control member":   func(d obj) { managedRulesOf(d)["remote_control"].(obj)["extra"] = true },
			"unknown dialogs member":   func(d obj) { dialogsOf(d)["extra"] = ctl("none") },
			"unknown dialog":           func(d obj) { dialogsOf(d)["elicitation"] = ctl("none") },
			"null member":              func(d obj) { d["managed"] = nil },
			"null dialogs":             func(d obj) { managedRulesOf(d)["dialogs"] = nil },
			"null control":             func(d obj) { managedRulesOf(d)["remote_control"] = nil },
			"null by":                  func(d obj) { managedRulesOf(d)["remote_control"].(obj)["by"] = nil },
			"null path":                func(d obj) { managedRulesOf(d)["remote_control"].(obj)["path"] = nil },
			"null spellings":           func(d obj) { managedRulesOf(d)["remote_control"].(obj)["spellings"] = nil },
			"empty member":             func(d obj) { d["managed"] = obj{} },
			"missing control":          func(d obj) { delete(managedRulesOf(d), "remote_control") },
			"missing hooks":            func(d obj) { delete(managedRulesOf(d), "workspace_hooks") },
			"missing permission rules": func(d obj) { delete(managedRulesOf(d), "workspace_permission_rules") },
			"missing dialogs":          func(d obj) { delete(managedRulesOf(d), "dialogs") },
			"missing dialog":           func(d obj) { delete(dialogsOf(d), "mcp") },
			"missing plan dialog":      func(d obj) { delete(dialogsOf(d), "plan_approval") },
			"missing question dialog":  func(d obj) { delete(dialogsOf(d), "question") },
			"missing trust dialog":     func(d obj) { delete(dialogsOf(d), "trust") },
			"unknown by":               func(d obj) { managedRulesOf(d)["remote_control"].(obj)["by"] = "other" },
			"missing by":               func(d obj) { delete(managedRulesOf(d)["remote_control"].(obj), "by") },
			"file unknown role":        func(d obj) { managedRulesOf(d)["remote_control"].(obj)["path_role"] = "missing" },
			"file without role":        func(d obj) { delete(managedRulesOf(d)["remote_control"].(obj), "path_role") },
			"file without path":        func(d obj) { delete(managedRulesOf(d)["remote_control"].(obj), "path") },
			"file other path":          func(d obj) { managedRulesOf(d)["remote_control"].(obj)["path"] = []any{"off", "other"} },
			"file allowed path": func(d obj) {
				managedRulesOf(d)["remote_control"].(obj)["path_role"] = "agent"
				managedRulesOf(d)["remote_control"].(obj)["path"] = []any{"name"}
			},
			"file typed index path":     func(d obj) { managedRulesOf(d)["remote_control"].(obj)["path"] = []any{"off", 0} },
			"file carries form":         func(d obj) { managedRulesOf(d)["remote_control"].(obj)["form"] = "rc-off" },
			"form unknown":              func(d obj) { managedRulesOf(d)["remote_control"] = ctl("form", "form", "missing") },
			"form executable":           func(d obj) { managedRulesOf(d)["remote_control"] = ctl("form", "form", "bin") },
			"form prefixed":             func(d obj) { managedRulesOf(d)["remote_control"] = ctl("form", "form", "mode") },
			"form optional":             func(d obj) { managedRulesOf(d)["remote_control"] = ctl("form", "form", "quiet") },
			"form repeated":             func(d obj) { managedRulesOf(d)["remote_control"] = ctl("form", "form", "tag") },
			"form without id":           func(d obj) { managedRulesOf(d)["remote_control"] = ctl("form") },
			"form empty id":             func(d obj) { managedRulesOf(d)["remote_control"] = ctl("form", "form", "") },
			"form one kind":             func(d obj) { byRCForm(d); delete(formRow(d, "rc-off")["kinds"].(obj), "coordinator") },
			"form optional coordinator": func(d obj) { byRCForm(d); formRow(d, "rc-off")["kinds"].(obj)["coordinator"] = "optional" },
			"form narrower than binary": func(d obj) { byRCForm(d); formRow(d, "rc-off")["transports"] = []any{"terminal"} },
			"form carries role":         func(d obj) { managedRulesOf(d)["remote_control"] = ctl("form", "form", "rc-off", "path_role", "rc") },
			"form carries path": func(d obj) {
				managedRulesOf(d)["remote_control"] = ctl("form", "form", "rc-off", "path", []any{"off", "rc"})
			},
			"absent carries role": func(d obj) { managedRulesOf(d)["remote_control"] = ctl("absent", "path_role", "rc") },
			"absent carries path": func(d obj) { managedRulesOf(d)["remote_control"] = ctl("absent", "path", []any{"off", "rc"}) },
			"absent carries form": func(d obj) { managedRulesOf(d)["remote_control"] = ctl("absent", "form", "rc-off") },
			"none carries role":   func(d obj) { dialogsOf(d)["mcp"] = ctl("none", "path_role", "rc") },
			"none carries path":   func(d obj) { dialogsOf(d)["mcp"] = ctl("none", "path", []any{"off", "rc"}) },
			"none carries form":   func(d obj) { dialogsOf(d)["mcp"] = ctl("none", "form", "rc-off") },
			"empty spellings":     func(d obj) { managedRulesOf(d)["remote_control"].(obj)["spellings"] = []any{} },
			"repeated spellings": func(d obj) {
				addRefused(d, "--remote")
				managedRulesOf(d)["remote_control"].(obj)["spellings"] = []any{"--remote", "--remote"}
			},
			"unsorted spellings": func(d obj) {
				addRefused(d, "--remote")
				managedRulesOf(d)["remote_control"].(obj)["spellings"] = []any{"--remote-control", "--remote"}
			},
			"spelling not refused": func(d obj) { managedRulesOf(d)["remote_control"].(obj)["spellings"] = []any{"--other"} },
			"spelling is a form":   func(d obj) { managedRulesOf(d)["remote_control"].(obj)["spellings"] = []any{"--quiet"} },
			"spelling on a dialog": func(d obj) { dialogsOf(d)["trust"].(obj)["spellings"] = []any{"--nothing"} },
			"help evidence": func(d obj) {
				managedRulesOf(d)["remote_control"].(obj)["evidence"] = obj{"source": "help", "scope": "main", "line": 1}
			},
			"pending evidence on a recorded policy": func(d obj) { managedRulesOf(d)["remote_control"].(obj)["evidence"] = obj{"source": "pending"} },
			"doc without ref":                       func(d obj) { managedRulesOf(d)["remote_control"].(obj)["evidence"] = obj{"source": "doc"} },
			"doc with line": func(d obj) {
				managedRulesOf(d)["remote_control"].(obj)["evidence"] = obj{"source": "doc", "ref": "m", "line": 1}
			},
			"unknown evidence": func(d obj) { managedRulesOf(d)["remote_control"].(obj)["evidence"] = obj{"source": "memory"} },
			"missing evidence": func(d obj) { delete(managedRulesOf(d)["remote_control"].(obj), "evidence") },
			"dialog evidence": func(d obj) {
				dialogsOf(d)["trust"].(obj)["evidence"] = obj{"source": "help", "scope": "main", "line": 1}
			},
		}
		for name, mutate := range cases {
			t.Run(name, func(t *testing.T) {
				d := managedDocument(t)
				mutate(d)
				if _, err := Decode(wire(t, d), packtest.AlphaHelp()); err == nil {
					t.Fatal("accepted an invalid managed member")
				}
			})
		}
		// A separator and a prefixed form are not controls (beta has a separator).
		for _, id := range []string{"sep", "mode", "model", "bin"} {
			d := tree(t, packtest.BetaPolicy())
			d["managed"] = betaManaged(ctl("form", "form", id))
			if _, err := Decode(wire(t, d), packtest.BetaHelp()); err == nil {
				t.Fatalf("accepted form %s as a control", id)
			}
		}
		d := tree(t, packtest.BetaPolicy())
		narrow := exactForm("rc-off", "--rc-off")
		narrow["transports"] = []any{"protocol"}
		addForm(d, narrow)
		d["managed"] = betaManaged(ctl("form", "form", "rc-off"))
		if _, err := Decode(wire(t, d), packtest.BetaHelp()); err != nil {
			t.Fatal(err)
		}
		// Accepted shapes the rules leave open.
		for name, mutate := range map[string]func(obj){
			"spellings on absent": func(d obj) {
				managedRulesOf(d)["workspace_hooks"] = ctl("absent", "spellings", []any{"--remote-control"})
			},
			"spellings on none": func(d obj) {
				managedRulesOf(d)["workspace_hooks"] = ctl("none", "spellings", []any{"--remote-control"})
			},
			"every control none": func(d obj) {
				for _, n := range []string{"remote_control", "workspace_hooks", "workspace_permission_rules"} {
					managedRulesOf(d)[n] = ctl("none")
				}
			},
			"two controls on one file": func(d obj) {
				managedRulesOf(d)["workspace_hooks"] = ctl("file", "path_role", "rc", "path", []any{"off", "rc"})
			},
			"form listing both transports": func(d obj) { formRow(d, "rc-off")["transports"] = []any{"protocol", "terminal"} },
		} {
			t.Run("accepts "+name, func(t *testing.T) {
				d := managedDocument(t)
				mutate(d)
				if _, err := Decode(wire(t, d), packtest.AlphaHelp()); err != nil {
					t.Fatal(err)
				}
			})
		}
		// Pending evidence is legal only while the policy is unrecorded.
		d = managedDocument(t)
		managedRulesOf(d)["remote_control"].(obj)["evidence"] = obj{"source": "pending"}
		if _, err := Decode(unrecorded(t, wire(t, d)), packtest.AlphaHelp()); err != nil {
			t.Fatal(err)
		}
		d = managedDocument(t)
		managedRulesOf(d)["remote_control"].(obj)["evidence"] = obj{"source": "pending", "ref": "x"}
		if _, err := Decode(unrecorded(t, wire(t, d)), packtest.AlphaHelp()); err == nil {
			t.Fatal("accepted a pending locator with a reference")
		}
	})

	n4("AbsentManagedKeepsCanonical", func(t *testing.T) {
		for _, fixture := range []struct{ gold, help []byte }{
			{packtest.AlphaPolicy(), packtest.AlphaHelp()},
			{packtest.BetaPolicy(), packtest.BetaHelp()},
			{packtest.TinyPolicy(), packtest.AlphaHelp()},
		} {
			var spaced bytes.Buffer
			if err := json.Indent(&spaced, fixture.gold, "", "  "); err != nil {
				t.Fatal(err)
			}
			p := decode(t, spaced.Bytes(), fixture.help)
			if !bytes.Equal(Canonical(p), fixture.gold) || bytes.Contains(Canonical(p), []byte(`"managed"`)) {
				t.Fatalf("wrong canonical bytes:\n%s", Canonical(p))
			}
		}
		if got := decode(t, packtest.TinyPolicy(), packtest.AlphaHelp()).Digest(); got != packtest.TinyPolicySHA256 {
			t.Fatal("digest vector differs")
		}
		plain := decode(t, packtest.AlphaPolicy(), packtest.AlphaHelp())
		d := managedDocument(t)
		with := decode(t, wire(t, d), packtest.AlphaHelp())
		canon := Canonical(with)
		if with.Digest() == plain.Digest() || !bytes.Contains(canon, []byte(`"managed":{"dialogs":{"mcp":{"by":"none","evidence":`)) {
			t.Fatalf("member not covered by the canonical bytes:\n%s", canon)
		}
		// The member is the last one of the document.
		if bytes.Index(canon, []byte(`"managed":`)) < bytes.Index(canon, []byte(`"files":`)) || !bytes.HasSuffix(canon, []byte("}}}\n")) {
			t.Fatal("member is not last")
		}
		again := decode(t, canon, packtest.AlphaHelp())
		if again.Digest() != with.Digest() || !bytes.Equal(Canonical(again), canon) {
			t.Fatal("round trip changed the policy")
		}
		// The canonical order is fixed by the document, not by the input order.
		tail := tree(t, canon)
		delete(tail, "managed")
		back := decode(t, wire(t, tail), packtest.AlphaHelp())
		if !bytes.Contains(Canonical(back), []byte(`"path_role":"rc"`)) || bytes.Contains(Canonical(back), []byte(`"managed"`)) {
			t.Fatal("removing the member kept it, or lost the files rows")
		}
		delete(d, "managed")
		for _, role := range []string{"hooks", "perm", "plan", "rc"} {
			d["files"] = slices.DeleteFunc(d["files"].([]any), func(r any) bool { return r.(obj)["path_role"] == role })
		}
		d["forms"] = slices.DeleteFunc(d["forms"].([]any), func(r any) bool { return strings.HasSuffix(r.(obj)["id"].(string), "-off") })
		d["refused"] = slices.DeleteFunc(d["refused"].([]any), func(r any) bool { return r.(obj)["token"] == "--remote-control" })
		restored := decode(t, wire(t, d), packtest.AlphaHelp())
		if !bytes.Equal(Canonical(restored), packtest.AlphaPolicy()) || restored.Digest() != plain.Digest() {
			t.Fatal("adding and removing the member did not restore the bytes")
		}
		// Two members that differ only in a control differ in digest.
		other := managedDocument(t)
		dialogsOf(other)["trust"] = ctl("none")
		if decode(t, wire(t, other), packtest.AlphaHelp()).Digest() == with.Digest() {
			t.Fatal("a control does not change the digest")
		}
	})
}

// betaManaged gives a managed member whose remote control is c and whose other
// controls are absent.
func betaManaged(c obj) obj {
	return obj{
		"remote_control":             c,
		"workspace_hooks":            ctl("absent"),
		"workspace_permission_rules": ctl("absent"),
		"dialogs":                    obj{"mcp": ctl("absent"), "plan_approval": ctl("absent"), "question": ctl("absent"), "trust": ctl("absent")},
	}
}
