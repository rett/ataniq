package systemdmgr

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"

	"ataniq/internal/leadholder/serve"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// wantCoordHolderArgv is the whole system-scope argv of the coordinator's
// holder, written out. It binds to the lead's holder, its parent. 22
// properties.
func (f *boundFix) wantCoordHolderArgv(t *testing.T) []string {
	t.Helper()
	l := f.l
	unit := f.coordHolder.Unit
	parent := f.leadHolder.Unit
	dir := f.coordHolder.WorkDir
	return []string{
		"busctl", "--system", "--timeout=5s", "--", "call",
		"org.freedesktop.systemd1", "/org/freedesktop/systemd1", "org.freedesktop.systemd1.Manager",
		"StartTransientUnit", "ssa(sv)a(sa(sv))", unit, "fail", "22",
		"Type", "s", "exec",
		"CollectMode", "s", "inactive-or-failed",
		"KillMode", "s", "control-group",
		"Restart", "s", "no",
		"TimeoutStopUSec", "t", "2000000",
		"BindsTo", "as", "1", parent,
		"PartOf", "as", "1", parent,
		"After", "as", "1", parent,
		"MemoryMax", "t", "1073741824",
		"MemorySwapMax", "t", "0",
		"TasksMax", "t", "512",
		"User", "s", f.user.holder,
		"Group", "s", f.user.holder,
		"Slice", "s", f.slc,
		"Conditions", "a(sbbs)", "1", "ConditionPathExists", "false", "false", l.LauncherRun + "/go/" + unit,
		"StandardInputFileDescriptor", "h", "3",
		"StandardOutput", "s", "journal",
		"StandardError", "s", "journal",
		"Description", "s", "ataniq managed holder demo/coord/fix e2 fedcba98 0123456789abcdef",
		"WorkingDirectory", "s", dir,
		"Environment", "as", "2", "LANG=C", "PATH=/usr/bin:/bin",
		"ExecStartEx", "a(sasas)", "1", l.LibDir + "/" + l.HolderExe, "4",
		l.LibDir + "/" + l.HolderExe, "--managed", "--launch-dir", dir, "1", "no-env-expand",
		"0",
	}
}

// wantCoordWorkloadArgv is the whole system-scope argv of the coordinator's
// workload, written out. It binds to the coordinator's own holder. 24
// properties.
func (f *boundFix) wantCoordWorkloadArgv(t *testing.T) []string {
	t.Helper()
	l := f.l
	unit := f.coordWorkload.Unit
	holder := f.coordHolder.Unit
	hook := l.InstanceRun + "/" + fixInst16 + "/hook/" + fixStem(t, unit)
	return []string{
		"busctl", "--system", "--timeout=5s", "--", "call",
		"org.freedesktop.systemd1", "/org/freedesktop/systemd1", "org.freedesktop.systemd1.Manager",
		"StartTransientUnit", "ssa(sv)a(sa(sv))", unit, "fail", "24",
		"Type", "s", "exec",
		"CollectMode", "s", "inactive-or-failed",
		"KillMode", "s", "control-group",
		"Restart", "s", "no",
		"TimeoutStopUSec", "t", "2000000",
		"BindsTo", "as", "1", holder,
		"PartOf", "as", "1", holder,
		"After", "as", "1", holder,
		"MemoryMax", "t", "1073741824",
		"MemorySwapMax", "t", "0",
		"TasksMax", "t", "512",
		"User", "s", f.user.workload,
		"Group", "s", f.user.workload,
		"Slice", "s", f.slc,
		"Conditions", "a(sbbs)", "1", "ConditionPathExists", "false", "false", l.LauncherRun + "/go/" + unit,
		"IPAddressDeny", "a(iayu)", "2",
		"2", "4", "192", "0", "2", "0", "24",
		"10", "16", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0",
		"IPAddressAllow", "a(iayu)", "1",
		"10", "16", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "1", "128",
		"StandardInputFileDescriptor", "h", "3",
		"StandardOutputFileDescriptor", "h", "4",
		"StandardErrorFileDescriptor", "h", "5",
		"Description", "s", "ataniq managed workload demo/coord/fix e2 fedcba98 0123456789abcdef",
		"WorkingDirectory", "s", "/srv/demo",
		"Environment", "as", "2", "LANG=C", "PATH=/usr/bin:/bin",
		"ExecStartEx", "a(sasas)", "1", l.LibDir + "/" + l.ProbeExe, "4",
		l.LibDir + "/" + l.ProbeExe, "--managed-start", "--hook-dir", hook, "1", "no-env-expand",
		"0",
	}
}

// goldenCase is one of the four bound specs with its written-out argv and
// the closed list of its property names.
type goldenCase struct {
	name  string
	spec  leadunit.Spec
	want  []string
	props []string
}

// names of the properties each purpose has, in order (item 2 of the row).
var (
	leadHolderProps = []string{
		"Type", "CollectMode", "KillMode", "Restart", "TimeoutStopUSec",
		"MemoryMax", "MemorySwapMax", "TasksMax",
		"User", "Group", "Slice", "Conditions",
		"StandardInputFileDescriptor", "StandardOutput", "StandardError",
		"Description", "WorkingDirectory", "Environment", "ExecStartEx",
	}
	boundProps = []string{"BindsTo", "PartOf", "After"}
)

func withParent(names []string) []string {
	out := append([]string(nil), names[:5]...)
	out = append(out, boundProps...)
	return append(out, names[5:]...)
}

func workloadProps() []string {
	out := withParent(leadHolderProps)
	i := indexOf(out, "StandardInputFileDescriptor")
	repl := []string{"IPAddressDeny", "IPAddressAllow", "StandardInputFileDescriptor", "StandardOutputFileDescriptor", "StandardErrorFileDescriptor"}
	return append(append(append([]string(nil), out[:i]...), repl...), out[i+3:]...)
}

func (f *boundFix) cases(t *testing.T) []goldenCase {
	t.Helper()
	return []goldenCase{
		{"lead holder", f.leadHolder, f.wantLeadHolderArgv(t), leadHolderProps},
		{"lead workload", f.leadWorkload, f.wantLeadWorkloadArgv(t), workloadProps()},
		{"coordinator holder", f.coordHolder, f.wantCoordHolderArgv(t), withParent(leadHolderProps)},
		{"coordinator workload", f.coordWorkload, f.wantCoordWorkloadArgv(t), workloadProps()},
	}
}

// startProp is one property of a rendered start argv: its name, its signature
// and the words of its value.
type startProp struct {
	name, sig string
	value     []string
}

// parseStartProps reads the properties of a StartTransientUnit argv by their
// signatures, and checks that the count after "fail" is the number read and
// that the words end with the empty auxiliary list. A signature it does not
// know fails the test.
func parseStartProps(t *testing.T, argv []string) []startProp {
	t.Helper()
	i := indexOf(argv, "fail")
	if i < 0 || i+1 >= len(argv) {
		t.Fatalf("no mode and count in %q", argv)
	}
	want, err := strconv.Atoi(argv[i+1])
	if err != nil {
		t.Fatalf("count %q: %v", argv[i+1], err)
	}
	words := argv[i+2:]
	take := func(n int) []string {
		t.Helper()
		if n < 0 || n > len(words) {
			t.Fatalf("a value of %d words runs out of %q", n, words)
		}
		out := words[:n]
		words = words[n:]
		return out
	}
	num := func() int {
		t.Helper()
		n, err := strconv.Atoi(take(1)[0])
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	var props []startProp
	for len(words) > 1 {
		name, sig := take(1)[0], take(1)[0]
		before := words
		switch sig {
		case "s", "t", "h", "b":
			take(1)
		case "as":
			take(num())
		case "a(sbbs)":
			take(4 * num())
		case "a(iayu)":
			for n := num(); n > 0; n-- {
				take(1)
				take(num())
				take(1)
			}
		case "a(sasas)":
			for n := num(); n > 0; n-- {
				take(1)
				take(num())
				take(num())
			}
		default:
			t.Fatalf("property %s has the signature %q, which this parser does not know", name, sig)
		}
		props = append(props, startProp{name, sig, before[:len(before)-len(words)]})
	}
	if len(words) != 1 || words[0] != "0" {
		t.Fatalf("the argv does not end in the empty auxiliary list: %q", words)
	}
	if len(props) != want {
		t.Fatalf("the count says %d properties, the argv has %d", want, len(props))
	}
	return props
}

// countRuns counts the places where run stands in s.
func countRuns(s, run []string) int {
	n := 0
	for i := 0; i+len(run) <= len(s); i++ {
		if containsRun(s[i:i+len(run)], run) {
			n++
		}
	}
	return n
}

func propNames(props []startProp) []string {
	out := make([]string, len(props))
	for i, p := range props {
		out[i] = p.name
	}
	return out
}

// sysRigFor is a system-scope rig that answers the inspection of every unit of
// the fixture.
func sysRigFor(t *testing.T, f *boundFix) *sysRig {
	t.Helper()
	r := newSysRig(t)
	for _, c := range f.cases(t) {
		r.show[c.spec.Unit] = sysShow(sysProps(c.spec.Unit))
	}
	return r
}

// refusedWithoutACall checks that Start refuses spec as an invalid spec and
// that no tool was run.
func refusedWithoutACall(t *testing.T, what string, spec leadunit.Spec) {
	t.Helper()
	r := newSysRig(t)
	st, err := r.m.Start(context.Background(), spec)
	if !errors.Is(err, leadunit.ErrInvalidSpec) || st.Unit != "" {
		t.Errorf("%s: %+v %v", what, st, err)
	}
	if n := len(r.run.recorded()) + len(r.run.fileCalls()); n != 0 {
		t.Errorf("%s: %d tool calls", what, n)
	}
}

func testSeparateUIDs(t *testing.T) {
	f := newBoundFix(t)
	// The two whole goldens of the lead.
	holder, err := startArgv(SystemScope(), f.leadHolder, DefaultTimeout)
	if err != nil {
		t.Fatal(err)
	}
	mustEqual(t, holder, f.wantLeadHolderArgv(t))
	workload, err := startArgv(SystemScope(), f.leadWorkload, DefaultTimeout)
	if err != nil {
		t.Fatal(err)
	}
	mustEqual(t, workload, f.wantLeadWorkloadArgv(t))

	if f.user.holder == f.user.workload || f.user.holder != f.leadHolder.User || f.user.workload != f.leadWorkload.User {
		t.Fatalf("holder %q workload %q", f.user.holder, f.user.workload)
	}
	// Both run in one slice, each as its own user and group.
	for _, c := range f.cases(t) {
		argv, err := startArgv(SystemScope(), c.spec, DefaultTimeout)
		if err != nil {
			t.Fatal(err)
		}
		account := f.user.holder
		other := f.user.workload
		if c.spec.Bound.Purpose == unitid.Workload {
			account, other = other, account
		}
		for _, run := range [][]string{{"User", "s", account}, {"Group", "s", account}, {"Slice", "s", f.slc}} {
			if !containsRun(argv, run) {
				t.Errorf("%s: no %q in %q", c.name, run, argv)
			}
		}
		for _, w := range argv {
			if strings.Contains(w, other) {
				t.Errorf("%s: the word %q holds the other purpose's account %q", c.name, w, other)
			}
		}
	}

	// A managed unit never runs as root or as a number.
	for _, c := range f.cases(t) {
		for _, bad := range []string{"root", "0", "1001", "", "Ataniq", "ataniq h01"} {
			s := c.spec
			s.User = bad
			refusedWithoutACall(t, c.name+" user "+strconv.Quote(bad), s)
			s = c.spec
			s.Group = bad
			refusedWithoutACall(t, c.name+" group "+strconv.Quote(bad), s)
		}
	}
}

func testPrivateHandoff(t *testing.T) {
	ctx := context.Background()
	f := newBoundFix(t)
	holderBlock := []string{
		"StandardInputFileDescriptor", "h", "3",
		"StandardOutput", "s", "journal",
		"StandardError", "s", "journal",
	}
	workloadBlock := []string{
		"StandardInputFileDescriptor", "h", "3",
		"StandardOutputFileDescriptor", "h", "4",
		"StandardErrorFileDescriptor", "h", "5",
	}
	argvOf := func(s leadunit.Spec) []string {
		t.Helper()
		argv, err := startArgv(SystemScope(), s, DefaultTimeout)
		if err != nil {
			t.Fatal(err)
		}
		return argv
	}
	// The stdio block is exactly these properties, in this place: right after
	// the go-file condition and before the description.
	for _, c := range f.cases(t) {
		block := holderBlock
		if c.spec.Bound.Purpose == unitid.Workload {
			block = workloadBlock
		}
		props := parseStartProps(t, c.want)
		var got []string
		for _, p := range props {
			if strings.HasPrefix(p.name, "Standard") || strings.HasPrefix(p.name, "TTY") {
				got = append(got, p.name)
				got = append(got, p.sig)
				got = append(got, p.value...)
			}
		}
		mustEqual(t, got, block)
		argv := argvOf(c.spec)
		if ci, si, di := indexOf(argv, "Conditions"), indexOf(argv, "StandardInputFileDescriptor"), indexOf(argv, "Description"); !containsRun(argv, block) || ci < 0 || ci > si || si > di {
			t.Errorf("%s: the stdio block is not between the condition and the description: %q", c.name, argv)
		}
		for _, w := range argv {
			for _, bad := range []string{"/dev/pts", "/dev/tty", "/dev/ptmx", "/dev/console"} {
				if strings.Contains(w, bad) {
					t.Errorf("%s: terminal path in %q", c.name, w)
				}
			}
			switch {
			case w == "TTYPath", w == "StandardInput", w == "StandardInputText", w == "StandardInputData", strings.HasPrefix(w, "TTY"):
				t.Errorf("%s: the word %q", c.name, w)
			case strings.HasPrefix(w, "file:"), strings.HasPrefix(w, "socket:"), strings.HasPrefix(w, "append:"), strings.HasPrefix(w, "truncate:"), strings.HasPrefix(w, "fd:"):
				t.Errorf("%s: the stream form %q", c.name, w)
			}
		}
	}

	// The call hands busctl the slot files, in the order of the numbers.
	r := sysRigFor(t, f)
	for _, s := range []leadunit.Spec{f.leadHolder, f.leadWorkload, f.coordHolder, f.coordWorkload} {
		if _, err := r.m.Start(ctx, s); err != nil {
			t.Fatalf("%s: %v", s.Unit, err)
		}
	}
	calls := r.run.fileCalls()
	if len(calls) != 4 {
		t.Fatalf("%d calls with files, want one per start", len(calls))
	}
	mustEqual(t, calls[0].files, []*os.File{f.leadHolder.Stdio.Input})
	st := f.leadWorkload.Stdio
	mustEqual(t, calls[1].files, []*os.File{st.Input, st.Output, st.Error})
	mustEqual(t, calls[2].files, []*os.File{f.coordHolder.Stdio.Input})
	st = f.coordWorkload.Stdio
	mustEqual(t, calls[3].files, []*os.File{st.Input, st.Output, st.Error})
	// The inspection after each start gets no files: eight calls, four of
	// them with files, and the others are the shows.
	all := r.run.recorded()
	if len(all) != 8 {
		t.Fatalf("%d calls: %q", len(all), all)
	}
	for i, c := range all {
		if (c[0] == "busctl") != (i%2 == 0) {
			t.Errorf("call %d is %q", i, c)
		}
	}

	// Three different files stay three different descriptors, in the order
	// of the slots: input, output, error.
	in, out, errf := fixPipe(t), fixPipe(t), fixPipe(t)
	w := f.leadWorkload
	w.Stdio = &leadunit.Stdio{Input: in, Output: out, Error: errf}
	r = sysRigFor(t, f)
	if _, err := r.m.Start(ctx, w); err != nil {
		t.Fatal(err)
	}
	if fc := r.run.fileCalls(); len(fc) != 1 {
		t.Fatalf("%d calls with files", len(fc))
	} else {
		mustEqual(t, fc[0].files, []*os.File{in, out, errf})
		mustEqual(t, fc[0].argv, f.wantLeadWorkloadArgv(t))
	}

	// The user scope passes no file and never calls RunFiles.
	u := newRig(t)
	if _, err := u.m.Start(ctx, validSpec()); err != nil {
		t.Fatal(err)
	}
	if n := len(u.run.fileCalls()); n != 0 {
		t.Fatalf("%d RunFiles calls at user scope", n)
	}
	if got := u.callNames(); len(got) != 2 || got[0] != "busctl" {
		t.Fatalf("%q", got)
	}

	// A spec whose slots do not fit the purpose, or that has none, is
	// refused by the renderer itself.
	for name, mod := range map[string]func(*leadunit.Spec){
		"holder without input":    func(s *leadunit.Spec) { s.Stdio = &leadunit.Stdio{} },
		"holder with an output":   func(s *leadunit.Spec) { s.Stdio = &leadunit.Stdio{Input: fixPipe(t), Output: fixPipe(t)} },
		"holder with an error":    func(s *leadunit.Spec) { s.Stdio = &leadunit.Stdio{Input: fixPipe(t), Error: fixPipe(t)} },
		"holder without stdio":    func(s *leadunit.Spec) { s.Stdio = nil },
		"holder with a nil input": func(s *leadunit.Spec) { s.Stdio = &leadunit.Stdio{Input: nil} },
	} {
		s := f.leadHolder
		mod(&s)
		if _, err := startArgv(SystemScope(), s, DefaultTimeout); !errors.Is(err, leadunit.ErrInvalidSpec) {
			t.Errorf("%s: startArgv %v", name, err)
		}
		refusedWithoutACall(t, name, s)
	}
	for name, mod := range map[string]func(*leadunit.Spec){
		"workload without output": func(s *leadunit.Spec) { s.Stdio = &leadunit.Stdio{Input: fixPipe(t), Error: fixPipe(t)} },
		"workload without error":  func(s *leadunit.Spec) { s.Stdio = &leadunit.Stdio{Input: fixPipe(t), Output: fixPipe(t)} },
		"workload without input":  func(s *leadunit.Spec) { s.Stdio = &leadunit.Stdio{Output: fixPipe(t), Error: fixPipe(t)} },
		"workload without stdio":  func(s *leadunit.Spec) { s.Stdio = nil },
	} {
		s := f.leadWorkload
		mod(&s)
		if _, err := startArgv(SystemScope(), s, DefaultTimeout); !errors.Is(err, leadunit.ErrInvalidSpec) {
			t.Errorf("%s: startArgv %v", name, err)
		}
		refusedWithoutACall(t, name, s)
	}
}

// legacyWords are the words of the legacy layouts that no bound argv holds.
var legacyWords = []string{
	"/run/user/", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS",
	"ataniq-lead-", "ataniq-coord-", "ataniq-supervisor",
	// The scratch lead's sockets (serve_linux.go, the constants that name the
	// two sockets of a holder).
	serve.ControlSocket, serve.AttachSocket,
}

// listenerProperties are the properties a bound argv never renders: a
// dependency that pulls the unit in, an install section, a listener, a login
// session, a terminal path and a bus name.
var listenerProperties = []string{
	"Wants", "Requires", "Requisite", "Upholds", "WantedBy", "RequiredBy", "Also", "Alias",
	"Sockets", "ListenStream", "ListenDatagram", "ListenSequentialPacket", "ListenFIFO", "ListenSpecial",
	"ListenNetlink", "ListenMessageQueue", "ListenUSBFunction", "Accept", "PAMName", "TTYPath", "BusName",
}

func testNoLegacyListeners(t *testing.T) {
	f := newBoundFix(t)
	for _, c := range f.cases(t) {
		argv, err := startArgv(SystemScope(), c.spec, DefaultTimeout)
		if err != nil {
			t.Fatal(err)
		}
		mustEqual(t, argv, c.want)
		mustEqual(t, propNames(parseStartProps(t, argv)), c.props)
		if argv[1] != "--system" {
			t.Errorf("%s: the second word is %q", c.name, argv[1])
		}
		for _, w := range argv {
			for _, bad := range listenerProperties {
				if w == bad || strings.HasPrefix(w, bad+"=") {
					t.Errorf("%s: the property %q", c.name, w)
				}
			}
			for _, bad := range legacyWords {
				if strings.Contains(w, bad) {
					t.Errorf("%s: the word %q holds %q", c.name, w, bad)
				}
			}
		}
		// The description is display text that no parser accepts.
		desc := argv[indexOf(argv, "Description")+2]
		if _, _, ok := leadunit.ParseDescription(desc); ok {
			t.Errorf("%s: %q is a description of ours", c.name, desc)
		}
		if desc != c.spec.Description() || !strings.HasPrefix(desc, "ataniq managed ") {
			t.Errorf("%s: description %q", c.name, desc)
		}
	}

	// A bound spec at user scope is refused, and nothing is run.
	u := newRig(t)
	for _, c := range f.cases(t) {
		if _, err := u.m.Start(context.Background(), c.spec); !errors.Is(err, ErrScope) || !errors.Is(err, leadunit.ErrInvalidSpec) {
			t.Errorf("%s at user scope: %v", c.name, err)
		}
	}
	if n := len(u.run.recorded()) + len(u.run.fileCalls()); n != 0 {
		t.Fatalf("%d tool calls", n)
	}
}

func testGoFileCondition(t *testing.T) {
	f := newBoundFix(t)
	for _, c := range f.cases(t) {
		argv, err := startArgv(SystemScope(), c.spec, DefaultTimeout)
		if err != nil {
			t.Fatal(err)
		}
		goFile := f.l.LauncherRun + "/go/" + c.spec.Unit
		if c.spec.GoFile != goFile {
			t.Fatalf("%s: go-file %q", c.name, c.spec.GoFile)
		}
		run := []string{"Conditions", "a(sbbs)", "1", "ConditionPathExists", "false", "false", goFile}
		if n := countRuns(argv, run); n != 1 {
			t.Errorf("%s: %d condition runs in %q", c.name, n, argv)
		}
		for _, w := range argv {
			switch {
			case w == "Conditions" || w == "ConditionPathExists":
			case strings.HasPrefix(w, "Condition"), strings.HasPrefix(w, "Assert"):
				t.Errorf("%s: the word %q", c.name, w)
			}
		}
		if n := countRuns(argv, []string{"ConditionPathExists"}); n != 1 {
			t.Errorf("%s: %d ConditionPathExists words", c.name, n)
		}
		// The count after "fail" is the number of properties rendered.
		parseStartProps(t, argv)
	}

	// managedProperty renders its four names and nothing else.
	for _, p := range leadunit.ManagedProperties(f.leadHolder) {
		if _, err := managedProperty(p); err != nil {
			t.Errorf("%s: %v", p.Name, err)
		}
		if _, err := managedProperty(leadunit.Property{Name: p.Name}); err == nil {
			t.Errorf("%s with an empty value rendered", p.Name)
		}
	}
	for _, p := range []leadunit.Property{
		{Name: "ConditionPathIsDirectory", Value: "/x"}, {Name: "ConditionPathExistsGlob", Value: "/x"},
		{Name: "Wants", Value: "x.service"}, {Name: "Conditions", Value: "/x"}, {Name: "AssertPathExists", Value: "/x"},
		{Name: "", Value: "x"}, {Name: "user", Value: "x"},
	} {
		if parts, err := managedProperty(p); err == nil {
			t.Errorf("%s rendered as %q", p.Name, parts)
		}
	}
	parts, err := managedProperty(leadunit.Property{Name: "ConditionPathExists", Value: "/x/y"})
	if err != nil {
		t.Fatal(err)
	}
	mustEqual(t, parts, []string{"Conditions", "a(sbbs)", "1", "ConditionPathExists", "false", "false", "/x/y"})

	// A go-file that is not the unit's own is refused by Start with no call.
	for _, c := range f.cases(t) {
		for name, goFile := range map[string]string{
			"another unit's":  f.l.LauncherRun + "/go/" + f.leadWorkload.Unit + "x",
			"the holder's":    f.l.LauncherRun + "/go/" + f.leadHolder.Unit,
			"the workload's":  f.l.LauncherRun + "/go/" + f.coordWorkload.Unit,
			"no base name":    f.l.LauncherRun + "/go/",
			"relative":        "go/" + c.spec.Unit,
			"not clean":       f.l.LauncherRun + "/go/../go/" + c.spec.Unit,
			"empty":           "",
			"the unit's name": c.spec.Unit,
		} {
			s := c.spec
			s.GoFile = goFile
			if goFile == c.spec.GoFile {
				continue
			}
			refusedWithoutACall(t, c.name+" go-file "+name, s)
		}
	}
}

func testWorkloadBoundToHolder(t *testing.T) {
	f := newBoundFix(t)
	// The two whole goldens of the coordinator.
	holder, err := startArgv(SystemScope(), f.coordHolder, DefaultTimeout)
	if err != nil {
		t.Fatal(err)
	}
	mustEqual(t, holder, f.wantCoordHolderArgv(t))
	workload, err := startArgv(SystemScope(), f.coordWorkload, DefaultTimeout)
	if err != nil {
		t.Fatal(err)
	}
	mustEqual(t, workload, f.wantCoordWorkloadArgv(t))

	bindsTo := func(argv []string, unit string) bool {
		for _, p := range boundProps {
			if !containsRun(argv, []string{p, "as", "1", unit}) {
				return false
			}
		}
		return true
	}
	has := func(argv []string) bool {
		for _, p := range boundProps {
			if contains(argv, p) {
				return true
			}
		}
		return false
	}
	argvOf := func(s leadunit.Spec) []string {
		t.Helper()
		argv, err := startArgv(SystemScope(), s, DefaultTimeout)
		if err != nil {
			t.Fatal(err)
		}
		return argv
	}
	leadHolder := argvOf(f.leadHolder)
	leadWorkload := argvOf(f.leadWorkload)
	// The lead's holder is bound to nothing; each workload to the holder of
	// its own tuple; the coordinator's holder to its parent lead's holder.
	if has(leadHolder) {
		t.Errorf("the lead's holder is bound: %q", leadHolder)
	}
	if !bindsTo(leadWorkload, f.leadHolder.Unit) || !bindsTo(workload, f.coordHolder.Unit) || !bindsTo(holder, f.leadHolder.Unit) {
		t.Errorf("a binding is not to the expected holder")
	}
	// Its own name is the one word that is its name, once; no other unit is
	// named but its parent's holder, never the lead's workload.
	if contains(holder, f.leadWorkload.Unit) || contains(holder, f.coordWorkload.Unit) || countRuns(holder, []string{f.coordHolder.Unit}) != 1 {
		t.Errorf("the coordinator's holder names a unit other than its parent's holder: %q", holder)
	}
	if contains(workload, f.leadHolder.Unit) || contains(leadWorkload, f.coordHolder.Unit) {
		t.Errorf("a workload names the holder of another tuple")
	}
	for _, p := range boundProps {
		for _, argv := range [][]string{leadWorkload, workload, holder} {
			if n := countRuns(argv, []string{p}); n != 1 {
				t.Errorf("%d %s properties", n, p)
			}
		}
	}

	// A parent that is not the derived one is refused with no call.
	for _, c := range f.cases(t) {
		if c.spec.Parent == "" {
			continue
		}
		for name, parent := range map[string]string{
			"the parent lead's holder": f.leadHolder.Unit,
			"its own name":             c.spec.Unit,
			"a legacy name":            "ataniq-lead-demo.service",
			"the lead's workload":      f.leadWorkload.Unit,
			"the coordinator's holder": f.coordHolder.Unit,
			"none":                     "",
		} {
			if parent == c.spec.Parent {
				continue
			}
			s := c.spec
			s.Parent = parent
			refusedWithoutACall(t, c.name+" with parent "+name, s)
		}
	}
	// And a parent on the lead's holder is refused too.
	s := f.leadHolder
	s.Parent = f.coordHolder.Unit
	refusedWithoutACall(t, "lead holder with a parent", s)
}
