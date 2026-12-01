package launchpolicy

import (
	"encoding/json"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/pack"
)

// mtrial is a managed launch: a trial whose policy carries the managed member,
// the spec its template expands to and an inventory with a file per role.
type mtrial struct {
	trial
	spec  Spec
	inv   Inventory
	files []FileView
}

var managedRoles = []string{"hooks", "perm", "plan", "rc"}

// managedTrial builds a baseline trial ("BL", "BC" or "BP") on the policy of
// managedDocument, which edit may change first.
func managedTrial(t *testing.T, name string, edit func(obj)) mtrial {
	t.Helper()
	x := baseline(t, name)
	d := managedDocument(t)
	if edit != nil {
		edit(d)
	}
	x.p = decode(t, wire(t, d), x.help)
	x.l.Argv = append(x.l.Argv, "--ask-off", "--rc-off")
	m := mtrial{trial: x}
	m.spec = m.expand(t)
	hash := strings.Repeat("a", 64)
	for _, role := range managedRoles {
		m.inv = append(m.inv, ExpectedFile{PathRole: role, Dest: "f-" + role})
		m.files = append(m.files, FileView{role, "f-" + role, hash, hash, []Entry{{[]Comp{"off", role}, "bool", "true"}}})
	}
	return m
}

// without drops the file of a role from the inventory and the views.
func (x *mtrial) without(role string) {
	x.inv = slices.DeleteFunc(slices.Clone(x.inv), func(f ExpectedFile) bool { return f.PathRole == role })
	x.files = slices.DeleteFunc(slices.Clone(x.files), func(f FileView) bool { return f.PathRole == role })
}

// view is the installed view of one role, copied so a case can change it.
func (x *mtrial) view(role string) *FileView {
	x.files = slices.Clone(x.files)
	for i := range x.files {
		if x.files[i].PathRole == role {
			x.files[i].Entries = slices.Clone(x.files[i].Entries)
			return &x.files[i]
		}
	}
	panic("missing view " + role)
}

// both runs the two entry points on the same inputs and requires that they
// agree, on the refusal line or on the whole Managed.
func (x mtrial) both(t *testing.T) (Managed, *Refusal) {
	t.Helper()
	m, r := JudgeManaged(x.p, x.l, x.s, x.spec, fakeIntent, x.inv, x.files)
	var received Spec
	if err := json.Unmarshal(wire(t, x.spec), &received); err != nil {
		t.Fatal(err)
	}
	m2, r2 := RecheckManaged(x.p, received, x.s, fakeIntent, x.inv, x.files)
	if (r == nil) != (r2 == nil) || r != nil && r.Error() != r2.Error() {
		t.Fatalf("entry points differ:\n%v\n%v", r, r2)
	}
	if !reflect.DeepEqual(m, m2) {
		t.Fatalf("entry points differ:\n%+v\n%+v", m, m2)
	}
	return m, r
}

func (x mtrial) refused(t *testing.T, code, stage, at string) {
	t.Helper()
	_, r := x.both(t)
	line(t, r, code, stage, at)
}
func (x mtrial) admitted(t *testing.T) Managed {
	t.Helper()
	m, r := x.both(t)
	pass(t, r)
	return m
}

var launches = []string{"BL", "BC", "BP"}

func setControl(path ...string) func(obj, obj) {
	return func(d obj, c obj) {
		m := managedRulesOf(d)
		for _, k := range path[:len(path)-1] {
			m = m[k].(obj)
		}
		m[path[len(path)-1]] = c
	}
}

// editControl returns an edit that replaces one control of the member.
func editControl(c obj, path ...string) func(obj) {
	return func(d obj) { setControl(path...)(d, c) }
}

func init() {
	n4("RemoteControlRefused", func(t *testing.T) {
		for _, name := range launches {
			t.Run(name, func(t *testing.T) {
				// A refused spelling in the spec is a stage 2 fault of both judges.
				x := managedTrial(t, name, nil)
				x.admitted(t)
				x.spec.Argv = append(slices.Clone(x.spec.Argv), "--remote-control")
				x.refused(t, "refused-option", "2", "argv["+strconv.Itoa(len(x.spec.Argv)-1)+"]")
				// None: the build has it and nothing turns it off.
				x = managedTrial(t, name, editControl(ctl("none"), "remote_control"))
				x.refused(t, "managed-control-unavailable", "4", "managed[remote-control]")
				// File: unbound without the role, refused without its entry.
				x = managedTrial(t, name, nil)
				x.without("rc")
				x.refused(t, "managed-control-unbound", "4", "managed[remote-control]")
				x = managedTrial(t, name, nil)
				x.view("rc").Entries = nil
				x.refused(t, "file-refused", "2", "file[f-rc]")
				x = managedTrial(t, name, nil)
				x.view("rc").Entries[0].Text = "false"
				x.refused(t, "file-refused", "2", "file[f-rc]")
				// The admitted launch, for each way of turning it off.
				for _, c := range []struct {
					edit  func(obj)
					state ControlState
				}{
					{nil, StateOffByFile},
					{editControl(ctl("form", "form", "rc-off"), "remote_control"), StateOffByForm},
					{editControl(ctl("absent"), "remote_control"), StateAbsent},
				} {
					x = managedTrial(t, name, c.edit)
					m := x.admitted(t)
					if !m.RemoteControlOff || m.RemoteControl != c.state {
						t.Fatalf("%+v", m)
					}
				}
			})
		}
		// A form that is not admitted for the launch is unplaceable. Decode
		// refuses a form narrower than the executable and stage 2 refuses a
		// token no form admits, so the check holds the managed stage alone.
		x := managedTrial(t, "BP", editControl(ctl("form", "form", "rc-off"), "remote_control"))
		v, r := Judge(x.p, x.l, x.s, x.spec, fakeIntent)
		pass(t, r)
		narrow(x.p, "rc-off", func(f *form) { f.Transports = []pack.Transport{pack.Terminal} })
		_, r = judgeManaged(x.p, v, x.s, x.inv, x.files)
		line(t, r, "managed-control-unplaceable", "4", "managed[remote-control]")
		x = managedTrial(t, "BC", editControl(ctl("form", "form", "rc-off"), "remote_control"))
		v, r = Judge(x.p, x.l, x.s, x.spec, fakeIntent)
		pass(t, r)
		narrow(x.p, "rc-off", func(f *form) { f.Kinds = map[string]cardinality{"lead": required} })
		_, r = judgeManaged(x.p, v, x.s, x.inv, x.files)
		line(t, r, "managed-control-unplaceable", "4", "managed[remote-control]")
	})

	n4("DialogsDisabledWherePossible", func(t *testing.T) {
		for _, name := range launches {
			t.Run(name, func(t *testing.T) {
				x := managedTrial(t, name, nil)
				m := x.admitted(t)
				want := []Dialog{{"mcp", StateLeftToFence}, {"plan-approval", StateOffByFile}, {"question", StateOffByForm}, {"trust", StateAbsent}}
				if !slices.Equal(m.Dialogs, want) {
					t.Fatalf("%v", m.Dialogs)
				}
				x = managedTrial(t, name, nil)
				x.without("plan")
				x.refused(t, "managed-control-unbound", "4", "managed[dialog:plan-approval]")
				x = managedTrial(t, name, nil)
				x.view("plan").Entries = nil
				x.refused(t, "file-refused", "2", "file[f-plan]")
				// Every dialog left to the fence is admitted.
				x = managedTrial(t, name, func(d obj) {
					for _, k := range []string{"mcp", "plan_approval", "question", "trust"} {
						dialogsOf(d)[k] = ctl("none")
					}
				})
				m = x.admitted(t)
				want = []Dialog{{"mcp", StateLeftToFence}, {"plan-approval", StateLeftToFence}, {"question", StateLeftToFence}, {"trust", StateLeftToFence}}
				if !slices.Equal(m.Dialogs, want) || !m.RemoteControlOff {
					t.Fatalf("%+v", m)
				}
				// A form dialog is OffByForm, on every dialog.
				x = managedTrial(t, name, func(d obj) {
					for _, k := range []string{"mcp", "plan_approval", "question", "trust"} {
						dialogsOf(d)[k] = ctl("form", "form", "ask-off")
					}
				})
				for _, d := range x.admitted(t).Dialogs {
					if d.State != StateOffByForm {
						t.Fatalf("%v", d)
					}
				}
			})
		}
		x := managedTrial(t, "BP", nil)
		v, r := Judge(x.p, x.l, x.s, x.spec, fakeIntent)
		pass(t, r)
		narrow(x.p, "ask-off", func(f *form) { f.Transports = []pack.Transport{pack.Terminal} })
		_, r = judgeManaged(x.p, v, x.s, x.inv, x.files)
		line(t, r, "managed-control-unplaceable", "4", "managed[dialog:question]")
	})

	n4("WorkspaceHooksOff", func(t *testing.T) {
		for _, c := range []struct{ member, at, role string }{
			{"workspace_hooks", "managed[workspace-hooks]", "hooks"},
			{"workspace_permission_rules", "managed[workspace-permission-rules]", "perm"},
		} {
			for _, name := range launches {
				t.Run(c.member+"/"+name, func(t *testing.T) {
					managedTrial(t, name, editControl(ctl("none"), c.member)).refused(t, "managed-control-unavailable", "4", c.at)
					x := managedTrial(t, name, nil)
					m := x.admitted(t)
					if !m.WorkspaceHooksOff || m.WorkspaceHooks != StateOffByFile || m.WorkspacePermissionRules != StateOffByFile {
						t.Fatalf("%+v", m)
					}
					x = managedTrial(t, name, nil)
					x.view(c.role).Entries[0].Text = "false"
					x.refused(t, "file-refused", "2", "file[f-"+c.role+"]")
					x = managedTrial(t, name, nil)
					x.without(c.role)
					x.refused(t, "managed-control-unbound", "4", c.at)
					// Each other way to turn it off keeps the verdict.
					for _, other := range []obj{ctl("form", "form", "rc-off"), ctl("absent")} {
						x = managedTrial(t, name, editControl(other, c.member))
						if m := x.admitted(t); !m.WorkspaceHooksOff {
							t.Fatalf("%+v", m)
						}
					}
				})
			}
		}
	})

	n4("VerdictFieldsForCard", func(t *testing.T) {
		for _, name := range []string{"BL", "BC"} {
			t.Run(name, func(t *testing.T) {
				x := managedTrial(t, name, nil)
				want, r := Judge(x.p, x.l, x.s, x.spec, fakeIntent)
				pass(t, r)
				m := x.admitted(t)
				if m.Verdict != want || m.PolicyDigest != x.p.Digest() || m.Pack != x.p.doc.Pack || m.Build != x.p.doc.Version || m.Mode != x.s.Mode {
					t.Fatalf("%+v", m)
				}
				if m.Pack != x.s.Pack || m.Build != x.s.Version || m.Class != want.Class || m.Recognizer != x.s.Recognizer {
					t.Fatalf("%+v", m)
				}
				if !m.RemoteControlOff || !m.WorkspaceHooksOff || m.RemoteControl != StateOffByFile || m.WorkspaceHooks != StateOffByFile || m.WorkspacePermissionRules != StateOffByFile {
					t.Fatalf("%+v", m)
				}
				if len(m.Dialogs) != 4 {
					t.Fatalf("%+v", m)
				}
				// The card's provider fields, from the verdict and the sandbox profile.
				card := controlcard.Provider{Name: string(m.Pack), Build: m.Build, PermissionMode: m.Mode, Class: string(m.Class),
					RemoteControlOff: m.RemoteControlOff, WorkspaceHooksOff: m.WorkspaceHooksOff, HookSettingsReadOnly: true}
				if !card.RemoteControlOff || !card.WorkspaceHooksOff || !card.HookSettingsReadOnly || card.Class == "" || card.Class != strings.ToLower(card.Class) || strings.ContainsAny(card.Class, " _") {
					t.Fatalf("%+v", card)
				}
				// A change to the member changes the digest the card covers.
				y := managedTrial(t, name, editControl(ctl("none"), "dialogs", "trust"))
				if y.admitted(t).PolicyDigest == m.PolicyDigest {
					t.Fatal("the member does not change the policy digest")
				}
			})
		}
	})

	n4("ManagedUnrecordedRefused", func(t *testing.T) {
		for _, name := range launches {
			t.Run(name, func(t *testing.T) {
				x := managedTrial(t, name, func(d obj) { delete(d, "managed") })
				_, r := Judge(x.p, x.l, x.s, x.spec, fakeIntent)
				pass(t, r)
				pass(t, x.recheck(t, x.spec))
				pass(t, JudgeFiles(x.p, x.s, x.inv, x.files))
				x.refused(t, "managed-unrecorded", "4", "policy")
			})
		}
	})

	n4("ManagedStageOrder", func(t *testing.T) {
		for _, name := range launches {
			t.Run(name, func(t *testing.T) {
				// A stage 2 fault of the spec beats a managed fault.
				x := managedTrial(t, name, editControl(ctl("none"), "remote_control"))
				x.spec.Argv = append(slices.Clone(x.spec.Argv), "--remote-control")
				x.refused(t, "refused-option", "2", "argv["+strconv.Itoa(len(x.spec.Argv)-1)+"]")
				// A stage 3 fault of the spec beats a file fault.
				x = managedTrial(t, name, nil)
				x.view("rc").Entries = nil
				x.spec.ProfileDigest = "other"
				x.refused(t, "expected-digest", "3", "snapshot")
				// A file fault beats a managed fault, wherever the file is.
				x = managedTrial(t, name, editControl(ctl("none"), "remote_control"))
				x.view("plan").Entries = nil
				x.refused(t, "file-refused", "2", "file[f-plan]")
				// Of two failing controls, the earlier in the fixed order.
				x = managedTrial(t, name, func(d obj) {
					editControl(ctl("none"), "workspace_permission_rules")(d)
					editControl(ctl("none"), "workspace_hooks")(d)
				})
				x.without("rc")
				x.refused(t, "managed-control-unbound", "4", "managed[remote-control]")
				x = managedTrial(t, name, func(d obj) {
					editControl(ctl("none"), "workspace_permission_rules")(d)
					editControl(ctl("none"), "workspace_hooks")(d)
				})
				x.refused(t, "managed-control-unavailable", "4", "managed[workspace-hooks]")
				x = managedTrial(t, name, editControl(ctl("none"), "workspace_permission_rules"))
				x.without("plan")
				x.refused(t, "managed-control-unavailable", "4", "managed[workspace-permission-rules]")
				x = managedTrial(t, name, nil)
				x.without("plan")
				x.without("hooks")
				x.refused(t, "managed-control-unbound", "4", "managed[workspace-hooks]")
				// Within one control, none is judged before anything else.
				x = managedTrial(t, name, func(d obj) {
					dialogsOf(d)["plan_approval"] = ctl("file", "path_role", "plan", "path", []any{"off", "plan"})
				})
				x.without("plan")
				x.without("perm")
				x.refused(t, "managed-control-unbound", "4", "managed[workspace-permission-rules]")
			})
		}
	})

	n4("RecheckManagedAgrees", func(t *testing.T) {
		// Each case changes a trial; both entry points must agree on it.
		for _, c := range []struct {
			name, code string
			change     func(*mtrial)
		}{
			{"admitted", "", func(x *mtrial) {}},
			{"refused spelling", "refused-option", func(x *mtrial) { x.spec.Argv = append(slices.Clone(x.spec.Argv), "--remote-control") }},
			{"unknown token", "unknown-token", func(x *mtrial) { x.spec.Argv = append(slices.Clone(x.spec.Argv), "--other") }},
			{"missing required option", "required-missing", func(x *mtrial) {
				x.spec.Argv = slices.DeleteFunc(slices.Clone(x.spec.Argv), func(s string) bool { return s == "--rc-off" })
			}},
			{"profile digest", "expected-digest", func(x *mtrial) { x.spec.ProfileDigest = "other" }},
			{"unrecorded", "managed-unrecorded", func(x *mtrial) { x.p = decode(t, wire(t, managedDocumentWithout(t)), x.help) }},
			{"none", "managed-control-unavailable", func(x *mtrial) {
				x.p = decode(t, wire(t, managedDocumentWith(t, editControl(ctl("none"), "remote_control"))), x.help)
			}},
			{"unbound", "managed-control-unbound", func(x *mtrial) { x.without("rc") }},
			{"file entry", "file-refused", func(x *mtrial) { x.view("rc").Entries[0].Type = "string" }},
			{"file binding", "file-binding", func(x *mtrial) { x.view("rc").InstalledSHA256 = strings.Repeat("b", 64) }},
			{"extra file", "file-refused", func(x *mtrial) { x.files = append(slices.Clone(x.files), FileView{PathRole: "rc", Dest: "z"}) }},
			{"dialog unbound", "managed-control-unbound", func(x *mtrial) { x.without("plan") }},
			{"hooks unbound", "managed-control-unbound", func(x *mtrial) { x.without("hooks") }},
			{"permission rules unbound", "managed-control-unbound", func(x *mtrial) { x.without("perm") }},
		} {
			for _, name := range launches {
				t.Run(c.name+"/"+name, func(t *testing.T) {
					x := managedTrial(t, name, nil)
					c.change(&x)
					m, r := x.both(t)
					if c.code == "" {
						pass(t, r)
						if m.PolicyDigest != x.p.Digest() || !m.RemoteControlOff {
							t.Fatalf("%+v", m)
						}
						return
					}
					if r == nil || r.Code != c.code || !reflect.DeepEqual(m, Managed{}) {
						t.Fatalf("%v %+v", r, m)
					}
				})
			}
		}
	})

	n4("ScratchJudgeUnchanged", func(t *testing.T) {
		for _, name := range launches {
			t.Run(name, func(t *testing.T) {
				none := func(d obj) {
					for _, p := range [][]string{{"remote_control"}, {"workspace_hooks"}, {"workspace_permission_rules"}, {"dialogs", "mcp"}, {"dialogs", "plan_approval"}, {"dialogs", "question"}, {"dialogs", "trust"}} {
						editControl(ctl("none"), p...)(d)
					}
				}
				x := managedTrial(t, name, none)
				v, r := Judge(x.p, x.l, x.s, x.spec, fakeIntent)
				pass(t, r)
				plain := managedTrial(t, name, func(d obj) { delete(d, "managed") })
				want, r := Judge(plain.p, plain.l, plain.s, plain.spec, fakeIntent)
				pass(t, r)
				// Only the digest of the policy differs from a policy with no member.
				if v.Class != want.Class || v.Recognizer != want.Recognizer || v.PolicyDigest == want.PolicyDigest {
					t.Fatalf("%+v %+v", v, want)
				}
				pass(t, x.recheck(t, x.spec))
				pass(t, JudgeFiles(x.p, x.s, x.inv, x.files))
				pass(t, JudgeFiles(x.p, x.s, nil, nil))
				// Only the managed judge refuses.
				x.refused(t, "managed-control-unavailable", "4", "managed[remote-control]")
			})
		}
	})
}

func managedDocumentWithout(t *testing.T) obj {
	d := managedDocument(t)
	delete(d, "managed")
	return d
}
func managedDocumentWith(t *testing.T, edit func(obj)) obj {
	d := managedDocument(t)
	edit(d)
	return d
}

// narrow changes one form of a decoded policy in place, to reach a state that
// Decode refuses.
func narrow(p *Policy, id string, change func(*form)) {
	for i := range p.doc.Forms {
		if p.doc.Forms[i].ID == id {
			change(&p.doc.Forms[i])
			return
		}
	}
	panic("missing form " + id)
}
