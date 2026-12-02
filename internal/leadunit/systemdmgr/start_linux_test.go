package systemdmgr

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/leadunit"
)

// TestStartArgvGolden holds the written-out argv goldens of Start: the user
// scope's, which never changed, and the system scope's of a bound spec (see
// bound_fixture_linux_test.go).
func TestStartArgvGolden(t *testing.T) {
	t.Run("UserScopeUnchanged", func(t *testing.T) {
		got, err := startArgv(Scope{}, validSpec(), DefaultTimeout)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{
			"busctl", "--user", "--timeout=5s", "--", "call",
			"org.freedesktop.systemd1", "/org/freedesktop/systemd1", "org.freedesktop.systemd1.Manager",
			"StartTransientUnit", "ssa(sv)a(sa(sv))", unitName, "fail", "9",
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
		mustEqual(t, got, want)
	})
	t.Run("SeparateUIDs", testSeparateUIDs)
	t.Run("PrivateHandoff", testPrivateHandoff)
	t.Run("NoLegacyListeners", testNoLegacyListeners)
	t.Run("GoFileCondition", testGoFileCondition)
	t.Run("WorkloadBoundToHolder", testWorkloadBoundToHolder)
	t.Run("BoundSpecScopeChecked", testBoundSpecScopeChecked)
}

// Caller text that starts with a dash never reaches a tool as an option: the
// options of busctl end with "--" before the verb, whatever the command's
// arguments, the environment, the working directory or the intent hold.
func TestStartArgvDashLeadingWordsFollowTheTerminator(t *testing.T) {
	s := validSpec()
	s.Argv = []string{"/usr/bin/lead", "--ignore-term", "-q", "--system", "--address=unix:path=/x", "-H", "host", "--", "--expect-reply=no", "--json=short"}
	s.Intent = "-intent"
	got, err := startArgv(Scope{}, s, DefaultTimeout)
	if err != nil {
		t.Fatal(err)
	}
	// Nothing of the caller stands before the terminator: the first
	// terminator is the one after busctl's own options, and the command's
	// words, dash-leading as they are, arrive whole and after it.
	mustEqual(t, got[:5], []string{"busctl", "--user", "--timeout=5s", "--", "call"})
	if indexOf(got, "--") != 3 {
		t.Fatalf("the first terminator is not at 3: %q", got)
	}
	mustEqual(t, got[len(got)-len(s.Argv)-3:len(got)-3], s.Argv)
	if !containsRun(got, []string{"Description", "s", "ataniq lead epoch=3 intent=-intent"}) {
		t.Fatalf("description with a dash-leading intent: %q", got)
	}
}

// The systemctl calls put the unit after "--", and the unit is the only caller
// text in them.
func TestSystemctlArgvGolden(t *testing.T) {
	mustEqual(t, showArgv(Scope{}, unitName),
		[]string{"systemctl", "--user", "show", "--all", "--property=" + showProperties, "--", unitName})
	mustEqual(t, userManagerGroupArgv(),
		[]string{"systemctl", "--user", "show", "--all", "--property=ControlGroup", "--", "-.slice"})
}

// A unit name that starts with a dash is refused by every entry point before
// any tool is run.
func TestUnitNameWithALeadingDashIsRefusedBeforeAnyCall(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	for _, name := range []string{"-x.service", "--user.service", "-.service", "-ataniq-lead-demo.service"} {
		s := validSpec()
		s.Unit = name
		if _, err := r.m.Start(ctx, s); !errors.Is(err, leadunit.ErrInvalidSpec) {
			t.Errorf("Start %q: %v", name, err)
		}
		if _, err := r.m.Inspect(ctx, name); !errors.Is(err, leadunit.ErrInvalidSpec) {
			t.Errorf("Inspect %q: %v", name, err)
		}
		st := leadunit.State{Unit: name, InvocationID: inv1, ControlGroup: cgUnit, ControlGroupID: groupID(idA)}
		if err := r.m.Signal(ctx, st, syscall.SIGTERM); !errors.Is(err, leadunit.ErrInvalidSpec) {
			t.Errorf("Signal %q: %v", name, err)
		}
		if ok, err := r.m.Empty(ctx, st); ok || !errors.Is(err, leadunit.ErrInvalidSpec) {
			t.Errorf("Empty %q: %v %v", name, ok, err)
		}
		if ok, err := r.m.Empty(ctx, leadunit.State{Unit: name}); ok || !errors.Is(err, leadunit.ErrInvalidSpec) {
			t.Errorf("Empty (case 3) %q: %v %v", name, ok, err)
		}
	}
	if n := len(r.run.recorded()); n != 0 {
		t.Fatalf("%d tool calls for a name with a leading dash: %v", n, r.run.recorded())
	}
}

// The command's arguments reach the call as single elements and the
// expansion of $VAR is switched off with the flag, in the rendered arguments.
func TestStartArgvExecStartExDisablesExpansion(t *testing.T) {
	argv, err := startArgv(Scope{}, validSpec(), DefaultTimeout)
	if err != nil {
		t.Fatal(err)
	}
	i := indexOf(argv, "ExecStartEx")
	if i < 0 || argv[i+1] != "a(sasas)" {
		t.Fatalf("no ExecStartEx a(sasas) in %q", argv)
	}
	if argv[len(argv)-3] != "1" || argv[len(argv)-2] != "no-env-expand" || argv[len(argv)-1] != "0" {
		t.Fatalf("flags are not 1 no-env-expand before the empty aux list: %q", argv[len(argv)-4:])
	}
	if indexOf(argv, "ExecStart") >= 0 {
		t.Fatal("plain ExecStart expands environment variables")
	}
	if !contains(argv, "$HOME") {
		t.Fatal("the argument is not carried literally")
	}
}

// A spec with a parent adds the three bound properties, each a list of one
// unit name, right after the fixed ones; nothing else moves.
func TestStartArgvBoundGolden(t *testing.T) {
	s := validSpec()
	s.Parent = "ataniq-lead-parent.service"
	got, err := startArgv(Scope{}, s, DefaultTimeout)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"busctl", "--user", "--timeout=5s", "--", "call",
		"org.freedesktop.systemd1", "/org/freedesktop/systemd1", "org.freedesktop.systemd1.Manager",
		"StartTransientUnit", "ssa(sv)a(sa(sv))", unitName, "fail", "12",
		"Type", "s", "exec",
		"CollectMode", "s", "inactive-or-failed",
		"KillMode", "s", "control-group",
		"Restart", "s", "no",
		"TimeoutStopUSec", "t", "2000000",
		"BindsTo", "as", "1", "ataniq-lead-parent.service",
		"PartOf", "as", "1", "ataniq-lead-parent.service",
		"After", "as", "1", "ataniq-lead-parent.service",
		"Description", "s", "ataniq lead epoch=3 intent=intent-7",
		"WorkingDirectory", "s", "/srv/work",
		"Environment", "as", "2", "A=1", "PATH=/usr/bin:/bin",
		"ExecStartEx", "a(sasas)", "1", "/usr/bin/lead", "5", "/usr/bin/lead", "--name", "a b", "$HOME", "%h", "1", "no-env-expand",
		"0",
	}
	mustEqual(t, got, want)

	// Without a parent none of the three is in the call.
	plain, err := startArgv(Scope{}, validSpec(), DefaultTimeout)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"BindsTo", "PartOf", "After"} {
		if indexOf(plain, name) >= 0 {
			t.Errorf("%s in the call of a unit with no parent: %q", name, plain)
		}
	}
}

func TestStartArgvCarriesEveryBoundProperty(t *testing.T) {
	s := validSpec()
	s.Parent = "ataniq-lead-parent.service"
	argv, err := startArgv(Scope{}, s, DefaultTimeout)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range leadunit.BoundProperties(s.Parent) {
		parts, err := boundProperty(p)
		if err != nil {
			t.Fatalf("%s: %v", p.Name, err)
		}
		if !containsRun(argv, parts) {
			t.Errorf("bound property %s=%s is not in the call as %q", p.Name, p.Value, parts)
		}
	}
	n := 4 + len(leadunit.FixedProperties()) + len(leadunit.BoundProperties(s.Parent))
	i := indexOf(argv, "fail")
	if i < 0 || argv[i+1] != fmt.Sprint(n) {
		t.Fatalf("property count after the mode: %q, want %d", argv[i+1:i+2], n)
	}
}

func TestBoundPropertyRefusesWhatItDoesNotKnow(t *testing.T) {
	for _, p := range []leadunit.Property{
		{Name: "Requires", Value: "x.service"},
		{Name: "BindsTo", Value: ""},
	} {
		if _, err := boundProperty(p); err == nil {
			t.Errorf("%v accepted", p)
		}
	}
}

// A parent that is not a unit name never reaches a tool: the spec is refused
// before any call, a parent that starts with a dash included.
func TestStartRefusesAnInvalidParentBeforeAnyCall(t *testing.T) {
	r := newRig(t)
	for _, parent := range []string{"-x.service", "--user.service", "a b.service", "parent", unitName} {
		s := validSpec()
		s.Parent = parent
		if _, err := r.m.Start(context.Background(), s); !errors.Is(err, leadunit.ErrInvalidSpec) {
			t.Errorf("%q: %v", parent, err)
		}
	}
	if n := len(r.run.recorded()); n != 0 {
		t.Fatalf("%d tool calls: %v", n, r.run.recorded())
	}
}

func TestStartWithAParentSendsTheBoundProperties(t *testing.T) {
	r := newRig(t)
	s := validSpec()
	s.Parent = "ataniq-lead-parent.service"
	r.setUnit(with(loadedProps(), "BindsTo", s.Parent))
	st, err := r.m.Start(context.Background(), s)
	if err != nil || st.Parent != s.Parent {
		t.Fatalf("%+v %v", st, err)
	}
	calls := r.run.recorded()
	if len(calls) != 2 || calls[0][0] != "busctl" || !containsRun(calls[0], []string{"BindsTo", "as", "1", s.Parent}) {
		t.Fatalf("%q", calls)
	}
}

func TestStartArgvEmptyEnvironmentAndTimeout(t *testing.T) {
	s := validSpec()
	s.Env = nil
	s.Argv = []string{"/bin/x"}
	argv, err := startArgv(Scope{}, s, 1500*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if argv[2] != "--timeout=2s" {
		t.Fatalf("timeout %q", argv[2])
	}
	i := indexOf(argv, "Environment")
	mustEqual(t, argv[i:i+3], []string{"Environment", "as", "0"})
	mustEqual(t, argv[len(argv)-9:], []string{"ExecStartEx", "a(sasas)", "1", "/bin/x", "1", "/bin/x", "1", "no-env-expand", "0"})
}

func TestStartArgvCarriesEveryFixedProperty(t *testing.T) {
	argv, err := startArgv(Scope{}, validSpec(), DefaultTimeout)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range leadunit.FixedProperties() {
		parts, err := fixedProperty(p)
		if err != nil {
			t.Fatalf("%s: %v", p.Name, err)
		}
		if !containsRun(argv, parts) {
			t.Errorf("fixed property %s=%s is not in the call as %q", p.Name, p.Value, parts)
		}
	}
	// Exactly the fixed ones, plus Description, WorkingDirectory, Environment
	// and ExecStartEx.
	n := 4 + len(leadunit.FixedProperties())
	i := indexOf(argv, "fail")
	if i < 0 || argv[i+1] != fmt.Sprint(n) {
		t.Fatalf("property count after the mode: %q, want %d", argv[i+1:i+2], n)
	}
}

func TestFixedPropertyRendersNoNewPrivileges(t *testing.T) {
	for value, want := range map[string]string{"yes": "true", "no": "false"} {
		parts, err := fixedProperty(leadunit.Property{Name: "NoNewPrivileges", Value: value})
		if err != nil {
			t.Fatalf("%s: %v", value, err)
		}
		mustEqual(t, parts, []string{"NoNewPrivileges", "b", want})
	}
}

func TestFixedPropertyRefusesWhatItDoesNotKnow(t *testing.T) {
	for _, p := range []leadunit.Property{
		{Name: "MemoryMax", Value: "1G"},
		{Name: "NoNewPrivileges", Value: "maybe"},
		{Name: "TimeoutStopSec", Value: "soon"},
		{Name: "TimeoutStopSec", Value: "0s"},
	} {
		if _, err := fixedProperty(p); err == nil {
			t.Errorf("%v accepted", p)
		}
	}
}

func TestStartSuccessInspectsOnceAndReturnsItsState(t *testing.T) {
	r := newRig(t)
	st, err := r.m.Start(context.Background(), validSpec())
	if err != nil {
		t.Fatal(err)
	}
	if !st.Loaded || st.InvocationID != inv1 || st.Epoch != 3 || st.Intent != "intent-7" || !st.Ours || st.BootID != bootID {
		t.Fatalf("state %+v", st)
	}
	if st.ControlGroup != cgUnit || st.ControlGroupID != groupID(idA) || st.MainPID != 321 || st.Active != leadunit.ActiveActive {
		t.Fatalf("state %+v", st)
	}
	mustEqual(t, r.callNames(), []string{"busctl", "systemctl show"})
	mustEqual(t, r.run.recorded()[1], []string{"systemctl", "--user", "show", "--all", "--property=" + showProperties, "--", unitName})
}

func TestStartAcceptedJobWithUnitAlreadyGoneReturnsItsState(t *testing.T) {
	r := newRig(t)
	r.setUnit(notFoundProps())
	st, err := r.m.Start(context.Background(), validSpec())
	if err != nil || st.Loaded {
		t.Fatalf("%+v %v", st, err)
	}
}

func TestStartInvalidSpecCallsNothing(t *testing.T) {
	r := newRig(t)
	s := validSpec()
	s.Epoch = 0
	_, err := r.m.Start(context.Background(), s)
	if !errors.Is(err, leadunit.ErrInvalidSpec) || len(r.run.recorded()) != 0 {
		t.Fatalf("%v %v", err, r.run.recorded())
	}
}

func TestStartContextDoneBeforeCallsNothing(t *testing.T) {
	r := newRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := r.m.Start(ctx, validSpec())
	if !errors.Is(err, context.Canceled) || errors.Is(err, leadunit.ErrReplyLost) || len(r.run.recorded()) != 0 {
		t.Fatalf("%v %v", err, r.run.recorded())
	}
}

func TestStartUnitExists(t *testing.T) {
	for _, msg := range []string{
		"Call failed: Unit " + unitName + " was already loaded or has a fragment file.\n",
		"Call failed: Unit " + unitName + " already exists.\n",
	} {
		r := newRig(t)
		r.start = func() (string, error) { return msg, exitErr() }
		_, err := r.m.Start(context.Background(), validSpec())
		if !errors.Is(err, leadunit.ErrUnitExists) || errors.Is(err, leadunit.ErrReplyLost) {
			t.Fatalf("%q: %v", msg, err)
		}
		mustEqual(t, r.callNames(), []string{"busctl"})
	}
}

// The text of "nothing was started" is matched as its own, not as a phrase
// anywhere in the output: a "Failed to connect to bus" that is not the start
// of the output is one more failure after the request and a lost reply.
func TestStartUnreachableIsMatchedAsThePrefixOfTheOutput(t *testing.T) {
	r := newRig(t)
	r.start = func() (string, error) { return "  Failed to connect to bus: No such file or directory\n", exitErr() }
	if _, err := r.m.Start(context.Background(), validSpec()); !errors.Is(err, leadunit.ErrUnavailable) || errors.Is(err, leadunit.ErrReplyLost) {
		t.Fatalf("prefix: %v", err)
	}
	for name, out := range map[string]string{
		"second line": "Call failed: Connection timed out\nFailed to connect to bus: x\n",
		"inside":      "Call failed: Failed to connect to bus: x\n",
		"lower case":  "failed to connect to bus: x\n",
		"shorter":     "Failed to connect to\n",
	} {
		r := newRig(t)
		r.start = func() (string, error) { return out, exitErr() }
		_, err := r.m.Start(context.Background(), validSpec())
		if !errors.Is(err, leadunit.ErrReplyLost) || errors.Is(err, leadunit.ErrUnavailable) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A message about another unit, or with more text, is not recognised as the
// refusal for this one and degrades to a lost reply.
func TestStartUnitExistsOnlyForThisUnit(t *testing.T) {
	for _, msg := range []string{
		"Call failed: Unit other.service was already loaded or has a fragment file.\n",
		"Call failed: Unit " + unitName + " was already loaded or has a fragment file.\nmore\n",
	} {
		r := newRig(t)
		r.start = func() (string, error) { return msg, exitErr() }
		_, err := r.m.Start(context.Background(), validSpec())
		if !errors.Is(err, leadunit.ErrReplyLost) || errors.Is(err, leadunit.ErrUnitExists) {
			t.Fatalf("%q: %v", msg, err)
		}
	}
}

func TestStartManagerUnreachableBeforeTheRequest(t *testing.T) {
	cases := map[string]func() (string, error){
		"connect failure": func() (string, error) {
			return "Failed to connect to bus: No medium found\n", exitErr()
		},
		"not launched": func() (string, error) {
			return "", fmt.Errorf("%w: %w", ErrNotLaunched, fs.ErrNotExist)
		},
	}
	for name, h := range cases {
		r := newRig(t)
		r.start = h
		_, err := r.m.Start(context.Background(), validSpec())
		if !errors.Is(err, leadunit.ErrUnavailable) || errors.Is(err, leadunit.ErrReplyLost) {
			t.Fatalf("%s: %v", name, err)
		}
		if len(r.run.recorded()) != 1 {
			t.Fatalf("%s: retried: %v", name, r.callNames())
		}
	}
}

func TestStartFailuresAfterTheRequestAreLostReplies(t *testing.T) {
	cases := map[string]func() (string, error){
		"exit status": func() (string, error) { return "", exitErr() },
		"bus timeout": func() (string, error) { return "Call failed: Connection timed out\n", exitErr() },
		"no reply": func() (string, error) {
			return "Call failed: Message recipient disconnected from message bus without replying\n", exitErr()
		},
		"bus refusal":    func() (string, error) { return "Call failed: Access denied\n", exitErr() },
		"runner timeout": func() (string, error) { return "", context.DeadlineExceeded },
		"runner cancel":  func() (string, error) { return "", context.Canceled },
		"killed":         func() (string, error) { return "o \"/org/freedesktop/systemd1/job/4", errors.New("signal: killed") },
		"other error":    func() (string, error) { return "", errBoom },
		"empty reply":    func() (string, error) { return "", nil },
		"partial reply":  func() (string, error) { return "o \"/org/freedesktop/systemd1/job/", nil },
		"unparsable":     func() (string, error) { return "garbage\n", nil },
		"not a job":      func() (string, error) { return "o \"/org/freedesktop/systemd1/unit/x\"\n", nil },
		"job number":     func() (string, error) { return "o \"/org/freedesktop/systemd1/job/x1\"\n", nil },
		"two replies":    func() (string, error) { return jobReply + jobReply, nil },
	}
	for name, h := range cases {
		r := newRig(t)
		r.start = h
		st, err := r.m.Start(context.Background(), validSpec())
		if !errors.Is(err, leadunit.ErrReplyLost) || !reflect.DeepEqual(st, leadunit.State{}) {
			t.Fatalf("%s: %+v %v", name, st, err)
		}
		if errors.Is(err, leadunit.ErrUnitExists) || errors.Is(err, leadunit.ErrUnavailable) {
			t.Fatalf("%s: wrong class: %v", name, err)
		}
		mustEqual(t, r.callNames(), []string{"busctl"}) // no inspection, no retry
	}
}

func TestStartTimeoutAfterTheRequestIsALostReply(t *testing.T) {
	run := &blockingRunner{}
	m := newManager(run, newFakeKernel(), 30*time.Millisecond)
	_, err := m.Start(context.Background(), validSpec())
	if !errors.Is(err, leadunit.ErrReplyLost) || !errors.Is(err, context.DeadlineExceeded) || run.calls != 1 {
		t.Fatalf("%v calls=%d", err, run.calls)
	}
}

func TestStartCallerContextEndsDuringTheCallIsALostReply(t *testing.T) {
	run := &blockingRunner{}
	m := newManager(run, newFakeKernel(), 0)
	ctx := deadlineCtx(t, 30*time.Millisecond)
	_, err := m.Start(ctx, validSpec())
	if !errors.Is(err, leadunit.ErrReplyLost) || run.calls != 1 {
		t.Fatalf("%v calls=%d", err, run.calls)
	}
}

func TestStartInspectionFailureAfterAcceptedJobIsALostReply(t *testing.T) {
	cases := map[string]func(r *rig){
		"show fails":      func(r *rig) { r.showFn = func() (string, error) { return "", errBoom } },
		"show partial":    func(r *rig) { r.showFn = func() (string, error) { return "Id=" + unitName + "\nLoadState=loa", nil } },
		"cgroup unread":   func(r *rig) { r.k.lookupErr[cgUnit] = errors.New("permission denied") },
		"cgroup missing":  func(r *rig) { delete(r.k.groups, cgUnit) },
		"boot id missing": func(r *rig) { r.k.bootErr = errBoom },
	}
	for name, setup := range cases {
		r := newRig(t)
		setup(r)
		st, err := r.m.Start(context.Background(), validSpec())
		if !errors.Is(err, leadunit.ErrReplyLost) || !reflect.DeepEqual(st, leadunit.State{}) {
			t.Fatalf("%s: %+v %v", name, st, err)
		}
		if n := len(r.run.recorded()); n != 2 {
			t.Fatalf("%s: %d calls (retried?): %v", name, n, r.callNames())
		}
	}
}

func TestStartReadsBackAForeignDescriptionAsNotOurs(t *testing.T) {
	// The job was accepted and the unit reads back with another description:
	// the state says so and the caller decides.
	r := newRig(t)
	r.setUnit(with(loadedProps(), "Description", "something else"))
	st, err := r.m.Start(context.Background(), validSpec())
	if err != nil || st.Ours || st.Epoch != 0 {
		t.Fatalf("%+v %v", st, err)
	}
}

func TestStartNeverCarriesUnitTextInTheCommandLine(t *testing.T) {
	r := newRig(t)
	r.setUnit(with(loadedProps(), "Description", "x; touch /tmp/marker"))
	if _, err := r.m.Start(context.Background(), validSpec()); err != nil {
		t.Fatal(err)
	}
	for _, c := range r.run.recorded() {
		if strings.Contains(strings.Join(c, " "), "touch") {
			t.Fatalf("text of the unit in %q", c)
		}
	}
}

func indexOf(s []string, v string) int {
	for i, x := range s {
		if x == v {
			return i
		}
	}
	return -1
}

func contains(s []string, v string) bool { return indexOf(s, v) >= 0 }

func containsRun(s, run []string) bool {
	for i := 0; i+len(run) <= len(s); i++ {
		ok := true
		for j := range run {
			if s[i+j] != run[j] {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}
