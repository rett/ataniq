package leaddaemon

import (
	"net/netip"
	"reflect"
	"testing"
)

// The tests of the planner's egress words. Every proxy here is a fake policy
// with made-up values under .test; no test depends on what the policy of
// managed starts names, beyond reading it.

// mpeProxy is a fake network policy with an egress proxy.
type mpeProxy struct {
	addr  netip.AddrPort
	port  uint16
	ready bool
}

const (
	mpeText      = "HTTPS only through a sample proxy; checked at start"
	mpeRevision  = "9"
	mpeProbe     = "refusal-probe.test"
	mpeSignature = "sample-proxy/1 tunnels=0123456789abcdef"
)

func (mpeProxy) CardText() string                { return mpeText }
func (mpeProxy) CardEgressRevision() string      { return mpeRevision }
func (mpeProxy) HasProxy() bool                  { return true }
func (n mpeProxy) Ready() bool                   { return n.ready }
func (n mpeProxy) ProxyHostAddr() netip.AddrPort { return n.addr }
func (n mpeProxy) ProxyHostPort() uint16         { return n.port }
func (mpeProxy) RefusalProbe() string            { return mpeProbe }
func (mpeProxy) EgressSignature() string         { return mpeSignature }

// mpeReadyProxy is a ready fake proxy policy at an address nothing listens
// on: a test that dials it fails.
func mpeReadyProxy() mpeProxy {
	return mpeProxy{addr: netip.MustParseAddrPort("127.0.0.1:9"), port: 841, ready: true}
}

func TestManagedPlanEgressWords(t *testing.T) {
	policy := mpManagedPolicy()
	otherRevision := "1"
	if policy.CardEgressRevision() == otherRevision {
		otherRevision = "2"
	}
	for _, c := range []struct {
		name string
		set  func(*mpWorld)
	}{
		{"another egress text", func(w *mpWorld) {
			card := mpCard()
			card.Sandbox.Egress = "IPv4 open; nothing denied; sample words"
			w.put("tools", mpFile(t, "tools", mpWorkspace, card), 0o644)
		}},
		{"another egress revision", func(w *mpWorld) {
			card := mpCard()
			card.Sandbox.EgressRevision = otherRevision
			w.put("tools", mpFile(t, "tools", mpWorkspace, card), 0o644)
		}},
		{"a policy of other words", func(w *mpWorld) { w.p.network = mpeReadyProxy() }},
		{"no network", func(w *mpWorld) { w.p.network = nil }},
	} {
		for _, read := range []string{"plan", "boundFacts"} {
			w := newMPWorld(t)
			c.set(w)
			var plan StartPlan
			var err error
			if read == "plan" {
				plan, err = w.plan()
			} else {
				plan, err = w.p.boundFacts("tools", "lead")
			}
			what := c.name + " (" + read + ")"
			w.refusedAs(what, err, ErrPlanInvalid, "egress-words, render the inputs again")
			if !reflect.DeepEqual(plan, StartPlan{}) || w.reads != 1 || len(w.log) != 1 {
				t.Errorf("%s: plan %+v, file reads %d, log %q", what, plan, w.reads, w.log)
			}
		}
	}
	// The policy's own words pass, on both reads.
	w := newMPWorld(t)
	plan, err := w.plan()
	if err != nil || plan.Start.Sandbox.Egress != policy.CardText() || plan.Start.Sandbox.EgressRevision != policy.CardEgressRevision() {
		t.Fatalf("the policy's words: %+v, %v", plan.Start.Sandbox, err)
	}
	if bound, err := w.p.boundFacts("tools", "lead"); err != nil || !reflect.DeepEqual(bound, plan) {
		t.Fatalf("the policy's words, bound facts: %v", err)
	}
}
