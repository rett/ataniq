package launcher

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/authorityhost/netproof"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/launcher/client"
	"ataniq/internal/leadunit"
)

// proofCall is one call of Config.NetProof.
type proofCall struct {
	unit string
	want leadunit.Network
}

// journalBuffer is the journal of a rig's server.
type journalBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (j *journalBuffer) Write(p []byte) (int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.b.Write(p)
}

func (j *journalBuffer) String() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.b.String()
}

// observedProof is a proof of the unit's recorded invocation and control group.
// It takes the server's mutex, so a proof that ran under it would hang.
func (rg *rig) observedProof(unit string) NetworkProof {
	rg.srv.mu.Lock()
	defer rg.srv.mu.Unlock()
	o := rg.srv.store.st.names[unit].observed
	return NetworkProof{InvocationID: o.invocationID, ControlGroup: o.cgroupPath}
}

func (rg *rig) setProof(f func(ctx context.Context, unit string, want leadunit.Network) (NetworkProof, error)) {
	rg.mu.Lock()
	defer rg.mu.Unlock()
	rg.proof = f
}

func (rg *rig) proofCalls() []proofCall {
	rg.mu.Lock()
	defer rg.mu.Unlock()
	return slices.Clone(rg.proofs)
}

// seams counts the calls of the two seams of the network limit.
func (rg *rig) seams() [2]int {
	rg.mu.Lock()
	defer rg.mu.Unlock()
	return [2]int{rg.addrReads, len(rg.proofs)}
}

// networkTimes sets the budget and the step of the wait for one test.
func networkTimes(t *testing.T, budget, poll time.Duration) {
	b, p := networkBudget, networkPoll
	networkBudget, networkPoll = budget, poll
	t.Cleanup(func() { networkBudget, networkPoll = b, p })
}

// workloadUnits is the rig's manager with a script for the inspections of a
// workload, and of no other unit: the holder must stay live for the start to be
// sent at all. n counts from 1; the script may change the State or fail.
type workloadUnits struct {
	Units
	script func(n int, st *leadunit.State) error
	mu     sync.Mutex
	n      int
}

func (u *workloadUnits) Inspect(ctx context.Context, unit string) (leadunit.State, error) {
	st, err := u.Units.Inspect(ctx, unit)
	if err != nil || !strings.HasSuffix(unit, "-workload.service") {
		return st, err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.n++
	if u.script != nil {
		if err := u.script(u.n, &st); err != nil {
			return leadunit.State{}, err
		}
	}
	return st, nil
}

func (u *workloadUnits) count() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.n
}

// scriptWorkload puts the script between the server and the fake manager.
func (rg *rig) scriptWorkload(script func(n int, st *leadunit.State) error) *workloadUnits {
	u := &workloadUnits{Units: rg.units, script: script}
	rg.srv.cfg.Units = u
	return u
}

// mustBeSent fails the test unless the launch's workload was sent, its result
// and its observation are the last records, and no go-file is left.
func (rg *rig) mustBeSent(workload string) {
	rg.t.Helper()
	if rg.starts() != 2 || rg.lastSpec().Unit != workload {
		rg.t.Errorf("%d starts, the last of %s", rg.starts(), rg.lastSpec().Unit)
	}
	want := []string{"send " + workload, "result " + workload + " ok", "observed " + workload}
	if k := rg.recordKinds(); len(k) < 3 || !slices.Equal(k[len(k)-3:], want) {
		rg.t.Errorf("records %q, want %q at the end", k, want)
	}
	if g := rg.goFiles(); len(g) != 0 {
		rg.t.Errorf("go-files %v", g)
	}
	if n := rg.srv.store.st.names[workload]; n == nil || n.observed == nil || n.closed != "" {
		rg.t.Errorf("the workload's name: %+v", n)
	}
}

func provenLine(unit string, added int) string {
	return fmt.Sprintf("ataniq-launcher: network limit proven: unit %s policy %s host addresses added %d\n", unit, networkPolicy, added)
}

func notProvenLine(unit string, added int, reason string) string {
	return fmt.Sprintf("ataniq-launcher: network limit not proven: unit %s policy %s host addresses added %d: %s\n", unit, networkPolicy, added, reason)
}

// The proof runs once, for the workload alone, with the lists that were sent,
// after the observation is written and the go-file is gone.
func TestNetworkProofFollowsTheRecords(t *testing.T) {
	rg := newRig(t)
	rg.setAddrs(hostAddrs("203.0.113.7", "198.51.100.4", "10.0.0.9"))
	units := rg.scriptWorkload(nil)
	var kinds, files []string
	rg.setProof(func(_ context.Context, unit string, _ leadunit.Network) (NetworkProof, error) {
		kinds, files = rg.recordKinds(), rg.goFiles()
		return rg.observedProof(unit), nil
	})
	l := rg.startLead(1, 'a')
	if got := rg.proofCalls(); len(got) != 0 || rg.journal.String() != "" {
		t.Fatalf("the holder's start: proofs %+v, journal %q", got, rg.journal)
	}
	ok := rg.mustOK(rg.startWorkload(l.line))
	if ok.State == nil || ok.State.Unit != l.workload || ok.State.InvocationID == "" {
		t.Errorf("answer %+v", ok.State)
	}
	rg.mustBeSent(l.workload)
	added := addedPrefixes("198.51.100.4/32", "203.0.113.7/32")
	want := []proofCall{{l.workload, *networkGolden(added...)}}
	if got := rg.proofCalls(); !reflect.DeepEqual(got, want) {
		t.Errorf("proofs\n got  %+v\n want %+v", got, want)
	}
	if n := units.count(); n != 1 {
		t.Errorf("%d inspections of a workload that runs at once", n)
	}
	if len(kinds) == 0 || kinds[len(kinds)-1] != "observed "+l.workload || len(files) != 0 {
		t.Errorf("at the proof: records %q, go-files %v", kinds, files)
	}
	if got := rg.journal.String(); got != provenLine(l.workload, len(added)) {
		t.Errorf("journal %q", got)
	}
}

// The wait for the unit to run, and every way the wait and the proof fail:
// start-lost on the wire and ErrReplyLost through the daemon's client.
func TestNetworkProofOutcomes(t *testing.T) {
	const starting = 3
	pass := func(rg *rig) func(context.Context, string, leadunit.Network) (NetworkProof, error) { return nil }
	activating := func(st *leadunit.State) { st.Active, st.MainPID = leadunit.ActiveActivating, 0 }
	// then is a script that shows an activating unit first and then the change.
	then := func(change func(st *leadunit.State) error) func(int, *leadunit.State) error {
		return func(n int, st *leadunit.State) error {
			if n <= starting {
				activating(st)
				return nil
			}
			return change(st)
		}
	}
	set := func(f func(st *leadunit.State)) func(int, *leadunit.State) error {
		return then(func(st *leadunit.State) error { f(st); return nil })
	}
	const ended = "the unit ended before the proof, which says nothing about the network limit"
	for _, c := range []struct {
		name     string
		script   func(int, *leadunit.State) error
		proof    func(rg *rig) func(context.Context, string, leadunit.Network) (NetworkProof, error)
		budget   time.Duration
		inspects int // 0: more than one
		proofs   int
		reason   string // "" for a pass
	}{
		{name: "activating and then active", script: set(func(*leadunit.State) {}), inspects: starting + 1, proofs: 1},
		{name: "active without a main process first", script: func(n int, st *leadunit.State) error {
			if n <= starting {
				st.MainPID = 0
			}
			return nil
		}, inspects: starting + 1, proofs: 1},
		{name: "ends inactive", script: set(func(st *leadunit.State) { st.Active, st.MainPID = leadunit.ActiveInactive, 0 }), inspects: starting + 1, reason: ended},
		{name: "ends failed", script: set(func(st *leadunit.State) { st.Active, st.MainPID = leadunit.ActiveFailed, 0 }), inspects: starting + 1, reason: ended},
		{name: "is being stopped", script: set(func(st *leadunit.State) { st.Active = leadunit.ActiveDeactivating }), inspects: starting + 1, reason: ended},
		{name: "is no longer loaded", script: set(func(st *leadunit.State) {
			*st = leadunit.State{Unit: st.Unit, Active: leadunit.ActiveUnknown, BootID: st.BootID}
		}), inspects: starting + 1, reason: ended},
		{name: "is another invocation", script: set(func(st *leadunit.State) { st.InvocationID = strings.Repeat("e", 32) }), inspects: starting + 1,
			reason: "the unit has another invocation than the observed one"},
		{name: "is not the unit of the launch", script: set(func(st *leadunit.State) { st.DropInPaths = []string{"/etc/systemd/system/x.conf"} }), inspects: starting + 1,
			reason: "the unit is not shown to be the unit of the launch"},
		{name: "cannot be inspected", script: then(func(*leadunit.State) error { return leadunit.ErrUnavailable }), inspects: starting + 1,
			reason: "the unit cannot be inspected"},
		{name: "never runs", script: func(_ int, st *leadunit.State) error { activating(st); return nil }, budget: 300 * time.Millisecond,
			reason: "the unit was not running and proven in time"},
		{name: "the proof refuses", proof: func(*rig) func(context.Context, string, leadunit.Network) (NetworkProof, error) {
			return func(context.Context, string, leadunit.Network) (NetworkProof, error) {
				return NetworkProof{}, errors.New("planted reason")
			}
		}, inspects: 1, proofs: 1, reason: "planted reason"},
		{name: "the proof passes after the budget", budget: 300 * time.Millisecond, proof: func(rg *rig) func(context.Context, string, leadunit.Network) (NetworkProof, error) {
			return func(ctx context.Context, unit string, _ leadunit.Network) (NetworkProof, error) {
				<-ctx.Done()
				return rg.observedProof(unit), nil
			}
		}, inspects: 1, proofs: 1, reason: "the unit was not running and proven in time"},
		{name: "the proof is of another invocation", proof: func(rg *rig) func(context.Context, string, leadunit.Network) (NetworkProof, error) {
			return func(_ context.Context, unit string, _ leadunit.Network) (NetworkProof, error) {
				p := rg.observedProof(unit)
				p.InvocationID = strings.Repeat("e", 32)
				return p, nil
			}
		}, inspects: 1, proofs: 1, reason: "the proof is of another invocation than the observed one"},
		{name: "the proof is of another control group", proof: func(rg *rig) func(context.Context, string, leadunit.Network) (NetworkProof, error) {
			return func(_ context.Context, unit string, _ leadunit.Network) (NetworkProof, error) {
				p := rg.observedProof(unit)
				p.ControlGroup += "/x"
				return p, nil
			}
		}, inspects: 1, proofs: 1, reason: "the proof is of another control group than the observed one"},
	} {
		t.Run(c.name, func(t *testing.T) {
			budget := c.budget
			if budget == 0 {
				budget = 10 * time.Second
			}
			networkTimes(t, budget, time.Millisecond)
			if c.proof == nil {
				c.proof = pass
			}
			check := func(rg *rig, units *workloadUnits, workload string) {
				t.Helper()
				rg.mustBeSent(workload)
				if n := units.count(); n != c.inspects && (c.inspects != 0 || n < 2) {
					t.Errorf("%d inspections of the workload, want %d", n, c.inspects)
				}
				if n := len(rg.proofCalls()); n != c.proofs {
					t.Errorf("%d proofs, want %d", n, c.proofs)
				}
				line := provenLine(workload, 0)
				if c.reason != "" {
					line = notProvenLine(workload, 0, c.reason)
				}
				if got := rg.journal.String(); got != line {
					t.Errorf("journal %q, want %q", got, line)
				}
				if rg.signals() != 0 || !rg.fake.Loaded(workload) {
					t.Errorf("the launcher sent %d signals, the unit is loaded: %v", rg.signals(), rg.fake.Loaded(workload))
				}
			}

			// Over the wire.
			rg := newRig(t)
			units := rg.scriptWorkload(c.script)
			rg.setProof(c.proof(rg))
			l := rg.startLead(1, 'a')
			ok, ref := rg.startWorkload(l.line)
			if c.reason == "" {
				rg.mustOK(ok, ref)
			} else {
				rg.mustRefuse(ok, ref, brokerwire.CodeStartLost)
				if want := "the network limit is not proven: " + c.reason; ref.Detail != want {
					t.Errorf("detail %q, want %q", ref.Detail, want)
				}
			}
			check(rg, units, l.workload)

			// Through the daemon's client.
			rg = newRig(t)
			units = rg.scriptWorkload(c.script)
			rg.setProof(c.proof(rg))
			cl := rg.clientLead()
			st, err := cl.Start(context.Background(), leadunit.Spec{Unit: cl.Workload()})
			if c.reason == "" {
				if err != nil || st.Unit != cl.Workload() {
					t.Fatalf("client: %+v %v", st, err)
				}
			} else {
				var r *client.Refusal
				if !errors.Is(err, leadunit.ErrReplyLost) || errors.Is(err, leadunit.ErrUnavailable) || errors.Is(err, leadunit.ErrUnbound) || st.Unit != "" ||
					!errors.As(err, &r) || r.Code != brokerwire.CodeStartLost {
					t.Fatalf("client: %+v %v", st, err)
				}
			}
			check(rg, units, cl.Workload())
		})
	}
}

// clientLead starts a lead's holder through the daemon's client and returns the
// launch.
func (rg *rig) clientLead() *client.Launch {
	rg.t.Helper()
	line, rec := testRecord(rg.t, recOpts{act: rg.actSpec})
	l, err := rg.client().LaunchWithSecret([]byte(line), rigSecret, rigDefinition())
	if err != nil {
		rg.t.Fatal(err)
	}
	if _, err := l.Start(context.Background(), leadunit.Spec{Unit: rec.Unit.Name}); err != nil {
		rg.t.Fatal(err)
	}
	return l
}

// While the wait or the proof of a workload runs, the launcher serves the stops
// of that workload and of any launch. The start then ends start-lost.
func TestNetworkProofLeavesTheStopsServed(t *testing.T) {
	for _, during := range []string{"the wait", "the proof"} {
		t.Run(during, func(t *testing.T) {
			networkTimes(t, 30*time.Second, time.Millisecond)
			rg := newRig(t)
			entered, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			var units *workloadUnits
			if during == "the wait" {
				units = rg.scriptWorkload(func(_ int, st *leadunit.State) error {
					once.Do(func() { close(entered) })
					if st.Loaded {
						st.Active, st.MainPID = leadunit.ActiveActivating, 0
					}
					return nil
				})
				close(release)
			} else {
				units = rg.scriptWorkload(nil)
				rg.setProof(func(ctx context.Context, unit string, _ leadunit.Network) (NetworkProof, error) {
					p := rg.observedProof(unit)
					close(entered)
					<-release
					// The proof reads the unit again after its query.
					if st, err := rg.fake.Inspect(ctx, unit); err != nil || !st.Loaded {
						return NetworkProof{}, errors.New("the unit changed during the query")
					}
					return p, nil
				})
			}
			l := rg.startLead(1, 'a')
			req := &brokerwire.StartRequest{Seq: rg.next(), Line: l.line}
			type reply struct {
				ok  *brokerwire.OK
				ref *brokerwire.Refused
				err error
			}
			done := make(chan reply, 1)
			go func() {
				ok, ref, err := rg.callErr(brokerwire.KindStartWorkload, req)
				done <- reply{ok, ref, err}
			}()
			select {
			case <-entered:
			case r := <-done:
				t.Fatalf("the start ended early: %+v", r)
			}
			// Another request of the same launch, then the workload's stop.
			rg.mustOK(rg.inspect(l.line, l.holder))
			st := rg.mustOK(rg.fence(l.line, l.workload)).State
			rg.mustOK(rg.signal(l.line, l.workload, "SIGTERM", st))
			if a := rg.mustOK(rg.empty(l.line, l.workload, st)); a.Empty == nil || !*a.Empty {
				t.Errorf("empty after SIGTERM: %+v", a)
			}
			select {
			case r := <-done:
				if during == "the proof" {
					t.Fatalf("the start ended before its proof: %+v", r)
				}
				done <- r
			default:
			}
			if during == "the proof" {
				close(release)
			}
			r := <-done
			if r.err != nil {
				t.Fatal(r.err)
			}
			rg.mustRefuse(r.ok, r.ref, brokerwire.CodeStartLost)
			if n := len(rg.proofCalls()); (n == 1) != (during == "the proof") {
				t.Errorf("%d proofs", n)
			}
			if units.count() == 0 || strings.Count(rg.journal.String(), "\n") != 1 {
				t.Errorf("%d inspections, journal %q", units.count(), rg.journal)
			}
		})
	}
}

// A launcher that stops ends the wait at once.
func TestNetworkWaitEndsWithTheLauncher(t *testing.T) {
	rg := newRig(t)
	l := rg.startLead(1, 'a')
	rg.mustOK(rg.startWorkload(l.line))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	o := rg.observedProof(l.workload)
	w := &networkWait{units: rg.units, prove: rg.cfg.NetProof, journal: rg.journal, spec: rg.lastSpec(), invocation: o.InvocationID, group: o.ControlGroup}
	ref := w.run(ctx)
	if ref == nil || ref.Code != brokerwire.CodeStartLost || !strings.HasSuffix(ref.Detail, ": the launcher is stopping") {
		t.Errorf("%+v", ref)
	}
}

// hostSource is a host for the real proof: a workload unit in the slices of a
// managed unit, with the lists it was started with.
type hostSource struct {
	unit, slice string
	state       func() leadunit.State
	deny, allow string
	// accounting is a slice that has IPAccounting on, if any.
	accounting string
	// programs are the programs the kernel names.
	programs netproof.Cgroup
	// showErr fails the reading of the unit.
	showErr error
}

// chain is the names of the unit's slices, from its own up to the root slice.
func (h *hostSource) chain() []string {
	parts := strings.Split(strings.TrimSuffix(h.slice, ".slice"), "-")
	var out []string
	for n := len(parts); n > 0; n-- {
		out = append(out, strings.Join(parts[:n], "-")+".slice")
	}
	return append(out, netproof.RootSlice)
}

// group is the control group of the unit.
func (h *hostSource) group() string {
	g := "/" + h.unit
	for _, s := range h.chain()[:len(h.chain())-1] {
		g = "/" + s + g
	}
	return g
}

func (h *hostSource) Show(unit string) (string, error) {
	if h.showErr != nil {
		return "", h.showErr
	}
	st := h.state()
	return strings.Join([]string{"MainPID=" + fmt.Sprint(st.MainPID), "ControlGroup=" + h.group(), "Slice=" + h.slice, "IPAccounting=no",
		"IPAddressAllow=" + h.allow, "IPAddressDeny=" + h.deny, "IPIngressFilterPath=", "IPEgressFilterPath=", "RestrictNetworkInterfaces=~",
		"Id=" + unit, "InvocationID=" + st.InvocationID}, "\n") + "\n", nil
}

func (h *hostSource) ShowSlice(slice string) (string, error) {
	chain := h.chain()
	i := slices.Index(chain, slice)
	if i < 0 {
		return "", errors.New("no such slice")
	}
	parent, accounting := "", "no"
	if i+1 < len(chain) {
		parent = chain[i+1]
	}
	if slice == h.accounting {
		accounting = "yes"
	}
	return "Slice=" + parent + "\nIPAccounting=" + accounting + "\nIPAddressAllow=\nIPAddressDeny=\nIPIngressFilterPath=\nIPEgressFilterPath=\nId=" + slice + "\n", nil
}

func (h *hostSource) ProcCgroup(int) (string, error) { return "0::" + h.group() + "\n", nil }

func (h *hostSource) Query(group string) (netproof.Cgroup, error) {
	if group != h.group() {
		return netproof.Cgroup{}, errors.New("no such control group")
	}
	return h.programs, nil
}

// words are the prefixes as one property of the manager shows them, last first:
// the manager keeps no order.
func words(list []netip.Prefix) string {
	var out []string
	for _, p := range slices.Backward(list) {
		out = append(out, p.String())
	}
	return strings.Join(out, " ")
}

// allMissing is netproof's reason when the manager shows none of the denied
// prefixes: their count, the first three in order, and how many more.
func allMissing(deny []netip.Prefix) string {
	sorted := slices.SortedFunc(slices.Values(deny), netip.Prefix.Compare)
	reason := fmt.Sprintf("IPAddressDeny: %d missing, 0 unexpected; missing", len(sorted))
	for _, p := range sorted[:min(len(sorted), 3)] {
		reason += " " + p.String()
	}
	if n := len(sorted) - 3; n > 0 {
		reason += fmt.Sprintf(" and %d more", n)
	}
	return reason
}

// realProof makes the rig run the real proof over a host whose workload is in
// the control group of a managed unit, which the fake manager then names too. The
// manager shows the lists of shown.
func (rg *rig) realProof(shown *leadunit.Network, change func(*hostSource)) {
	group := func(unit string) string {
		return (&hostSource{unit: unit, slice: profileNames().slicePrefix + tInst16 + ".slice"}).group()
	}
	rg.units.tweakStart = func(st *leadunit.State) {
		if strings.HasSuffix(st.Unit, "-workload.service") {
			st.ControlGroup = group(st.Unit)
		}
	}
	rg.scriptWorkload(func(_ int, st *leadunit.State) error { st.ControlGroup = group(st.Unit); return nil })
	rg.setProof(func(ctx context.Context, unit string, want leadunit.Network) (NetworkProof, error) {
		skb := func(id uint32) netproof.Attached {
			return netproof.Attached{Flags: 2, Programs: []netproof.Program{{ID: id, Type: 8, Name: "sd_fw"}}}
		}
		h := &hostSource{unit: unit, slice: profileNames().slicePrefix + tInst16 + ".slice",
			state: func() leadunit.State { st, _ := rg.fake.Inspect(ctx, unit); return st },
			deny:  words(shown.Deny), allow: words(shown.Allow), programs: netproof.Cgroup{Ingress: skb(41), Egress: skb(42)}}
		change(h)
		return proveNetworkOf(h, unit, want)
	})
}

// The launcher's lists through the real proof, over a host with the slices of a
// managed unit.
func TestNetworkProofForReal(t *testing.T) {
	slice := profileNames().slicePrefix + tInst16 + ".slice"
	long := strings.Repeat("x", 2*maxNetworkReason)
	added := addedPrefixes("203.0.113.7/32")
	golden := networkGolden(added...)
	last := golden.Deny[len(golden.Deny)-1].String()
	for _, c := range []struct {
		name   string
		change func(*hostSource)
		reason string
	}{
		{"passes", func(*hostSource) {}, ""},
		{"an empty deny list", func(h *hostSource) { h.deny = "" },
			allMissing(golden.Deny)},
		// The last is the host's own address where the launcher adds one.
		{"without the last denied prefix", func(h *hostSource) { h.deny = strings.TrimPrefix(h.deny, last+" ") },
			"IPAddressDeny: 1 missing, 0 unexpected; missing " + last},
		{"a wider allow list", func(h *hostSource) { h.allow += " 10.0.0.0/8" },
			"IPAddressAllow: 0 missing, 1 unexpected; unexpected 10.0.0.0/8"},
		{"accounting on the unit's slice", func(h *hostSource) { h.accounting = slice },
			"the parent slice " + slice + " has IPAccounting yes, not no"},
		{"accounting on the root slice", func(h *hostSource) { h.accounting = "-.slice" },
			"the parent slice -.slice has IPAccounting yes, not no"},
		{"no program for egress", func(h *hostSource) { h.programs.Egress.Programs = nil },
			"no program is attached for egress (a count of 0): the address filter is not in place"},
		{"a source error of two lines", func(h *hostSource) { h.showErr = errors.New("planted\nataniq-launcher: \x1b[31mred\xff") },
			"systemctl show before the query: planted?ataniq-launcher: ?[31mred?"},
		{"a long source error", func(h *hostSource) { h.showErr = errors.New(long) },
			("systemctl show before the query: " + long)[:maxNetworkReason]},
	} {
		t.Run(c.name, func(t *testing.T) {
			rg := newRig(t)
			rg.setAddrs(hostAddrs("203.0.113.7"))
			rg.realProof(golden, c.change)
			l := rg.startLead(1, 'a')
			ok, ref := rg.startWorkload(l.line)
			rg.mustBeSent(l.workload)
			if got := rg.lastSpec().Slice; got != slice {
				t.Fatalf("the workload's slice is %s, the test's %s", got, slice)
			}
			line := provenLine(l.workload, len(added))
			if c.reason == "" {
				if got := rg.mustOK(ok, ref).State.ControlGroup; !strings.HasPrefix(got, "/ataniq.slice/") || !strings.HasSuffix(got, "/"+slice+"/"+l.workload) {
					t.Errorf("the control group %s is not one of a managed unit", got)
				}
			} else {
				rg.mustRefuse(ok, ref, brokerwire.CodeStartLost)
				if want := brokerwire.Detail("the network limit is not proven: " + c.reason); ref.Detail != want {
					t.Errorf("detail %q, want %q", ref.Detail, want)
				}
				line = notProvenLine(l.workload, len(added), c.reason)
			}
			if got := rg.journal.String(); got != line {
				t.Errorf("journal\n got  %q\n want %q", got, line)
			}
		})
	}
}

// stopThroughClient closes a unit as the daemon does: fence, SIGTERM and the
// proof that its control group is empty.
func stopThroughClient(t *testing.T, l *client.Launch, unit string) {
	t.Helper()
	ctx := context.Background()
	if _, err := l.Inspect(ctx, unit); err != nil {
		t.Errorf("inspect %s: %v", unit, err)
	}
	if _, err := l.Observe(ctx, unit); err != nil {
		t.Errorf("observe %s: %v", unit, err)
	}
	st, err := l.Fence(ctx, unit)
	if err != nil || !st.Loaded || st.InvocationID == "" {
		t.Fatalf("fence %s: %+v %v", unit, st, err)
	}
	if err := l.Signal(ctx, st, syscall.SIGTERM); err != nil {
		t.Fatalf("SIGTERM %s: %v", unit, err)
	}
	if empty, err := l.Empty(ctx, st); err != nil || !empty {
		t.Fatalf("empty %s: %v %v", unit, empty, err)
	}
}

// No stop depends on the limit: after a failed proof, and after a good start on
// a host whose addresses changed or cannot be read and whose proof would
// refuse, the launch is closed through the daemon's client and neither seam is
// called again.
func TestStopsNeverNeedTheNetworkLimit(t *testing.T) {
	refuses := func(context.Context, string, leadunit.Network) (NetworkProof, error) {
		return NetworkProof{}, errors.New("planted")
	}
	for _, c := range []struct {
		name  string
		start bool // the start answers OK
		after func(rg *rig)
	}{
		{"after a failed proof", false, func(*rig) {}},
		{"the addresses cannot be read", true, func(rg *rig) {
			rg.setAddrs(hostAddrs())
			rg.setProof(refuses)
		}},
		{"the host has another address", true, func(rg *rig) {
			rg.setAddrs(hostAddrs("203.0.113.8"))
			rg.setProof(refuses)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			rg := newRig(t)
			rg.setAddrs(hostAddrs("203.0.113.7"))
			if !c.start {
				rg.setProof(refuses)
			}
			l := rg.clientLead()
			if _, err := l.Start(ctx, leadunit.Spec{Unit: l.Workload()}); (err == nil) != c.start {
				t.Fatalf("start: %v", err)
			}
			rg.mustBeSent(l.Workload())
			c.after(rg)
			before := rg.seams()
			stopThroughClient(t, l, l.Workload())
			stopThroughClient(t, l, l.Holder())
			if err := l.Retire(ctx); err != nil {
				t.Errorf("retire: %v", err)
			}
			if got := rg.seams(); got != before || before != [2]int{1, 1} {
				t.Errorf("address reads and proofs %v, before the stops %v", got, before)
			}
			for _, n := range []string{l.Workload(), l.Holder()} {
				if rg.fake.Loaded(n) || rg.srv.store.st.names[n].closed != stageGone {
					t.Errorf("%s: loaded %v, closed %q", n, rg.fake.Loaded(n), rg.srv.store.st.names[n].closed)
				}
			}
		})
	}
}
