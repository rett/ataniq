package client_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	awire "ataniq/internal/assignment/wire"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/launcher/client"
	"ataniq/internal/launchhandoff/definition"
	"ataniq/internal/leadunit"
	"ataniq/internal/peercred"
	"ataniq/internal/unitid"
)

var (
	_ leadunit.Manager = (*client.Launch)(nil)
	_ leadunit.Fencer  = (*client.Launch)(nil)
)

const (
	authority   = "8f3a1c5e8f3a1c5e8f3a1c5e8f3a1c5e8f3a1c5e8f3a1c5e8f3a1c5e8f3a1c5e"
	incarnation = "2b6094e12b6094e12b6094e12b6094e1"
	inv         = "0123456789abcdef0123456789abcdef"
	cgroup      = "/system.slice/x.service"
)

func hexOf(c byte, n int) string { return strings.Repeat(string(rune(c)), n) }

// record seals a lead launch with a fixed test key.
func record(t *testing.T, role string, epoch uint64, intent byte) (string, launchrec.Record) {
	t.Helper()
	priv := ed25519.NewKeyFromSeed([]byte("client fixture home key, test!!!"))
	key := assignment.Key{Home: authority, Project: "p", Role: "lead"}
	r := launchrec.Record{
		Schema: launchrec.Schema, Sequence: 1, PreviousHash: hexOf('0', 64), LogID: hexOf('d', 32),
		Ledger:       launchrec.LedgerRef{Digest: hexOf('9', 64), LedgerID: hexOf('e', 32), Sequence: 5},
		Key:          key,
		Head:         assignment.Head{BindingID: "bind-p-1", Generation: 4, Key: key, Phase: assignment.PhaseConfirmed, Revision: 9},
		PublicDigest: hexOf('1', 64),
		Holder:       launchrec.Holder{Authority: authority, BindingID: "bind-p-1", Incarnation: incarnation, Store: launchrec.DaemonStore},
		Role:         role, RoleEpoch: epoch, LaunchIntent: hexOf(intent, 32),
		ProfileDigest: hexOf('b', 64), BootID: "0f8e7d6c-5b4a-4938-8271-605f4e3d2c1b",
		IssuedBoottimeNS: 1_000_000_000_000, NotAfterBoottimeNS: 1_000_000_000_000 + launchrec.StartWindowNS,
		Session:          launchrec.Session{Fence: 7, SessionKeyID: awire.KeyID(priv.Public().(ed25519.PublicKey)), WitnessRevision: 12},
		WitnessView:      launchrec.WitnessView{FreshReceiptDigest: hexOf('0', 64), SentBoottimeNS: 999_000_000_000, SentRealtimeNS: 1_795_000_000_000_000_000},
		ActivationDigest: hexOf('4', 64), RequestID: hexOf('a', 32), RequestDigest: hexOf('f', 64),
		Decision: &launchrec.Decision{CardID: "cc-20261128-0001", CardSHA256: hexOf('5', 64), DecidedAt: "2026-11-28T10:45:01Z", Kind: launchrec.DecisionKindSeatStart},
	}
	u, err := launchrec.DeriveUnit(r)
	if err != nil {
		t.Fatal(err)
	}
	r.Unit = u
	line, err := launchrec.Seal(priv, r)
	if err != nil {
		t.Fatal(err)
	}
	return string(line), r
}

// served is one request the scripted launcher received.
type served struct {
	kind byte
	req  brokerwire.Request
	body []byte
}

// script is a launcher that answers each request with handler, and records it.
type script struct {
	t       *testing.T
	handler func(kind byte, req brokerwire.Request) (*brokerwire.OK, *brokerwire.Refused, bool)
	mu      sync.Mutex
	got     []served
	dials   atomic.Int64
	peer    peercred.Cred
}

func newScript(t *testing.T, h func(kind byte, req brokerwire.Request) (*brokerwire.OK, *brokerwire.Refused, bool)) *script {
	return &script{t: t, handler: h, peer: peercred.Cred{UID: 0, GID: 0, PID: 1, Cgroup: "/system.slice/ataniq-launcher.service"}}
}

func (s *script) dial(ctx context.Context) (net.Conn, error) {
	s.dials.Add(1)
	c1, c2 := net.Pipe()
	go func() {
		defer c2.Close()
		f, err := brokerwire.ReadFrame(c2, 5*time.Second, 5*time.Second)
		if err != nil {
			return
		}
		req, err := brokerwire.DecodeRequest(f.Kind, f.Body)
		if err != nil {
			s.t.Errorf("the client sent a request that does not decode: %v", err)
			return
		}
		s.mu.Lock()
		s.got = append(s.got, served{f.Kind, req, f.Body})
		s.mu.Unlock()
		ok, ref, drop := s.handler(f.Kind, req)
		if drop {
			return
		}
		if ref != nil {
			ref.Seq = frame.Counter(req.RequestSeq())
			brokerwire.WriteRefused(c2, *ref)
			return
		}
		if ok == nil {
			ok = &brokerwire.OK{}
		}
		ok.Seq = frame.Counter(req.RequestSeq())
		brokerwire.WriteOK(c2, *ok)
	}()
	return c1, nil
}

func (s *script) client() *client.Client {
	c, err := client.New(client.Config{Dial: s.dial, Peers: &peercred.Fake{Cred: s.peer}, Timeout: 5 * time.Second})
	if err != nil {
		s.t.Fatal(err)
	}
	return c
}

func (s *script) last() served {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.got) == 0 {
		s.t.Fatal("the launcher received nothing")
	}
	return s.got[len(s.got)-1]
}

func stateBody(unit string, loaded bool) *brokerwire.StateBody {
	b := &brokerwire.StateBody{Unit: unit, Active: "unknown", Names: []string{}, DropInPaths: []string{}}
	if loaded {
		b.Loaded, b.Active, b.InvocationID, b.ControlGroup, b.ControlGroupID, b.MainPID = true, "active", inv, cgroup, "1:2:0", 77
		b.Names, b.Transient, b.Slice, b.User = []string{unit}, true, "ataniq-8f3a1c5e8f3a1c5e.slice", "ataniq-h01"
	}
	return b
}

// testSecret is the marker secret: 32 obvious test bytes.
func testDefinition() []byte {
	digest := "123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef0"
	card := `{"kind":"start","schema":"ataniq.control-card/1","start":{"definition":{"sha256":"` + digest + `"}}}`
	approval, err := definition.Encode(digest, card)
	if err != nil {
		panic(err)
	}
	return approval
}

func testSecret() brokerwire.HolderSecret {
	return brokerwire.HolderSecret(bytes.Repeat([]byte{0x5a}, 32))
}

// secretForms are the ways the marker could be written: raw, hex in both
// cases, and both base64 alphabets.
func secretForms() []string {
	m := bytes.Repeat([]byte{0x5a}, 32)
	h := hex.EncodeToString(m)
	return []string{string(m), h, strings.ToUpper(h), base64.StdEncoding.EncodeToString(m), base64.URLEncoding.EncodeToString(m),
		base64.RawStdEncoding.EncodeToString(m), base64.RawURLEncoding.EncodeToString(m)}
}

func TestLauncherClient(t *testing.T) {
	line, rec := record(t, "p/lead", 1, 'a')
	holder, _ := rec.Tuple().UnitName(unitid.Holder)
	workload, _ := rec.Tuple().UnitName(unitid.Workload)
	recLine := strings.TrimSuffix(line, "\n")
	ctx := context.Background()

	t.Run("HolderBootLimit", func(t *testing.T) {
		const limit = 123456789012345
		s := newScript(t, func(kind byte, req brokerwire.Request) (*brokerwire.OK, *brokerwire.Refused, bool) {
			return &brokerwire.OK{State: stateBody(holder, true)}, nil, false
		})
		c, err := client.New(client.Config{Dial: s.dial, Peers: &peercred.Fake{Cred: s.peer}, BootLimitNS: limit})
		if err != nil {
			t.Fatal(err)
		}
		l, err := c.LaunchWithSecret([]byte(line), testSecret(), testDefinition())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := l.Start(ctx, leadunit.Spec{Unit: holder}); err != nil {
			t.Fatal(err)
		}
		if got := s.last().req.(*brokerwire.StartHolderRequest).BootLimitNS; got != limit {
			t.Fatalf("got boot limit %d, want %d", got, limit)
		}
	})

	t.Run("OpsOverPipe", func(t *testing.T) {
		s := newScript(t, func(kind byte, req brokerwire.Request) (*brokerwire.OK, *brokerwire.Refused, bool) {
			switch kind {
			case brokerwire.KindStartHolder, brokerwire.KindInspect, brokerwire.KindObserve:
				name := holder
				if r, ok := req.(*brokerwire.NameRequest); ok {
					name = r.Name
				}
				return &brokerwire.OK{State: stateBody(name, true)}, nil, false
			case brokerwire.KindStartWorkload:
				return &brokerwire.OK{State: stateBody(workload, true)}, nil, false
			case brokerwire.KindFence:
				if req.(*brokerwire.NameRequest).Name == workload {
					return &brokerwire.OK{Consumed: &brokerwire.ConsumedBody{Consumed: true, Closed: brokerwire.StageFenced}}, nil, false
				}
				return &brokerwire.OK{State: stateBody(holder, false)}, nil, false
			case brokerwire.KindEmpty:
				yes := true
				return &brokerwire.OK{Empty: &yes}, nil, false
			case brokerwire.KindConsumed:
				return &brokerwire.OK{Consumed: &brokerwire.ConsumedBody{Consumed: true, Sent: true, Closed: brokerwire.StageGone}}, nil, false
			}
			return &brokerwire.OK{}, nil, false
		})
		c := s.client()
		for _, l := range [][]byte{[]byte(line), []byte(recLine), []byte(line)} {
			if _, err := c.Launch(l); err != nil {
				t.Fatalf("Launch: %v", err)
			}
		}
		l, err := c.LaunchWithSecret([]byte(line), testSecret(), testDefinition())
		if err != nil {
			t.Fatal(err)
		}
		if l.Holder() != holder || l.Workload() != workload {
			t.Fatalf("names %q %q", l.Holder(), l.Workload())
		}

		// Start of the holder carries the line and the secret, and nothing of
		// the spec.
		junk := leadunit.Spec{Unit: holder, Argv: []string{"/bin/sh"}, User: "root", Slice: "x.slice", Env: []string{"A=B"}}
		st, err := l.Start(ctx, junk)
		if err != nil || !st.Loaded || st.Unit != holder || st.InvocationID != inv || st.ControlGroupID != "1:2:0" || !st.Transient || st.Slice == "" || st.User != "ataniq-h01" || st.Active != leadunit.ActiveActive {
			t.Fatalf("Start: %+v %v", st, err)
		}
		g := s.last()
		want, _ := frame.Marshal(&brokerwire.StartHolderRequest{Seq: frame.Counter(g.req.RequestSeq()), Line: recLine, HolderSecret: testSecret(), Definition: testDefinition()}, frame.MaxFrame)
		if g.kind != brokerwire.KindStartHolder || !bytes.Equal(g.body, want) {
			t.Errorf("start-holder body %s, want %s", g.body, want)
		}
		if st, err := l.Start(ctx, leadunit.Spec{Unit: workload}); err != nil || st.Unit != workload || s.last().kind != brokerwire.KindStartWorkload {
			t.Fatalf("start workload: %+v %v", st, err)
		}
		if st, err := l.Inspect(ctx, holder); err != nil || !st.Loaded || s.last().kind != brokerwire.KindInspect {
			t.Fatalf("Inspect: %+v %v", st, err)
		}
		if st, err := l.Observe(ctx, workload); err != nil || st.Unit != workload || s.last().kind != brokerwire.KindObserve {
			t.Fatalf("Observe: %+v %v", st, err)
		}
		if st, err := l.Fence(ctx, holder); err != nil || st.Loaded || s.last().kind != brokerwire.KindFence {
			t.Fatalf("Fence: %+v %v", st, err)
		}
		if st, err := l.Fence(ctx, workload); err != nil || st.Loaded || st.Unit != workload {
			t.Fatalf("Fence of a closed name: %+v %v", st, err)
		}
		loaded := leadunit.State{Unit: holder, Loaded: true, InvocationID: inv, ControlGroup: cgroup, ControlGroupID: "1:2:0"}
		for sig, word := range map[syscall.Signal]string{syscall.SIGTERM: "SIGTERM", syscall.SIGKILL: "SIGKILL"} {
			if err := l.Signal(ctx, loaded, sig); err != nil {
				t.Fatalf("Signal %v: %v", sig, err)
			}
			r := s.last().req.(*brokerwire.SignalRequest)
			if s.last().kind != brokerwire.KindSignal || r.Signal != word || r.InvocationID != inv || r.ControlGroup != cgroup || r.ControlGroupID != "1:2:0" || r.Name != holder {
				t.Errorf("signal request %+v", r)
			}
		}
		if empty, err := l.Empty(ctx, loaded); err != nil || !empty || s.last().kind != brokerwire.KindEmpty {
			t.Fatalf("Empty: %v %v", empty, err)
		}
		if err := l.Retire(ctx); err != nil || s.last().kind != brokerwire.KindRetire {
			t.Fatalf("Retire: %v", err)
		}
		got, err := c.Consumed(ctx, holder)
		if err != nil || got != (client.Consumed{Consumed: true, Sent: true, Closed: brokerwire.StageGone}) {
			t.Fatalf("Consumed: %+v %v", got, err)
		}
		if r := s.last().req.(*brokerwire.ConsumedRequest); r.Name != holder {
			t.Errorf("consumed request %+v", r)
		}
		// Every request has its own sequence number, from 1.
		seen := map[uint64]bool{}
		for _, g := range s.got {
			if seen[g.req.RequestSeq()] || g.req.RequestSeq() == 0 {
				t.Errorf("seq %d repeats or is 0", g.req.RequestSeq())
			}
			seen[g.req.RequestSeq()] = true
		}
	})

	t.Run("SecretOnlyOnStartHolder", func(t *testing.T) {
		const (
			answer int32 = iota
			refuseStart
			dropStart
		)
		var mode atomic.Int32
		s := newScript(t, func(kind byte, req brokerwire.Request) (*brokerwire.OK, *brokerwire.Refused, bool) {
			switch kind {
			case brokerwire.KindStartHolder:
				switch mode.Load() {
				case refuseStart:
					return nil, &brokerwire.Refused{Code: brokerwire.CodeNameUsed, Detail: "d"}, false
				case dropStart:
					return nil, nil, true
				}
				return &brokerwire.OK{State: stateBody(holder, true)}, nil, false
			case brokerwire.KindStartWorkload:
				return &brokerwire.OK{State: stateBody(workload, true)}, nil, false
			case brokerwire.KindInspect, brokerwire.KindObserve:
				return &brokerwire.OK{State: stateBody(req.(*brokerwire.NameRequest).Name, true)}, nil, false
			case brokerwire.KindFence:
				return &brokerwire.OK{State: stateBody(req.(*brokerwire.NameRequest).Name, false)}, nil, false
			case brokerwire.KindEmpty:
				yes := true
				return &brokerwire.OK{Empty: &yes}, nil, false
			case brokerwire.KindConsumed:
				return &brokerwire.OK{Consumed: &brokerwire.ConsumedBody{Consumed: true, Sent: true}}, nil, false
			}
			return &brokerwire.OK{}, nil, false
		})
		c := s.client()
		var errs []error
		note := func(err error) error {
			if err != nil {
				errs = append(errs, err)
			}
			return err
		}
		l, err := c.LaunchWithSecret([]byte(line), testSecret(), testDefinition())
		if err != nil {
			t.Fatal(err)
		}
		hstate, err := l.Start(ctx, leadunit.Spec{Unit: holder})
		if err != nil {
			t.Fatalf("holder start: %v", err)
		}
		if _, err := l.Start(ctx, leadunit.Spec{Unit: workload}); err != nil {
			t.Fatalf("workload start: %v", err)
		}
		for _, op := range []func() error{
			func() error { _, err := l.Inspect(ctx, holder); return err },
			func() error { _, err := l.Observe(ctx, workload); return err },
			func() error { _, err := l.Fence(ctx, holder); return err },
			func() error { return l.Signal(ctx, hstate, syscall.SIGTERM) },
			func() error { _, err := l.Empty(ctx, hstate); return err },
			func() error { return l.Retire(ctx) },
			func() error { _, err := c.Consumed(ctx, holder); return err },
		} {
			if err := op(); err != nil {
				t.Fatalf("an operation: %v", err)
			}
		}
		digits := hex.EncodeToString(bytes.Repeat([]byte{0x5a}, 32))
		holderStarts := 0
		for _, g := range s.got {
			has := bytes.Contains(g.body, []byte(digits))
			if g.kind == brokerwire.KindStartHolder {
				holderStarts++
				if !has {
					t.Errorf("the holder start's body %s does not hold the secret", g.body)
				}
				continue
			}
			for _, f := range secretForms() {
				if bytes.Contains(g.body, []byte(f)) {
					t.Errorf("the body of kind %d holds the secret", g.kind)
				}
			}
		}
		if holderStarts != 1 || len(s.got) != 9 {
			t.Errorf("%d holder starts of %d requests", holderStarts, len(s.got))
		}

		// The secret goes once: a second holder start on the handle, after an
		// answer, a refusal or a dropped connection, dials nothing.
		again := func(what string, l *client.Launch) {
			t.Helper()
			dials := s.dials.Load()
			_, err := l.Start(ctx, leadunit.Spec{Unit: holder})
			note(err)
			if !errors.Is(err, client.ErrNoHolderSecret) {
				t.Errorf("%s: a second holder start: %v", what, err)
			}
			if s.dials.Load() != dials {
				t.Errorf("%s: a second holder start dialled", what)
			}
		}
		again("after an answer", l)
		for what, m := range map[string]int32{"after a refusal": refuseStart, "after a dropped connection": dropStart} {
			mode.Store(m)
			l, err := c.LaunchWithSecret([]byte(line), testSecret(), testDefinition())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := l.Start(ctx, leadunit.Spec{Unit: holder}); note(err) == nil {
				t.Fatalf("%s: the start was answered", what)
			}
			again(what, l)
		}
		mode.Store(answer)
		// A handle without a secret starts no holder, and still the workload.
		plain, err := c.Launch([]byte(line))
		if err != nil {
			t.Fatal(err)
		}
		again("a handle without a secret", plain)
		if _, err := plain.Start(ctx, leadunit.Spec{Unit: workload}); err != nil {
			t.Errorf("a handle without a secret: the workload start: %v", err)
		}
		// An all-zero secret is refused.
		if _, err := c.LaunchWithSecret([]byte(line), brokerwire.HolderSecret{}, testDefinition()); note(err) == nil {
			t.Error("an all-zero secret was taken")
		}
		// A handle that holds the secret never prints it.
		held, err := c.LaunchWithSecret([]byte(line), testSecret(), testDefinition())
		if err != nil {
			t.Fatal(err)
		}
		for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
			out := fmt.Sprintf(verb, held)
			if !strings.Contains(out, holder) || !strings.Contains(out, workload) {
				t.Errorf("%s of a handle: %q does not name its units", verb, out)
			}
			for _, f := range secretForms() {
				if strings.Contains(out, f) {
					t.Errorf("%s of a handle holds the secret: %q", verb, out)
				}
			}
		}
		for _, err := range errs {
			for _, f := range secretForms() {
				if strings.Contains(err.Error(), f) {
					t.Errorf("an error holds the secret: %q", err.Error())
				}
			}
		}
	})

	t.Run("OnlyLaunchNames", func(t *testing.T) {
		s := newScript(t, func(byte, brokerwire.Request) (*brokerwire.OK, *brokerwire.Refused, bool) {
			return &brokerwire.OK{}, nil, false
		})
		l, err := s.client().Launch([]byte(line))
		if err != nil {
			t.Fatal(err)
		}
		other := "ataniq-m2-" + strings.Repeat("0", 32) + "-holder.service"
		mine := leadunit.State{Unit: holder, Loaded: true, InvocationID: inv, ControlGroup: cgroup, ControlGroupID: "1:2:0"}
		theirs := mine
		theirs.Unit = other
		check := func(what string, err error, want error) {
			t.Helper()
			if !errors.Is(err, want) {
				t.Errorf("%s: %v, want %v", what, err, want)
			}
		}
		_, err = l.Start(ctx, leadunit.Spec{Unit: other})
		check("Start", err, leadunit.ErrUnbound)
		_, err = l.Start(ctx, leadunit.Spec{Unit: "ataniq-lead-p.service"})
		check("Start of a legacy name", err, leadunit.ErrUnbound)
		_, err = l.Inspect(ctx, other)
		check("Inspect", err, leadunit.ErrUnbound)
		_, err = l.Observe(ctx, other)
		check("Observe", err, leadunit.ErrUnbound)
		_, err = l.Fence(ctx, other)
		check("Fence", err, leadunit.ErrUnbound)
		check("Signal of another unit's state", l.Signal(ctx, theirs, syscall.SIGTERM), leadunit.ErrUnbound)
		_, err = l.Empty(ctx, theirs)
		check("Empty of another unit's state", err, leadunit.ErrUnbound)
		check("Signal SIGHUP", l.Signal(ctx, mine, syscall.SIGHUP), client.ErrUnsupportedSignal)
		check("Signal 0", l.Signal(ctx, mine, 0), client.ErrUnsupportedSignal)
		noInv := mine
		noInv.InvocationID = ""
		check("Signal with no invocation", l.Signal(ctx, noInv, syscall.SIGTERM), leadunit.ErrInvocationChanged)
		noID := mine
		noID.ControlGroupID = ""
		check("Signal with no control group identity", l.Signal(ctx, noID, syscall.SIGTERM), leadunit.ErrNoControlGroupID)
		_, err = l.Empty(ctx, noInv)
		check("Empty with no invocation", err, client.ErrNoInvocation)
		_, err = l.Empty(ctx, noID)
		check("Empty with no control group identity", err, leadunit.ErrNoControlGroupID)
		if n := s.dials.Load(); n != 0 {
			t.Errorf("%d connections were dialled for requests the client refuses", n)
		}
		// A line that is not a launch record binds nothing.
		if _, err := s.client().Launch([]byte(`{"role":"p/lead"}` + "\n")); err == nil {
			t.Error("a line that is not a record was bound")
		}
		if _, err := s.client().Launch([]byte(line + "\n")); err == nil {
			t.Error("a line with two LFs was bound")
		}
	})

	t.Run("ServerNotRootRefused", func(t *testing.T) {
		s := newScript(t, func(byte, brokerwire.Request) (*brokerwire.OK, *brokerwire.Refused, bool) {
			return &brokerwire.OK{}, nil, false
		})
		s.peer.UID = 1000
		var wrote atomic.Int64
		c, err := client.New(client.Config{
			Dial: func(ctx context.Context) (net.Conn, error) {
				conn, err := s.dial(ctx)
				return &countWrites{Conn: conn, n: &wrote}, err
			},
			Peers: &peercred.Fake{Cred: s.peer},
		})
		if err != nil {
			t.Fatal(err)
		}
		l, err := c.LaunchWithSecret([]byte(line), testSecret(), testDefinition())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := l.Inspect(ctx, holder); !errors.Is(err, leadunit.ErrUnavailable) {
			t.Errorf("Inspect: %v", err)
		}
		if _, err := l.Start(ctx, leadunit.Spec{Unit: holder}); !errors.Is(err, leadunit.ErrUnavailable) || errors.Is(err, leadunit.ErrReplyLost) {
			t.Errorf("Start: %v (nothing was sent: not a lost reply)", err)
		}
		if _, err := c.Consumed(ctx, holder); !errors.Is(err, leadunit.ErrUnavailable) {
			t.Errorf("Consumed: %v", err)
		}
		if wrote.Load() != 0 {
			t.Errorf("%d bytes were written to a server that is not root", wrote.Load())
		}
		if len(s.got) != 0 {
			t.Error("the server received a request")
		}
		// A peer that cannot be read is refused too.
		c2, _ := client.New(client.Config{Dial: s.dial, Peers: &peercred.Fake{Err: peercred.ErrNotUnix}})
		l2, _ := c2.Launch([]byte(line))
		if _, err := l2.Inspect(ctx, holder); !errors.Is(err, leadunit.ErrUnavailable) {
			t.Errorf("unreadable peer: %v", err)
		}
	})

	t.Run("RefusalsMapToErrors", func(t *testing.T) {
		var reply func() (*brokerwire.OK, *brokerwire.Refused, bool)
		s := newScript(t, func(byte, brokerwire.Request) (*brokerwire.OK, *brokerwire.Refused, bool) { return reply() })
		c := s.client()
		l, err := c.Launch([]byte(line))
		if err != nil {
			t.Fatal(err)
		}
		// Each holder start sends the secret once: it takes a fresh handle.
		fresh := func() *client.Launch {
			t.Helper()
			l, err := c.LaunchWithSecret([]byte(line), testSecret(), testDefinition())
			if err != nil {
				t.Fatal(err)
			}
			return l
		}
		loaded := leadunit.State{Unit: holder, Loaded: true, InvocationID: inv, ControlGroup: cgroup, ControlGroupID: "1:2:0"}
		refuse := func(code string) func() (*brokerwire.OK, *brokerwire.Refused, bool) {
			return func() (*brokerwire.OK, *brokerwire.Refused, bool) {
				return nil, &brokerwire.Refused{Code: code, Detail: "d"}, false
			}
		}
		asRefusal := func(what, code string, err error) {
			t.Helper()
			var r *client.Refusal
			if !errors.As(err, &r) || r.Code != code || r.Detail != "d" {
				t.Errorf("%s: %v is not the refusal %s", what, err, code)
			}
		}

		reply = refuse(brokerwire.CodeStartLost)
		_, err = fresh().Start(ctx, leadunit.Spec{Unit: holder})
		asRefusal("start-lost", brokerwire.CodeStartLost, err)
		if !errors.Is(err, leadunit.ErrReplyLost) {
			t.Errorf("start-lost: %v", err)
		}
		// A dropped connection after the request was written.
		reply = func() (*brokerwire.OK, *brokerwire.Refused, bool) { return nil, nil, true }
		if _, err = fresh().Start(ctx, leadunit.Spec{Unit: holder}); !errors.Is(err, leadunit.ErrReplyLost) || errors.Is(err, leadunit.ErrUnavailable) {
			t.Errorf("a dropped connection during a start: %v", err)
		}
		if _, err = l.Inspect(ctx, holder); !errors.Is(err, leadunit.ErrUnavailable) || errors.Is(err, leadunit.ErrReplyLost) {
			t.Errorf("a dropped connection during an inspect: %v", err)
		}
		if err = l.Signal(ctx, loaded, syscall.SIGTERM); !errors.Is(err, leadunit.ErrUnavailable) {
			t.Errorf("a dropped connection during a signal: %v", err)
		}
		for code, want := range map[string]error{
			brokerwire.CodeNotLoaded:         leadunit.ErrNotLoaded,
			brokerwire.CodeInvocationChanged: leadunit.ErrInvocationChanged,
			brokerwire.CodeUnbound:           leadunit.ErrUnbound,
			brokerwire.CodeUnavailable:       leadunit.ErrUnavailable,
			brokerwire.CodePartialSignal:     leadunit.ErrPartialSignal,
		} {
			reply = refuse(code)
			err := l.Signal(ctx, loaded, syscall.SIGTERM)
			asRefusal("signal "+code, code, err)
			if !errors.Is(err, want) {
				t.Errorf("%s: %v does not wrap %v", code, err, want)
			}
			_, err = l.Inspect(ctx, holder)
			asRefusal("inspect "+code, code, err)
			if !errors.Is(err, want) {
				t.Errorf("%s: %v", code, err)
			}
		}
		// A refusal with no leadunit error is only a Refusal.
		reply = refuse(brokerwire.CodeNameUsed)
		_, err = fresh().Start(ctx, leadunit.Spec{Unit: holder})
		asRefusal("name-used", brokerwire.CodeNameUsed, err)
		if errors.Is(err, leadunit.ErrReplyLost) || errors.Is(err, leadunit.ErrUnavailable) {
			t.Errorf("name-used: %v", err)
		}
		// An answer that has no state of the unit is no answer.
		reply = func() (*brokerwire.OK, *brokerwire.Refused, bool) { return &brokerwire.OK{}, nil, false }
		if _, err := l.Inspect(ctx, holder); !errors.Is(err, leadunit.ErrUnavailable) {
			t.Errorf("an empty answer to inspect: %v", err)
		}
		reply = func() (*brokerwire.OK, *brokerwire.Refused, bool) {
			return &brokerwire.OK{State: stateBody(workload, true)}, nil, false
		}
		if _, err := l.Inspect(ctx, holder); !errors.Is(err, leadunit.ErrUnavailable) {
			t.Errorf("the state of another unit: %v", err)
		}
		// After a start was sent, an answer with no state of the unit is a lost
		// reply: it does not say that nothing started.
		reply = func() (*brokerwire.OK, *brokerwire.Refused, bool) { return &brokerwire.OK{}, nil, false }
		if _, err := fresh().Start(ctx, leadunit.Spec{Unit: holder}); !errors.Is(err, leadunit.ErrReplyLost) || errors.Is(err, leadunit.ErrUnavailable) {
			t.Errorf("an empty answer to start: %v", err)
		}
		reply = func() (*brokerwire.OK, *brokerwire.Refused, bool) {
			return &brokerwire.OK{State: stateBody(workload, true)}, nil, false
		}
		if _, err := fresh().Start(ctx, leadunit.Spec{Unit: holder}); !errors.Is(err, leadunit.ErrReplyLost) || errors.Is(err, leadunit.ErrUnavailable) {
			t.Errorf("the state of another unit to start: %v", err)
		}
		// A context that ends is the context's error.
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := l.Inspect(cctx, holder); !errors.Is(err, context.Canceled) {
			t.Errorf("a done context: %v", err)
		}
	})
}

type countWrites struct {
	net.Conn
	n *atomic.Int64
}

func (c *countWrites) Write(p []byte) (int, error) {
	c.n.Add(int64(len(p)))
	return c.Conn.Write(p)
}
