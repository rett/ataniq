package assert

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/leadsandbox/profile"
)

const (
	agentUnitName = "ataniq-agent-notes.service"
	agentCgroup   = "/user.slice/user-1000.slice/user@1000.service/app.slice/" + agentUnitName
)

func TestCheckAgentUnit(t *testing.T) {
	held, on := fakeLock{held: true}, fakeLinger{on: true}
	for _, tc := range []struct {
		name   string
		cgroup string
		unit   string
		lock   RoleLock
		linger Lingering
		want   Status
		detail string
	}{
		{"held, own unit, lingering", agentCgroup, agentUnitName, held, on, StatusOK, "lingering is on"},
		{"lingering off", agentCgroup, agentUnitName, held, fakeLinger{}, StatusOK, "lingering is off, so the agent ends when the user logs out"},
		{"lingering that cannot be asked", agentCgroup, agentUnitName, held, fakeLinger{err: errors.New("no answer")}, StatusOK, "lingering is not known: no answer"},
		{"no lingering source", agentCgroup, agentUnitName, held, nil, StatusOK, "lingering was not asked"},

		{"lock not held", agentCgroup, agentUnitName, fakeLock{}, on, StatusFailed, "does not hold the lock"},
		{"lock that cannot be asked", agentCgroup, agentUnitName, fakeLock{err: errors.New("no answer")}, on, StatusNotChecked, "the role lock"},
		{"no lock", agentCgroup, agentUnitName, nil, on, StatusNotChecked, "no role lock to ask"},

		{"another agent's unit", strings.Replace(agentCgroup, "notes", "other", 1), agentUnitName, held, on, StatusFailed, "is not the agent's unit"},
		{"the login session", "/user.slice/user-1000.slice/session-2.scope", agentUnitName, held, on, StatusFailed, "is not the agent's unit"},
		{"a group below the unit", agentCgroup + "/below", agentUnitName, held, on, StatusFailed, "is not the agent's unit"},
		{"a unit whose name ends the same", strings.Replace(agentCgroup, "ataniq-agent", "x-ataniq-agent", 1), agentUnitName, held, on, StatusFailed, "is not the agent's unit"},
		{"a unit that is gone", agentCgroup + " (deleted)", agentUnitName, held, on, StatusFailed, "is not the agent's unit"},
		{"the root group", "/", agentUnitName, held, on, StatusFailed, "is not the agent's unit"},
		{"no control group", "", agentUnitName, held, on, StatusNotChecked, "not an absolute clean path"},
		{"a relative control group", agentCgroup[1:], agentUnitName, held, on, StatusNotChecked, "not an absolute clean path"},
		{"an unclean control group", "/user.slice/../" + agentUnitName, agentUnitName, held, on, StatusNotChecked, "not an absolute clean path"},
		{"no unit name", agentCgroup, "", held, on, StatusNotChecked, "no unit name"},
		{"a unit name that is a path", "/a/b", "a/b", held, on, StatusNotChecked, "no unit name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := CheckAgentUnit(AgentUnit{OwnCgroup: tc.cgroup, Unit: tc.unit}, tc.lock, tc.linger, "arc-lead", "someone")
			if r.Number != 9 || r.ID != IDRoleLockLingering || r.Status != tc.want || !strings.Contains(r.Detail, tc.detail) {
				t.Errorf("%+v, want %s with %q", r, tc.want, tc.detail)
			}
		})
	}
}

// The new form goes with the policy without a network device and with no other,
// and the other two forms go with no such policy. A wrong pair asks nothing.
func TestRunOutsideAgentUnitGoesWithThePolicy(t *testing.T) {
	agent := &AgentUnit{OwnCgroup: agentCgroup, Unit: agentUnitName}
	const unit, slice = "ataniq-sample-holder.service", "ataniq-sample.slice"
	managed := &ManagedUnit{OwnCgroup: "/system.slice/" + slice + "/" + unit, HolderUnit: unit, Slice: slice, WorkspaceLockHeld: true}
	open, limited := testSpec(profile.Runtimes()[0]), limitedSpec()
	for _, tc := range []struct {
		name    string
		spec    Spec
		agent   *AgentUnit
		managed *ManagedUnit
		lock    bool
		want    Status
	}{
		{"the agent's unit", socketSpec(t), agent, nil, true, StatusOK},
		{"no unit", socketSpec(t), nil, nil, true, StatusFailed},
		{"a managed unit", socketSpec(t), nil, managed, false, StatusFailed},
		{"both units", socketSpec(t), agent, managed, false, StatusFailed},
		{"the agent's unit under open", open, agent, nil, true, StatusFailed},
		{"the agent's unit under drop-local", limited, agent, nil, true, StatusFailed},
		{"the agent's unit under provider-only", proxySpec(t), agent, nil, true, StatusFailed},
		{"both units under provider-only", proxySpec(t), agent, managed, false, StatusFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var locks, lingers int
			in := OutsideInput{Spec: tc.spec, Role: "arc-lead", User: "someone", Sys: goodSystem(tc.spec), Agent: tc.agent, Managed: tc.managed}
			if tc.lock {
				in.Lock, in.Linger = countingLock{&locks}, countingLinger{&lingers}
			}
			out := RunOutside(in)
			if len(out) != 6 || out[4].ID != IDRoleLockLingering || out[4].Status != tc.want {
				t.Fatalf("%+v, want %s", out, tc.want)
			}
			if asked := locks + lingers; (tc.want == StatusOK) != (asked == 2) {
				t.Errorf("asked %d questions", asked)
			}
		})
	}
}

// Nothing here excuses assertion 10: without a store it is not checked, and that
// alone keeps the whole report from allowing a start.
func TestSocketPolicyAssertion10StaysNotChecked(t *testing.T) {
	s := socketSpec(t)
	f := goodSystem(s)
	out := RunOutside(OutsideInput{
		Spec: s, Role: "arc-lead", User: "someone", Version: "2.1.0", Now: t0,
		Binds: []profile.Bind{{Kind: profile.KindRoBind, Inside: "/usr", Source: "/usr"}},
		Walk:  StartWalk{Made: true, PreviousStopped: true},
		Sys:   f, Lock: fakeLock{held: true}, Linger: fakeLinger{},
		Agent: &AgentUnit{OwnCgroup: agentCgroup, Unit: agentUnitName},
	})
	// The canary is a real listener, which another test starts.
	i := slices.IndexFunc(out, func(r Result) bool { return r.ID == IDLoopbackUnreach+OutsideSuffix })
	out[i].Status = StatusOK
	rep := RunInside(s, f).With(out...)
	want(t, rep, 10, StatusNotChecked, "no qualification record store to ask")
	if p := Problems(rep, s, RequireAll); len(p) != 1 || !strings.HasPrefix(p[0], "assertion 10 (qualification-record): not checked") {
		t.Errorf("problems %q, want assertion 10 alone", p)
	}
	s.Optional = []int{10}
	if err := s.Validate(); err == nil {
		t.Error("a spec may excuse assertion 10")
	}
}
