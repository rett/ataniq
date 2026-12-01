package systemdmgr

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"ataniq/internal/leadunit"
)

const (
	sysStem      = "0123456789abcdef0123456789abcdef"
	holderUnit   = "ataniq-m2-" + sysStem + "-holder.service"
	workloadUnit = "ataniq-m2-" + sysStem + "-workload.service"
	sysSlice     = "ataniq-0123456789abcdef.slice"
	sysUser      = "ataniq-h01"
	sysCg        = "/" + sysSlice + "/" + holderUnit
	dropIn       = "/usr/lib/systemd/system/service.d/10-timeout-abort.conf"
)

// sysProps are the properties of a running transient unit at system scope.
func sysProps(unit string) map[string]string {
	return map[string]string{
		"Id": unit, "LoadState": "loaded", "ActiveState": "active", "SubState": "running",
		"InvocationID": inv1, "ControlGroup": sysCg, "MainPID": "321",
		"Description": goodDesc(), "Transient": "yes", "BindsTo": "",
		"Names": unit, "FragmentPath": "", "SourcePath": "", "DropInPaths": "",
		"Slice": sysSlice, "User": sysUser,
	}
}

func sysNotFound(unit string) map[string]string {
	return map[string]string{
		"Id": unit, "LoadState": "not-found", "ActiveState": "inactive", "SubState": "dead",
		"InvocationID": "", "ControlGroup": "", "MainPID": "0",
		"Description": unit, "Transient": "no", "BindsTo": "",
		"Names": "", "FragmentPath": "", "SourcePath": "", "DropInPaths": "", "Slice": "", "User": "",
	}
}

// sysShow renders canned output of the extended list, in sorted order.
func sysShow(kv map[string]string) string {
	keys := make([]string, 0, len(kv))
	for k := range kv {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k + "=" + kv[k] + "\n")
	}
	return b.String()
}

// sysRig is a system-scope Manager over a scripted runner, a fake kernel and
// a control group directory in a temporary tree. Nothing is run.
type sysRig struct {
	t     *testing.T
	run   *fakeRunner
	k     *fakeKernel
	m     *Manager
	pf    *fakePidfds
	dir   string
	show  map[string]string // canned output by unit
	start func() (string, error)
}

func newSysRig(t *testing.T) *sysRig {
	t.Helper()
	root := t.TempDir()
	old := cgroupMount
	cgroupMount = root
	t.Cleanup(func() { cgroupMount = old })
	dir := filepath.Join(root, sysCg)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeGroup(t, dir, "321\n")
	r := &sysRig{t: t, run: &fakeRunner{}, k: newFakeKernel(), pf: newFakePidfds(), dir: dir, show: map[string]string{}}
	r.k.groups[sysCg] = dirIdentity(t, dir)
	r.show[holderUnit] = sysShow(sysProps(holderUnit))
	r.start = func() (string, error) { return jobReply, nil }
	r.run.handle = func(argv []string) (string, error) {
		if len(argv) < 2 || argv[1] != "--system" {
			return "", errors.New("not a system argv")
		}
		switch {
		case argv[0] == "busctl":
			return r.start()
		case argv[0] == "systemctl" && argv[2] == "show":
			out, ok := r.show[argv[len(argv)-1]]
			if !ok {
				return "", errors.New("unexpected unit")
			}
			return out, nil
		}
		return "", errors.New("unexpected call")
	}
	r.m = newScopedManager(SystemScope(), r.run, r.k, 0)
	r.m.pk = r.pf
	return r
}

func (r *sysRig) set(kv map[string]string) { r.show[holderUnit] = sysShow(kv) }

func (r *sysRig) noCalls() {
	r.t.Helper()
	if c := r.run.recorded(); len(c) != 0 {
		r.t.Fatalf("%d tool calls: %q", len(c), c)
	}
}

func (r *sysRig) state() leadunit.State {
	r.t.Helper()
	st, err := r.m.Inspect(context.Background(), holderUnit)
	if err != nil {
		r.t.Fatal(err)
	}
	return st
}

func sysSpec(unit, parent string) leadunit.Spec {
	s := validSpec()
	s.Unit = unit
	s.Parent = parent
	return s
}

// killWords are the words no argv of this package may hold.
var killWords = []string{"kill", "stop", "restart", "reset-failed", "KillUnit", "StopUnit", "RestartUnit", "ResetFailedUnit"}

func TestSystemScope(t *testing.T) {
	ctx := context.Background()

	t.Run("StartArgvGolden", func(t *testing.T) {
		plain, err := startArgv(SystemScope(), sysSpec(holderUnit, ""), DefaultTimeout)
		if err != nil {
			t.Fatal(err)
		}
		wantPlain := []string{
			"busctl", "--system", "--timeout=5s", "--", "call",
			"org.freedesktop.systemd1", "/org/freedesktop/systemd1", "org.freedesktop.systemd1.Manager",
			"StartTransientUnit", "ssa(sv)a(sa(sv))", "ataniq-m2-0123456789abcdef0123456789abcdef-holder.service", "fail", "9",
			"Type", "s", "exec",
			"CollectMode", "s", "inactive-or-failed",
			"KillMode", "s", "control-group",
			"Restart", "s", "no",
			"TimeoutStopUSec", "t", "2000000",
			"Description", "s", "ataniq lead epoch=3 intent=intent-7",
			"WorkingDirectory", "s", "/srv/work",
			"Environment", "as", "2", "A=1", "PATH=/usr/bin:/bin",
			"ExecStartEx", "a(sasas)", "1", "/usr/bin/lead", "5", "/usr/bin/lead", "--name", "a b", "$HOME", "%h", "1", "no-env-expand",
			"0",
		}
		mustEqual(t, plain, wantPlain)

		bound, err := startArgv(SystemScope(), sysSpec(workloadUnit, holderUnit), DefaultTimeout)
		if err != nil {
			t.Fatal(err)
		}
		wantBound := []string{
			"busctl", "--system", "--timeout=5s", "--", "call",
			"org.freedesktop.systemd1", "/org/freedesktop/systemd1", "org.freedesktop.systemd1.Manager",
			"StartTransientUnit", "ssa(sv)a(sa(sv))", "ataniq-m2-0123456789abcdef0123456789abcdef-workload.service", "fail", "12",
			"Type", "s", "exec",
			"CollectMode", "s", "inactive-or-failed",
			"KillMode", "s", "control-group",
			"Restart", "s", "no",
			"TimeoutStopUSec", "t", "2000000",
			"BindsTo", "as", "1", "ataniq-m2-0123456789abcdef0123456789abcdef-holder.service",
			"PartOf", "as", "1", "ataniq-m2-0123456789abcdef0123456789abcdef-holder.service",
			"After", "as", "1", "ataniq-m2-0123456789abcdef0123456789abcdef-holder.service",
			"Description", "s", "ataniq lead epoch=3 intent=intent-7",
			"WorkingDirectory", "s", "/srv/work",
			"Environment", "as", "2", "A=1", "PATH=/usr/bin:/bin",
			"ExecStartEx", "a(sasas)", "1", "/usr/bin/lead", "5", "/usr/bin/lead", "--name", "a b", "$HOME", "%h", "1", "no-env-expand",
			"0",
		}
		mustEqual(t, bound, wantBound)

		// Start sends exactly that argv, and nothing before it.
		r := newSysRig(t)
		if _, err := r.m.Start(ctx, sysSpec(holderUnit, "")); err != nil {
			t.Fatal(err)
		}
		calls := r.run.recorded()
		if len(calls) < 1 {
			t.Fatal("no call")
		}
		mustEqual(t, calls[0], wantPlain)
		if len(calls) != 2 || calls[1][0] != "systemctl" || calls[1][1] != "--system" {
			t.Fatalf("a start is the call and one inspection: %q", calls)
		}
		r = newSysRig(t)
		r.show[workloadUnit] = sysShow(sysProps(workloadUnit))
		if _, err := r.m.Start(ctx, sysSpec(workloadUnit, holderUnit)); err != nil {
			t.Fatal(err)
		}
		mustEqual(t, r.run.recorded()[0], wantBound)
	})

	t.Run("ShowArgvGolden", func(t *testing.T) {
		mustEqual(t, showArgv(SystemScope(), holderUnit), []string{
			"systemctl", "--system", "show", "--all",
			"--property=Id,LoadState,ActiveState,SubState,InvocationID,ControlGroup,MainPID,Description,Transient,BindsTo,Names,FragmentPath,SourcePath,DropInPaths,Slice,User",
			"--", "ataniq-m2-0123456789abcdef0123456789abcdef-holder.service",
		})
		mustEqual(t, showArgv(Scope{}, unitName),
			[]string{"systemctl", "--user", "show", "--all", "--property=Id,LoadState,ActiveState,SubState,InvocationID,ControlGroup,MainPID,Description,Transient,BindsTo", "--", unitName})
		mustEqual(t, showArgv(Scope{}, unitName),
			[]string{"systemctl", "--user", "show", "--all", "--property=" + showProperties, "--", unitName})
		mustEqual(t, userManagerGroupArgv(),
			[]string{"systemctl", "--user", "show", "--all", "--property=ControlGroup", "--", "-.slice"})
		user := Scope{}
		if user.String() != "user" || SystemScope().String() != "system" {
			t.Fatalf("%q %q", user.String(), SystemScope().String())
		}
	})

	t.Run("ExtraPropertiesParsed", func(t *testing.T) {
		r := newSysRig(t)
		r.set(with(sysProps(holderUnit), "DropInPaths", dropIn))
		st, f, err := r.m.InspectSystem(ctx, holderUnit)
		if err != nil {
			t.Fatal(err)
		}
		mustEqual(t, f, SystemFields{Names: []string{holderUnit}, DropInPaths: []string{dropIn}, Slice: sysSlice, User: sysUser})
		again, err := r.m.Inspect(ctx, holderUnit)
		if err != nil {
			t.Fatal(err)
		}
		mustEqual(t, st, again)
		if !st.Loaded || st.InvocationID != inv1 || st.ControlGroup != sysCg || st.ControlGroupID == "" {
			t.Fatalf("%+v", st)
		}

		r.set(with(sysProps(holderUnit),
			"FragmentPath", "/etc/systemd/system/x.service", "SourcePath", "/etc/x",
			"DropInPaths", dropIn+" /etc/systemd/system/x.service.d/a.conf"))
		_, f, err = r.m.InspectSystem(ctx, holderUnit)
		if err != nil {
			t.Fatal(err)
		}
		mustEqual(t, f.FragmentPath, "/etc/systemd/system/x.service")
		mustEqual(t, f.SourcePath, "/etc/x")
		mustEqual(t, f.DropInPaths, []string{dropIn, "/etc/systemd/system/x.service.d/a.conf"})

		// A unit that is not loaded parses with empty fields, whether the
		// manager lists no name or the unit's own.
		for _, names := range []string{"", holderUnit} {
			r.set(with(sysNotFound(holderUnit), "Names", names))
			st, f, err = r.m.InspectSystem(ctx, holderUnit)
			if err != nil || st.Loaded {
				t.Fatalf("%q: %+v %v", names, st, err)
			}
			if names == "" {
				mustEqual(t, f, SystemFields{})
			}
		}

		bad := map[string]map[string]string{
			"relative fragment":  with(sysProps(holderUnit), "FragmentPath", "etc/x.service"),
			"relative source":    with(sysProps(holderUnit), "SourcePath", "./x"),
			"relative drop-in":   with(sysProps(holderUnit), "DropInPaths", dropIn+" a.conf"),
			"doubled space":      with(sysProps(holderUnit), "DropInPaths", dropIn+"  "+dropIn),
			"NUL in a path":      with(sysProps(holderUnit), "FragmentPath", "/etc/x\x00y"),
			"NUL in the slice":   with(sysProps(holderUnit), "Slice", "a\x00b.slice"),
			"newline in a path":  with(sysProps(holderUnit), "FragmentPath", "/etc/x\n/etc/y"),
			"newline in a list":  with(sysProps(holderUnit), "DropInPaths", dropIn+"\n"+dropIn),
			"control byte":       with(sysProps(holderUnit), "SourcePath", "/etc/\x07"),
			"slice not a slice":  with(sysProps(holderUnit), "Slice", "ataniq-0123456789abcdef.service"),
			"slice bare suffix":  with(sysProps(holderUnit), "Slice", ".slice"),
			"slice with a space": with(sysProps(holderUnit), "Slice", "a b.slice"),
			"slice with slash":   with(sysProps(holderUnit), "Slice", "a/b.slice"),
			"user with a space":  with(sysProps(holderUnit), "User", "ataniq h01"),
			"user with a tab":    with(sysProps(holderUnit), "User", "ataniq\th01"),
			"user not ascii":     with(sysProps(holderUnit), "User", "ataniq-é"),
			"NUL in the names":   with(sysProps(holderUnit), "Names", holderUnit+"\x00"),
			"not loaded, slice":  with(sysNotFound(holderUnit), "Slice", "x y.slice"),
			"not loaded, source": with(sysNotFound(holderUnit), "SourcePath", "x"),
		}
		for name, kv := range bad {
			r.set(kv)
			if st, f, err := r.m.InspectSystem(ctx, holderUnit); err == nil || st.Unit != "" || !reflect.DeepEqual(f, SystemFields{}) {
				t.Errorf("%s: %+v %+v %v", name, st, f, err)
			}
			if st, err := r.m.Inspect(ctx, holderUnit); err == nil || st.Unit != "" {
				t.Errorf("%s: Inspect %+v %v", name, st, err)
			}
		}
		for _, missing := range []string{"Names", "FragmentPath", "SourcePath", "DropInPaths", "Slice", "User", "BindsTo", "Id"} {
			kv := sysProps(holderUnit)
			delete(kv, missing)
			r.set(kv)
			if st, _, err := r.m.InspectSystem(ctx, holderUnit); err == nil || st.Unit != "" {
				t.Errorf("without %s: %+v %v", missing, st, err)
			}
		}
		// A property the list does not ask for is refused as well.
		r.set(with(sysProps(holderUnit), "Job", "0"))
		if _, _, err := r.m.InspectSystem(ctx, holderUnit); err == nil {
			t.Error("an unexpected property")
		}
		// The parse itself refuses a control byte and an empty entry.
		for _, kv := range []map[string]string{
			{"Names": "a\nb"}, {"FragmentPath": "/a\rb"}, {"Names": holderUnit + " "}, {"Names": " " + holderUnit},
		} {
			if _, err := parseSystemFields(holderUnit, true, kv); err == nil {
				t.Errorf("%q parsed", kv)
			}
		}
		// The user scope reads none of it and runs no call of the longer list.
		u := newRig(t)
		if _, _, err := u.m.InspectSystem(ctx, unitName); !errors.Is(err, ErrScope) {
			t.Fatalf("user scope: %v", err)
		}
		if n := len(u.run.recorded()); n != 0 {
			t.Fatalf("%d calls", n)
		}
	})

	t.Run("AliasInNamesRefused", func(t *testing.T) {
		for name, names := range map[string]string{
			"alias after":  holderUnit + " other.service",
			"alias before": "other.service " + holderUnit,
			"empty":        "",
			"foreign only": "other.service",
		} {
			r := newSysRig(t)
			st := r.state()
			r.set(with(sysProps(holderUnit), "Names", names))
			before := len(r.run.recorded())
			if _, err := r.m.Inspect(ctx, holderUnit); !errors.Is(err, ErrAlias) {
				t.Errorf("%s: Inspect: %v", name, err)
			}
			if _, _, err := r.m.InspectSystem(ctx, holderUnit); !errors.Is(err, ErrAlias) {
				t.Errorf("%s: InspectSystem: %v", name, err)
			}
			for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
				if err := r.m.Signal(ctx, st, sig); !errors.Is(err, ErrAlias) {
					t.Errorf("%s: Signal %v: %v", name, sig, err)
				}
			}
			if len(r.pf.opened) != 0 || len(r.pf.sent) != 0 || readKillFile(t, r.dir) != "" {
				t.Errorf("%s: a signal was sent: opened %v sent %v", name, r.pf.opened, r.pf.sent)
			}
			if ok, err := r.m.Empty(ctx, st); ok || !errors.Is(err, ErrAlias) {
				t.Errorf("%s: Empty: %v %v", name, ok, err)
			}
			if got := len(r.run.recorded()) - before; got != 5 {
				t.Errorf("%s: %d calls, want one show each", name, got)
			}
		}
		r := newSysRig(t)
		r.set(with(sysNotFound(holderUnit), "Names", "other.service"))
		if _, err := r.m.Inspect(ctx, holderUnit); err == nil {
			t.Error("not loaded with a foreign name: Inspect")
		}
		if _, _, err := r.m.InspectSystem(ctx, holderUnit); err == nil {
			t.Error("not loaded with a foreign name: InspectSystem")
		}
	})

	t.Run("SignalIsTodaysPath", func(t *testing.T) {
		r := newSysRig(t)
		st := r.state()
		if err := r.m.Signal(ctx, st, syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		if readKillFile(t, r.dir) != "1" {
			t.Fatal("cgroup.kill was not written")
		}
		if err := r.m.Signal(ctx, st, syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		mustEqual(t, r.pf.sent, []int{321})
		for _, c := range r.run.recorded() {
			if c[0] != "systemctl" || c[2] != "show" || c[len(c)-1] != holderUnit {
				t.Fatalf("a call besides the inspection: %q", c)
			}
		}
		// The recorded group is the one that is signalled: another identity
		// changes nothing.
		bad := st
		bad.ControlGroupID = groupID(idB)
		if err := r.m.Signal(ctx, bad, syscall.SIGKILL); !errors.Is(err, leadunit.ErrControlGroupMismatch) {
			t.Fatalf("%v", err)
		}
	})

	t.Run("NoKillArgv", func(t *testing.T) {
		type entry struct {
			m    *Manager
			run  *fakeRunner
			unit string
			spec leadunit.Spec
			st   leadunit.State
			gone func()
		}
		var entries []entry
		u := newSignalRig(t, "321\n")
		entries = append(entries, entry{u.m, u.run, unitName, validSpec(), u.st, func() { u.setUnit(notFoundProps()) }})
		s := newSysRig(t)
		entries = append(entries, entry{s.m, s.run, holderUnit, sysSpec(holderUnit, ""), s.state(), func() { s.set(sysNotFound(holderUnit)) }})
		for _, e := range entries {
			e.m.Start(ctx, e.spec)
			e.m.Inspect(ctx, e.unit)
			e.m.InspectSystem(ctx, e.unit)
			e.m.Signal(ctx, e.st, syscall.SIGTERM)
			e.m.Signal(ctx, e.st, syscall.SIGKILL)
			e.m.Empty(ctx, e.st)                         // case 2
			e.m.Empty(ctx, leadunit.State{Unit: e.unit}) // case 3
			e.m.Populated(ctx, e.st)
			e.gone()
			e.m.Empty(ctx, e.st) // case 1
			e.m.Empty(ctx, leadunit.State{Unit: e.unit})
			calls := e.run.recorded()
			if len(calls) == 0 {
				t.Fatal("no call was made")
			}
			for _, c := range calls {
				for _, w := range c {
					for _, bad := range killWords {
						if w == bad {
							t.Errorf("%q holds %q", c, bad)
						}
					}
				}
			}
		}

		// No non-test file of the package holds one of the words as a string
		// literal.
		files, err := filepath.Glob("*.go")
		if err != nil || len(files) == 0 {
			t.Fatal(files, err)
		}
		fset := token.NewFileSet()
		seen := 0
		for _, name := range files {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			seen++
			f, err := parser.ParseFile(fset, name, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(f, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				v, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Errorf("%s: %v", fset.Position(lit.Pos()), err)
					return true
				}
				for _, bad := range killWords {
					if v == bad {
						t.Errorf("%s: the literal %q", fset.Position(lit.Pos()), v)
					}
				}
				return true
			})
		}
		if seen < 5 {
			t.Fatalf("only %d non-test files parsed", seen)
		}
	})

	t.Run("LegacyNameRefused", func(t *testing.T) {
		names := []string{
			"ataniq-lead-demo.service",
			"ataniq-supervisor.service",
			"ataniq-coord-p-f.service",
			"ataniq-m2-0123456789ABCDEF0123456789abcdef-holder.service",
			"ataniq-m2-0123456789abcdef0123456789abcde-holder.service",
			"ataniq-m2-" + sysStem + "-pty.service",
			"ataniq-m2-" + sysStem + "-holder.scope.service",
		}
		for _, name := range names {
			r := newSysRig(t)
			st := leadunit.State{Unit: name, InvocationID: inv1, ControlGroup: sysCg, ControlGroupID: groupID(idA)}
			check := func(what string, err error) {
				t.Helper()
				if !errors.Is(err, leadunit.ErrInvalidSpec) {
					t.Errorf("%s %q: %v", what, name, err)
				}
			}
			_, err := r.m.Start(ctx, sysSpec(name, ""))
			check("Start", err)
			_, err = r.m.Start(ctx, sysSpec(workloadUnit, name))
			check("Start parent", err)
			_, err = r.m.Inspect(ctx, name)
			check("Inspect", err)
			_, _, err = r.m.InspectSystem(ctx, name)
			check("InspectSystem", err)
			check("Signal TERM", r.m.Signal(ctx, st, syscall.SIGTERM))
			check("Signal KILL", r.m.Signal(ctx, st, syscall.SIGKILL))
			ok, err := r.m.Empty(ctx, st)
			check("Empty", err)
			if ok {
				t.Errorf("Empty %q is true", name)
			}
			ok, err = r.m.Empty(ctx, leadunit.State{Unit: name})
			check("Empty case 3", err)
			if ok {
				t.Errorf("Empty case 3 %q is true", name)
			}
			r.noCalls()
		}
		// The user scope's rule is as it was: a legacy name works.
		u := newRig(t)
		if st, err := u.m.Inspect(ctx, unitName); err != nil || !st.Loaded {
			t.Fatalf("%+v %v", st, err)
		}
		if _, err := u.m.Start(ctx, validSpec()); err != nil {
			t.Fatal(err)
		}
		// And neither requires nor refuses an m2 name.
		u.show[holderUnit] = show(with(loadedProps(), "Id", holderUnit))
		if _, err := u.m.Inspect(ctx, holderUnit); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("DescriptionNeverParsed", func(t *testing.T) {
		if _, _, ok := parseOurs(); !ok {
			t.Fatal("the description of validSpec is not one the parser accepts")
		}
		r := newSysRig(t)
		st, _, err := r.m.InspectSystem(ctx, holderUnit)
		if err != nil {
			t.Fatal(err)
		}
		if st.Ours || st.Epoch != 0 || st.Intent != "" || st.Description != validSpec().Description() {
			t.Fatalf("%+v", st)
		}
		u := newRig(t)
		ust, err := u.m.Inspect(ctx, unitName)
		if err != nil {
			t.Fatal(err)
		}
		if !ust.Ours || ust.Epoch != 3 || ust.Intent != "intent-7" {
			t.Fatalf("%+v", ust)
		}
	})

	t.Run("EmptyWithoutRecordRefused", func(t *testing.T) {
		for _, kv := range []map[string]string{sysNotFound(holderUnit), sysProps(holderUnit)} {
			r := newSysRig(t)
			r.set(kv)
			ok, err := r.m.Empty(ctx, leadunit.State{Unit: holderUnit})
			if ok || !errors.Is(err, ErrScope) {
				t.Fatalf("%v %v", ok, err)
			}
			for _, c := range r.run.recorded() {
				if c[len(c)-1] == "-.slice" {
					t.Fatalf("a -.slice show: %q", c)
				}
			}
			if len(r.k.finds) != 0 {
				t.Fatalf("a search: %q", r.k.finds)
			}
		}
	})

	t.Run("RunnerRefusesOtherScope", func(t *testing.T) {
		dir := t.TempDir()
		writeTool(t, dir, "busctl", 0o755)
		writeTool(t, dir, "systemctl", 0o755)
		sys, err := newExecRunner([]string{dir}, SystemScope())
		if err != nil {
			t.Fatal(err)
		}
		mustEqual(t, sys.env, []string{"LANG=C", "LC_ALL=C"})
		user, err := NewExecRunner([]string{dir})
		if err != nil {
			t.Fatal(err)
		}
		if len(user.env) == 0 || user.scope != (Scope{}) {
			t.Fatalf("%v %v", user.env, user.scope)
		}
		for _, c := range []struct {
			r    *ExecRunner
			argv []string
		}{
			{user, []string{"busctl", "--system"}},
			{user, []string{"systemctl", "--system", "show"}},
			{sys, []string{"busctl", "--user"}},
			{sys, []string{"systemctl", "--user", "show"}},
			{user, []string{"busctl"}},
			{sys, []string{"systemctl"}},
			{sys, []string{"systemctl", "show", "--system"}},
		} {
			if out, err := c.r.Run(ctx, c.argv); !errors.Is(err, ErrNotLaunched) || out != "" {
				t.Errorf("%q: %q %v", c.argv, out, err)
			}
		}
		// New refuses a runner of the other scope, at either scope.
		old := geteuid
		geteuid = func() int { return 0 }
		t.Cleanup(func() { geteuid = old })
		if _, err := New(Options{Scope: SystemScope(), Runner: user}); !errors.Is(err, ErrScope) {
			t.Errorf("system manager, user runner: %v", err)
		}
		if _, err := New(Options{Runner: sys}); !errors.Is(err, ErrScope) {
			t.Errorf("user manager, system runner: %v", err)
		}
		if _, err := New(Options{Scope: SystemScope(), Runner: sys}); err != nil {
			t.Errorf("system manager, system runner: %v", err)
		}
		if _, err := New(Options{Runner: user}); err != nil {
			t.Errorf("user manager, user runner: %v", err)
		}
	})

	t.Run("OnlyLauncherConstructs", testOnlyLauncherConstructs)

	t.Run("NewNeedsRoot", func(t *testing.T) {
		old := geteuid
		t.Cleanup(func() { geteuid = old })
		geteuid = func() int { return 1000 }
		fake := &fakeRunner{}
		if _, err := New(Options{Scope: SystemScope(), Runner: fake}); !errors.Is(err, ErrScope) {
			t.Fatalf("%v", err)
		}
		// The user scope checks no user id.
		if _, err := New(Options{Runner: fake}); err != nil {
			t.Fatal(err)
		}
		geteuid = func() int { return 0 }
		if _, err := New(Options{Scope: SystemScope(), Runner: fake}); err != nil {
			t.Fatal(err)
		}
		if n := len(fake.recorded()); n != 0 {
			t.Fatalf("%d calls", n)
		}
	})
}

// parseOurs is the user-scope reading of the description the tests use.
func parseOurs() (uint64, string, bool) { return leadunit.ParseDescription(goodDesc()) }
