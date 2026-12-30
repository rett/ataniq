package leaddaemon

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/leadsandbox/sandboxnet"
)

// The tests of the planner's egress words and of the request's egress step.
// Every proxy here is a fake policy with made-up values under .test and a
// listener of the test process on 127.0.0.1; no test depends on what the
// policy of managed starts names, beyond reading it.

func init() {
	// One default for the whole test binary, under every tag set: the
	// request's egress step passes without a dial. A test that needs another
	// check replaces it and restores it.
	planEgressCheck = func(planNetwork) error { return nil }
}

// mpeSwap sets *p to v for the test and restores it when the test ends.
func mpeSwap[T any](t *testing.T, p *T, v T) {
	t.Helper()
	old := *p
	*p = v
	t.Cleanup(func() { *p = old })
}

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

func mpeNetwork(n planNetwork) func() (planNetwork, error) {
	return func() (planNetwork, error) { return n, nil }
}

func TestManagedPlanEgressWords(t *testing.T) {
	policy := mpManagedPolicy()
	otherRevision := "1"
	if policy.CardEgressRevision() == otherRevision {
		otherRevision = "2"
	}
	// The first form of the policy has the same text and another revision.
	first, err := sandboxnet.LookupPolicy(sandboxnet.PolicyProviderOnly1)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		set  func(*mpWorld)
	}{
		{"the words of provider-only/1", func(w *mpWorld) {
			card := mpCard()
			card.Sandbox.Egress, card.Sandbox.EgressRevision = first.CardText(), first.CardEgressRevision()
			w.put("tools", mpFile(t, "tools", mpWorkspace, card), 0o644)
		}},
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

func TestManagedPlanEgressCheckOnlyWhenProxied(t *testing.T) {
	calls := 0
	mpeSwap(t, &planEgressCheck, func(planNetwork) error { calls++; return nil })
	var log []string
	logf := func(f string, a ...any) { log = append(log, fmt.Sprintf(f, a...)) }

	// The managed policy as it is, whatever it names.
	policy := mpManagedPolicy()
	err := planRequestEgress("tools", "lead", logf)
	switch {
	case !policy.HasProxy():
		if err != nil || calls != 0 || len(log) != 0 {
			t.Errorf("a managed policy without a proxy: %v, %d checks, log %q", err, calls, log)
		}
	case policy.Ready():
		if err != nil || calls != 1 || len(log) != 0 {
			t.Errorf("a ready managed policy with a proxy: %v, %d checks, log %q", err, calls, log)
		}
	default:
		if !errors.Is(err, ErrPlanInvalid) || calls != 0 || len(log) != 1 {
			t.Errorf("a managed policy with a proxy that is not ready: %v, %d checks, log %q", err, calls, log)
		}
	}

	// A policy without a proxy calls nothing.
	calls, log = 0, nil
	mpeSwap(t, &planEgressNetwork, mpeNetwork(mpWords{"sample words", "1"}))
	if err := planRequestEgress("tools", "lead", logf); err != nil || calls != 0 || len(log) != 0 {
		t.Errorf("a policy without a proxy: %v, %d checks, log %q", err, calls, log)
	}

	// The reads of the plan never call the check, under a ready proxy too.
	mpeSwap(t, &planEgressNetwork, mpeNetwork(mpeReadyProxy()))
	mpeSwap(t, &planEgressCheck, func(planNetwork) error {
		t.Error("a read of the plan ran the egress check")
		return nil
	})
	w := newMPWorld(t)
	w.p.network = mpeReadyProxy()
	card := mpCard()
	card.Sandbox.Egress, card.Sandbox.EgressRevision = mpeText, mpeRevision
	w.put("tools", mpFile(t, "tools", mpWorkspace, card), 0o644)
	if _, err := w.plan(); err != nil {
		t.Errorf("a plan under a proxy policy: %v", err)
	}
	if _, err := w.p.boundFacts("tools", "lead"); err != nil {
		t.Errorf("bound facts under a proxy policy: %v", err)
	}
}

func TestManagedPlanEgressCheckLast(t *testing.T) {
	mpeSwap(t, &planEgressNetwork, mpeNetwork(mpeReadyProxy()))
	// fixture is a start fixture whose plan and egress check write their
	// order, the plan refusing when *refuse holds and the check answering
	// *answer.
	fixture := func(t *testing.T, refuse *bool, answer *error) (*startFixture, *[]string) {
		order := &[]string{}
		mpeSwap(t, &planEgressCheck, func(planNetwork) error {
			*order = append(*order, "check")
			return *answer
		})
		f := newStartFixtureWith(t, func(x *mrRun) {
			plan := x.cfg.Plan
			x.cfg.Plan = func(project, role string) (StartPlan, error) {
				*order = append(*order, "plan")
				if *refuse {
					return StartPlan{}, ErrPlanInvalid
				}
				return plan(project, role)
			}
		})
		return f, order
	}
	forbidden := func(t *testing.T, f *startFixture, r clientapi.Response) {
		t.Helper()
		if r.OK || r.Error == nil || r.Error.Code != clientapi.CodeForbidden {
			t.Fatalf("the request = %+v (%+v)", r, r.Error)
		}
		if ids := f.seat.pendingIDs(); len(ids) != 0 {
			t.Fatalf("a card was raised: %v", ids)
		}
	}

	t.Run("a plan refused at the request", func(t *testing.T) {
		refuse, answer := true, error(nil)
		f, order := fixture(t, &refuse, &answer)
		forbidden(t, f, f.request())
		if !reflect.DeepEqual(*order, []string{"plan"}) {
			t.Errorf("the order %q: the check ran after a refused plan", *order)
		}
	})
	t.Run("a check that refuses", func(t *testing.T) {
		refuse, answer := false, error(egressRefusal(planEgressPortFloor))
		f, order := fixture(t, &refuse, &answer)
		forbidden(t, f, f.request())
		if !reflect.DeepEqual(*order, []string{"plan", "check"}) {
			t.Errorf("the order %q", *order)
		}
		if log := f.x.log.String(); !strings.Contains(log, "start plan of alpha/lead: refused egress-port-floor\n") {
			t.Errorf("the log lacks the code:\n%s", log)
		}
	})
	// The step comes after the judge: a start the judge refuses is answered
	// policy-unavailable and never reaches the egress check.
	t.Run("a judge that refuses", func(t *testing.T) {
		refuse, answer := false, error(nil)
		f, order := fixture(t, &refuse, &answer)
		h, ok := f.x.desk.h.(interface{ clearStartPolicy() })
		if !ok {
			t.Fatal("the fixture cannot clear the start policy")
		}
		h.clearStartPolicy()
		r := f.request()
		if r.OK || r.Error == nil || r.Error.Code != "policy-unavailable" {
			t.Fatalf("the request = %+v (%+v)", r, r.Error)
		}
		if ids := f.seat.pendingIDs(); len(ids) != 0 {
			t.Fatalf("a card was raised: %v", ids)
		}
		if !reflect.DeepEqual(*order, []string{"plan"}) {
			t.Errorf("the order %q: the egress check ran before or despite the judge", *order)
		}
	})
	t.Run("a check that passes", func(t *testing.T) {
		refuse, answer := false, error(nil)
		f, order := fixture(t, &refuse, &answer)
		id := f.card()
		if !reflect.DeepEqual(*order, []string{"plan", "check"}) {
			t.Errorf("the order %q: the check is not once after the plan", *order)
		}
		if ids := f.seat.pendingIDs(); len(ids) != 1 || ids[0] != id {
			t.Errorf("the raised cards are %v, not %q", ids, id)
		}
	})
}

// TestManagedPlanEgressNotAtApprovalOrBind: a whole start makes one egress
// check, at the request; the reads of the plan when the approval is taken
// and before the bind make none.
func TestManagedPlanEgressNotAtApprovalOrBind(t *testing.T) {
	mpeSwap(t, &planEgressNetwork, mpeNetwork(mpeReadyProxy()))
	calls := 0
	mpeSwap(t, &planEgressCheck, func(planNetwork) error {
		calls++
		if calls > 1 {
			t.Errorf("egress check %d: only the request checks", calls)
		}
		return nil
	})
	f := newStartFixture(t)
	reads := 0
	f.beforePlan = func() { reads++ }
	id := f.card()
	f.approve(id)
	f.home.reply = f.boundReply
	// The fixture has no launcher, so after the bind the start ends
	// start-failed; a recheck that refused would end it launch-changed.
	r := f.start(id, "cmd-1")
	if !r.OK || strings.Contains(string(r.Result), "launch-changed") {
		t.Fatalf("the start = %+v (%+v)", r, r.Error)
	}
	f.bind()
	if ls, err := f.m.reg.BoundLaunches(); err != nil || len(ls) != 1 {
		t.Fatalf("bound launches %+v, %v", ls, err)
	}
	if calls != 1 || reads < 3 {
		t.Errorf("%d egress checks over %d reads of the plan", calls, reads)
	}
}

func TestManagedPlanEgressRefusals(t *testing.T) {
	ready := mpeNetwork(mpeReadyProxy())
	for _, c := range []struct {
		name    string
		network func() (planNetwork, error)
		check   func(planNetwork) error
		code    string
	}{
		{"a lookup error", func() (planNetwork, error) { return nil, errors.New("zzmark lookup") }, nil, "egress-not-ready"},
		{"a policy that is not ready", mpeNetwork(mpeProxy{port: 841}), nil, "egress-not-ready"},
		{"a check error", ready, func(planNetwork) error { return egressRefusal(planEgressPortFloor) }, "egress-port-floor"},
		{"a check error of no code", ready, func(planNetwork) error { return errors.New("zzmark check") }, "egress-unanswered"},
		{"no check", ready, nil, "egress-unanswered"},
	} {
		calls := 0
		mpeSwap(t, &planEgressNetwork, c.network)
		check := c.check
		if c.name != "no check" {
			check = func(n planNetwork) error {
				calls++
				if c.check == nil {
					t.Errorf("%s: the check ran", c.name)
					return nil
				}
				return c.check(n)
			}
		}
		mpeSwap(t, &planEgressCheck, check)
		var log []string
		err := planRequestEgress("tools", "lead", func(f string, a ...any) { log = append(log, fmt.Sprintf(f, a...)) })
		if !errors.Is(err, ErrPlanInvalid) || strings.Contains(err.Error(), "zzmark") {
			t.Errorf("%s: err = %v", c.name, err)
		}
		if want := []string{"start plan of tools/lead: refused " + c.code}; !reflect.DeepEqual(log, want) {
			t.Errorf("%s: log %q, want %q", c.name, log, want)
		}
		if c.check != nil && calls != 1 {
			t.Errorf("%s: %d checks", c.name, calls)
		}
	}
}

// mpeListen is a peer of one connection on 127.0.0.1: it reads the request's
// head, sends it on the channel and hands the connection to serve, then
// closes it. A nil serve accepts nothing.
func mpeListen(t *testing.T, serve func(*net.TCPConn)) (*net.TCPListener, <-chan []byte) {
	t.Helper()
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan []byte, 1)
	if serve == nil {
		t.Cleanup(func() { l.Close() })
		return l, got
	}
	done := make(chan struct{})
	t.Cleanup(func() {
		l.Close()
		<-done
	})
	go func() {
		defer close(done)
		c, err := l.AcceptTCP()
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		var req []byte
		var b [1]byte
		for !bytes.HasSuffix(req, []byte("\r\n\r\n")) && len(req) < 4096 {
			if _, err := io.ReadFull(c, b[:]); err != nil {
				got <- req
				return
			}
			req = append(req, b[0])
		}
		got <- req
		serve(c)
	}()
	return l, got
}

func mpeAnswer(head string) func(*net.TCPConn) {
	return func(c *net.TCPConn) { _, _ = c.Write([]byte(head)) }
}

func TestCheckEgressProxyAnswers(t *testing.T) {
	floor := []byte("1024")
	var floorErr error
	floorReads := 0
	mpeSwap(t, &planReadPortFloor, func() ([]byte, error) { floorReads++; return floor, floorErr })
	mpeSwap(t, &planEgressTimeout, 100*time.Millisecond)
	policy := func(l *net.TCPListener) mpeProxy {
		return mpeProxy{addr: l.Addr().(*net.TCPAddr).AddrPort(), port: 841, ready: true}
	}
	code := func(err error) string {
		var r egressRefusal
		if !errors.As(err, &r) {
			return ""
		}
		return string(r)
	}
	signed := "HTTP/1.1 403 Forbidden\r\nAtaniq-Egress: " + mpeSignature + "\r\nContent-Length: 0\r\n\r\n"

	t.Run("a signed 403", func(t *testing.T) {
		l, got := mpeListen(t, mpeAnswer(signed))
		start := time.Now()
		err := checkEgressProxy(policy(l))
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("a signed 403 is refused: %v", err)
		}
		if req := <-got; !bytes.Equal(req, sandboxnet.ProxyRequest(mpeProbe+":443")) {
			t.Errorf("the proxy received %q", req)
		}
		t.Logf("the signed 403 answered in %v", elapsed)
	})

	for _, c := range []struct {
		name  string
		serve func(*net.TCPConn)
	}{
		{"a wrong signature", mpeAnswer("HTTP/1.1 403 Forbidden\r\nAtaniq-Egress: sample-proxy/1 tunnels=fedcba9876543210\r\n\r\n")},
		{"two signatures", mpeAnswer("HTTP/1.1 403 Forbidden\r\nAtaniq-Egress: " + mpeSignature + "\r\nAtaniq-Egress: " + mpeSignature + "\r\n\r\n")},
		{"a 200", mpeAnswer("HTTP/1.1 200 Connection established\r\nAtaniq-Egress: " + mpeSignature + "\r\n\r\n")},
		{"a silent peer", func(c *net.TCPConn) { _, _ = io.Copy(io.Discard, c) }},
		// The peer answers a valid signed 403 only once the check has given
		// up: it waits until the check closes its side, which the check does
		// only when its one deadline has passed. No clock of the test bounds it.
		{"a signed 403 after the deadline", func(c *net.TCPConn) {
			_, _ = io.Copy(io.Discard, c)
			_, _ = c.Write([]byte(signed))
		}},
		{"a reset", func(c *net.TCPConn) { _ = c.SetLinger(0) }},
		{"a head over 1024 bytes", mpeAnswer("HTTP/1.1 403 Forbidden\r\nAtaniq-Egress: " + mpeSignature +
			"\r\nX-Sample: " + strings.Repeat("a", 1024) + "\r\n\r\n")},
	} {
		t.Run(c.name, func(t *testing.T) {
			l, _ := mpeListen(t, c.serve)
			// Only the code is asserted, never an upper bound of the time:
			// other builds run on the machine at the same time.
			if got := code(checkEgressProxy(policy(l))); got != "egress-unanswered" {
				t.Errorf("the code is %q", got)
			}
		})
	}

	for _, c := range []struct {
		name  string
		floor []byte
		err   error
	}{
		{"a floor at the host port", []byte("841"), nil},
		{"an unreadable floor", nil, errors.New("sample unreadable")},
	} {
		t.Run(c.name, func(t *testing.T) {
			floor, floorErr, floorReads = c.floor, c.err, 0
			t.Cleanup(func() { floor, floorErr = []byte("1024"), nil })
			l, _ := mpeListen(t, nil)
			if got := code(checkEgressProxy(policy(l))); got != "egress-port-floor" || floorReads != 1 {
				t.Errorf("the code is %q after %d floor reads", got, floorReads)
			}
			// A dial would have finished its handshake in the backlog.
			if err := l.SetDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
				t.Fatal(err)
			}
			if conn, err := l.Accept(); err == nil {
				conn.Close()
				t.Error("the check dialled the proxy")
			}
		})
	}
}
