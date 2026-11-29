package checkpointtest

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	cp "ataniq/internal/checkpoint"
)

// The suites below qualify yield, lapse-reclaim, the advance hold and the
// compatibility of an older home. A witness adapter supplies a clock, a notice
// switch and the owner's slot capability through the Harness hooks.

type fakeClock struct{ now time.Time }

func (c *fakeClock) Now() time.Time          { return c.now }
func (c *fakeClock) Advance(d time.Duration) { c.now = c.now.Add(d) }

const logID = "launch-log"

func ptr[T any](v T) *T { return &v }

func launch(sequence uint64) cp.LaunchHead {
	return cp.LaunchHead{LogID: logID, Sequence: sequence, ChainHash: digest(fmt.Sprint("chain ", sequence))}
}

// sessions is a fixture with a controlled clock.
type sessions struct {
	fixture
	clock  *fakeClock
	notice bool
	t      *testing.T
}

func startSessions(t *testing.T, factory Factory) *sessions {
	t.Helper()
	f := start(t, factory)
	if f.SetClock == nil || f.SetNoticeReady == nil || f.Slots == nil {
		t.Fatal("the adapter offers no clock, notice switch or slot administration")
	}
	s := &sessions{fixture: f, clock: &fakeClock{time.Unix(1_800_000_000, 0)}, t: t}
	s.SetClock(s.clock.Now)
	return s
}

// restart models a witness restart: storage persists, the leases do not.
func (s *sessions) restart() {
	s.t.Helper()
	s.Harness = s.Restart()
	s.SetClock(s.clock.Now)
	s.SetNoticeReady(s.notice)
}
func (s *sessions) setNotice(ready bool) { s.notice = ready; s.SetNoticeReady(ready) }

func sc(t *testing.T, h home) cp.SessionClient {
	t.Helper()
	c, ok := h.c.(cp.SessionClient)
	if !ok {
		t.Fatalf("%T is not a session client", h.c)
	}
	return c
}

// claim makes the new claim form: the boot the home runs on and its launch head.
func (s *sessions) claim(h home, st cp.State, label, boot string, head cp.LaunchHead) cp.State {
	s.t.Helper()
	r, err := sc(s.t, h).Claim(s.ctx, cp.Claim{Mutation: mutation(st, label), NewSessionPublicKey: pub(h.session), BootID: boot, Launch: &head})
	check(s.t, err)
	a, err := cp.VerifyReceipt(s.pin, r)
	check(s.t, err)
	if a.LeaseSeconds != uint64(cp.SessionLease/time.Second) || a.State.Fence != st.Fence+1 || a.State.Head != st.Head {
		s.t.Fatalf("new claim form: %+v", a)
	}
	return a.State
}

type reclaimOpts struct {
	counter       uint64
	boot, class   string
	head          cp.LaunchHead
	stage         string
	expectedState *cp.State
}

func (s *sessions) reclaimBody(st cp.State, h home, label string, o reclaimOpts) cp.Reclaim {
	if o.stage == "" {
		o.stage = cp.StageNone
	}
	return cp.Reclaim{
		Mutation: mutation(st, label), NewSessionPublicKey: pub(h.session), Counter: o.counter, BootID: o.boot, Class: o.class,
		Process: cp.Process{InvocationID: "invocation-" + strings.ReplaceAll(label, " ", "-"), PID: 4242, Start: 1_799_999_000},
		Local:   cp.Local{RootDigest: digest("root"), Stage: o.stage, Launch: o.head},
	}
}

// reclaim submits the statement of a restarted process holding h's session key.
func (s *sessions) reclaim(h home, st cp.State, label string, o reclaimOpts) (cp.Receipt, error) {
	s.t.Helper()
	return sc(s.t, h).Reclaim(s.ctx, s.reclaimBody(st, h, label, o))
}

// reclaimOK reclaims and returns the verified result.
func (s *sessions) reclaimOK(h home, st cp.State, label string, o reclaimOpts) (cp.Acknowledgement, cp.Receipt) {
	s.t.Helper()
	r, err := s.reclaim(h, st, label, o)
	check(s.t, err)
	a, err := cp.VerifyReceipt(s.pin, r)
	check(s.t, err)
	if a.Operation != "reclaim" || a.LeaseSeconds == 0 || a.State.Fence != st.Fence+1 || a.State.Revision != st.Revision+1 ||
		a.State.Head != st.Head || a.State.SessionKeyID == st.SessionKeyID || a.PredecessorDigest != st.LastReceiptDigest {
		s.t.Fatalf("reclaim result: %+v from %+v", a, st)
	}
	return a, r
}

// control builds the owner's control mutation from the control position a
// slot-status read reports now.
func (s *sessions) control(h home, label string) cp.ControlMutation {
	s.t.Helper()
	return cp.ControlMutation{ID: id(label), Expected: s.status(h, label+" read").Position(h.slot)}
}

func (s *sessions) policy(h home, label string, on bool) cp.ControlAcknowledgement {
	s.t.Helper()
	q := cp.PolicySet{ControlMutation: s.control(h, label), AutoReclaim: on}
	r, err := s.Slots.SetPolicy(s.ctx, q)
	check(s.t, err)
	return s.ownerControl(h, q, r, "policy-set")
}

// ackOf builds the acknowledgement of what one challenged slot status shows: its
// control position and the reclaims it reports.
func (s *sessions) ackOf(h home, label string) cp.ReclaimAck {
	s.t.Helper()
	info := s.status(h, label+" read")
	return cp.ReclaimAck{ControlMutation: cp.ControlMutation{ID: id(label), Expected: info.Position(h.slot)}, Seen: info.Seen()}
}

func (s *sessions) ack(h home, label string) cp.ControlAcknowledgement {
	s.t.Helper()
	q := s.ackOf(h, label)
	r, err := s.Slots.AckReclaim(s.ctx, q)
	check(s.t, err)
	return s.ownerControl(h, q, r, "reclaim-ack")
}

// ownerControl checks an owner receipt against its saved intent and that the
// operation moved the control chain by one.
func (s *sessions) ownerControl(h home, q cp.Intent, r cp.Receipt, op string) cp.ControlAcknowledgement {
	s.t.Helper()
	m, ok := cp.ControlOf(q)
	if !ok {
		s.t.Fatalf("%T is not a control operation", q)
	}
	wid, err := cp.KeyID(s.pin)
	check(s.t, err)
	body, err := q.Body(wid)
	check(s.t, err)
	check(s.t, cp.MatchReceipt(s.pin, s.current(h, "before "+op).Epoch, op, body, r))
	a, err := cp.VerifyControlReceipt(s.pin, r)
	check(s.t, err)
	if a.Position.Revision != m.Expected.Revision+1 || a.PredecessorDigest != m.Expected.LastReceiptDigest || a.Position.LastReceiptDigest != cp.ReceiptDigest(r) {
		s.t.Fatalf("%s did not extend the control chain: %+v from %+v", op, a, m.Expected)
	}
	if info := s.status(h, "after "+op); info.Position(h.slot) != a.Position {
		s.t.Fatalf("slot status reports %+v after %+v", info.Position(h.slot), a.Position)
	}
	return a
}

// current is the owner's view of the slot.
func (s *sessions) current(h home, label string) cp.State {
	s.t.Helper()
	q := cp.ReadRequest{Slot: h.slot, Challenge: id(label)}
	v, err := s.Admin.Read(s.ctx, q)
	check(s.t, err)
	check(s.t, cp.VerifyView(s.pin, q, v))
	return v.Current
}

func (s *sessions) status(h home, label string) cp.SlotInfo {
	s.t.Helper()
	q := cp.ReadRequest{Slot: h.slot, Challenge: id(label)}
	v, err := s.Slots.SlotStatus(s.ctx, q)
	check(s.t, err)
	info, err := cp.VerifySlotView(s.pin, cp.OpSlotStatus, q, v)
	check(s.t, err)
	if v.Current != s.current(h, label+" state") {
		s.t.Fatal("slot status and owner read disagree")
	}
	return info
}

func (s *sessions) sessionRead(h home, label string) cp.SlotInfo {
	s.t.Helper()
	q := cp.ReadRequest{Slot: h.slot, Challenge: id(label)}
	v, err := sc(s.t, h).SessionRead(s.ctx, q)
	check(s.t, err)
	info, err := cp.VerifySlotView(s.pin, cp.OpSessionRead, q, v)
	check(s.t, err)
	key, err := cp.KeyID(pub(h.session))
	check(s.t, err)
	if info.Session != key || info.Lease != cp.SessionLease {
		s.t.Fatalf("session read: %+v", info)
	}
	return info
}

// ready is an enrolled slot claimed by the first process, with the policy on
// when asked. It returns the home and the state after the claim.
func (s *sessions) ready(policy bool) (home, cp.State) {
	s.t.Helper()
	h := s.home(s.t, "west", "s", "one", true)
	st := s.claim(h, s.enroll(s.t, h), "claim", "boot-A", launch(5))
	if policy {
		s.setNotice(true)
		s.policy(h, "policy on", true)
	}
	return h, st
}

// next is the same home restarted: a new process with a new session key.
func (s *sessions) next(h home, label string) home {
	s.t.Helper()
	return s.reconnect(s.t, h, key("session "+label))
}

func (s *sessions) lapse() { s.clock.Advance(cp.SessionLease) }

func advanceFrom(s cp.State, label string) cp.Advance { return advance(s, label) }

func wantRetry(t *testing.T, err error, after time.Duration) {
	t.Helper()
	wantReason(t, err, cp.ErrRefused, cp.LeaseLive)
	var r *cp.Reason
	if errors.As(err, &r) && r.RetryAfter != after {
		t.Fatalf("retry after %v, want %v", r.RetryAfter, after)
	}
}

// RunReclaim qualifies automatic reclaim of a lapsed session.
func RunReclaim(t *testing.T, factory Factory) {
	t.Run("PolicyOff", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(false)
		s.lapse()
		second := s.next(h, "second")
		_, err := s.reclaim(second, st, "off", reclaimOpts{counter: 1, boot: "boot-A", class: cp.ClassRestart, head: launch(5)})
		wantReason(t, err, cp.ErrRefused, cp.PolicyOff)
		if s.current(h, "unchanged") != st || s.status(h, "off").AutoReclaim {
			t.Fatal("a refused reclaim changed the slot")
		}
	})
	t.Run("PolicyOnRefusedWithoutNotice", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(false)
		_, err := s.Slots.SetPolicy(s.ctx, cp.PolicySet{ControlMutation: s.control(h, "on"), AutoReclaim: true})
		wantReason(t, err, cp.ErrRefused, cp.NoticeNotReady)
		if s.current(h, "unchanged") != st || s.status(h, "refused").AutoReclaim {
			t.Fatal("a refused policy changed the slot")
		}
		s.setNotice(true)
		q := cp.PolicySet{ControlMutation: s.control(h, "on"), AutoReclaim: true}
		r0, err := s.Slots.SetPolicy(s.ctx, q)
		check(t, err)
		s.ownerControl(h, q, r0, "policy-set")
		info := s.status(h, "on")
		if !info.AutoReclaim || !info.NoticeReady || info.Cap != cp.ReclaimCap {
			t.Fatalf("status after policy on: %+v", info)
		}
		// An exact retry of the committed policy returns the original receipt.
		r1, err := s.Slots.SetPolicy(s.ctx, q)
		check(t, err)
		if cp.ReceiptDigest(r1) != cp.ReceiptDigest(r0) {
			t.Fatal("retry returned another receipt")
		}
		// Turning it off never needs the notice.
		s.setNotice(false)
		s.policy(h, "off", false)
		if s.status(h, "off").AutoReclaim {
			t.Fatal("policy off did not stick")
		}
	})
	t.Run("NoticeLostRefusesReclaim", func(t *testing.T) {
		// The owner learns of a reclaim from the pushed notice, which describes
		// the witness's run and not its journal: a policy that is on does not
		// let a reclaim through while the notice path is not ready.
		s := startSessions(t, factory)
		h, st := s.ready(true)
		o := reclaimOpts{counter: 1, boot: "boot-A", class: cp.ClassRestart, head: launch(5)}
		s.setNotice(false)
		s.lapse()
		second := s.next(h, "second")
		_, err := s.reclaim(second, st, "no notice", o)
		wantReason(t, err, cp.ErrRefused, cp.NoticeNotReady)
		if s.current(h, "unchanged") != st || !s.status(h, "policy kept").AutoReclaim {
			t.Fatal("a refused reclaim changed the slot or the policy")
		}
		// A witness that restarts with the path broken still opens and replays
		// the policy that was on, and still refuses.
		s.restart()
		s.lapse()
		second = s.next(h, "after restart")
		if info := s.status(h, "after restart"); !info.AutoReclaim || info.NoticeReady {
			t.Fatalf("status after restart: %+v", info)
		}
		_, err = s.reclaim(second, st, "no notice after restart", o)
		wantReason(t, err, cp.ErrRefused, cp.NoticeNotReady)
		// Policy off is reported as the reason when it is the one that applies.
		s.policy(h, "off", false)
		_, err = s.reclaim(second, st, "reclaim while off", o)
		wantReason(t, err, cp.ErrRefused, cp.PolicyOff)
		s.setNotice(true)
		s.policy(h, "on again", true)
		s.reclaimOK(second, st, "notice back", o)
	})
	t.Run("IdentifierGrammar", func(t *testing.T) {
		// The home chooses these identifiers and the owner reads them on a
		// terminal: printable ASCII without a space, 1 to 128 bytes.
		s := startSessions(t, factory)
		bad := []string{"has space", "line\nfeed", "esc\x1b[2K", "tab\t", "carriage\r", "caf\u00e9", "del\x7f", "", strings.Repeat("x", 129)}
		h := s.home(t, "west", "s", "one", true)
		st := s.enroll(t, h)
		for _, id := range bad {
			head := cp.LaunchHead{LogID: id, Sequence: 1, ChainHash: digest("chain")}
			_, err := sc(t, h).Claim(s.ctx, cp.Claim{Mutation: mutation(st, "bad claim"), NewSessionPublicKey: pub(h.session), BootID: "boot-A", Launch: &head})
			wantReason(t, err, cp.ErrRefused, cp.InvalidRequest)
			_, err = sc(t, h).Claim(s.ctx, cp.Claim{Mutation: mutation(st, "bad claim"), NewSessionPublicKey: pub(h.session), BootID: id, Launch: &cp.LaunchHead{LogID: logID, Sequence: 1, ChainHash: digest("chain")}})
			wantReason(t, err, cp.ErrRefused, cp.InvalidRequest)
		}
		if s.current(h, "after refused claims") != st {
			t.Fatal("a refused claim changed the slot")
		}
		if s.RawSubmit == nil {
			t.Fatal("Harness.RawSubmit is missing; the witness's own refusal cannot be tested")
		}
		wid, err := cp.KeyID(s.pin)
		check(t, err)
		sign := func(namespace string, signer ed25519.PrivateKey, body []byte) []byte {
			sig, err := cp.Sign(namespace, signer, body)
			check(t, err)
			return sig
		}
		raw := func(h home, session ed25519.PrivateKey, op string, body []byte) (cp.Receipt, error) {
			return s.RawSubmit(s.ctx, h.slot, pub(h.private), op, body, sign(cp.HomeNamespace, h.private, body), sign(cp.SessionNamespace, session, body))
		}
		// The witness refuses an identifier that a hand-made body smuggles in
		// under valid signatures, wherever the home may put one.
		tamper := func(body []byte, from, to string) []byte {
			t.Helper()
			out := bytes.ReplaceAll(body, []byte(`"`+from+`"`), []byte(`"`+to+`"`))
			if bytes.Equal(out, body) {
				t.Fatalf("%q is not in %s", from, body)
			}
			return out
		}
		// Each is a JSON string literal; the first is an LF, an ESC and a space.
		literals := []string{`x seen_count=0\nauto_reclaim=off \u001b[2K`, `a b`, `\u00e9`, `\u007f`}
		claim := cp.Claim{Mutation: mutation(st, "raw claim"), NewSessionPublicKey: pub(h.session), BootID: "boot-A", Launch: ptr(launch(5))}
		body, err := claim.Body(wid)
		check(t, err)
		for _, lit := range literals {
			for _, from := range []string{logID, "boot-A"} {
				_, err := raw(h, h.session, "claim", tamper(body, from, lit))
				wantReason(t, err, cp.ErrRefused, cp.InvalidRequest)
			}
		}
		if s.current(h, "after refused raw claims") != st {
			t.Fatal("a refused raw claim changed the slot")
		}
		r, err := raw(h, h.session, "claim", body)
		check(t, err) // the same body, untampered, is accepted
		a, err := cp.VerifyReceipt(s.pin, r)
		check(t, err)
		st = a.State

		yield := cp.Yield{Mutation: mutation(st, "raw yield"), Launch: launch(6)}
		body, err = yield.Body(wid)
		check(t, err)
		for _, lit := range literals {
			_, err := raw(h, h.session, "yield", tamper(body, logID, lit))
			wantReason(t, err, cp.ErrRefused, cp.InvalidRequest)
		}
		if s.current(h, "after refused raw yields") != st {
			t.Fatal("a refused raw yield changed the slot")
		}

		s.setNotice(true)
		s.policy(h, "policy on", true)
		s.lapse()
		second := s.next(h, "second")
		o := reclaimOpts{counter: 1, boot: "boot-A", class: cp.ClassRestart, head: launch(6)}
		body, err = s.reclaimBody(st, second, "raw", o).Body(wid)
		check(t, err)
		for _, lit := range literals {
			for _, from := range []string{logID, "boot-A", "invocation-raw"} {
				_, err := raw(second, second.session, "reclaim", tamper(body, from, lit))
				wantReason(t, err, cp.ErrRefused, cp.InvalidRequest)
			}
		}
		for _, id := range bad {
			for _, c := range []reclaimOpts{{counter: 1, boot: id, class: cp.ClassRestart, head: launch(6)},
				{counter: 1, boot: "boot-A", class: cp.ClassRestart, head: cp.LaunchHead{LogID: id, Sequence: 6, ChainHash: digest("chain")}}} {
				_, err := s.reclaim(second, st, "bad reclaim", c)
				wantReason(t, err, cp.ErrRefused, cp.InvalidRequest)
			}
		}
		if s.current(h, "after refused reclaims") != st {
			t.Fatal("a refused reclaim changed the slot")
		}
		r, err = raw(second, second.session, "reclaim", body)
		check(t, err) // the same body, untampered, is accepted
		if a, err := cp.VerifyReceipt(s.pin, r); err != nil || a.Operation != "reclaim" {
			t.Fatalf("reclaim result: %+v, %v", a, err)
		}
	})
	t.Run("LeaseLive", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(true)
		second := s.next(h, "second")
		s.clock.Advance(cp.SessionLease - time.Second)
		_, err := s.reclaim(second, st, "early", reclaimOpts{counter: 1, boot: "boot-A", class: cp.ClassRestart, head: launch(5)})
		wantRetry(t, err, time.Second)
		if s.current(h, "unchanged") != st {
			t.Fatal("a live lease let a reclaim change the slot")
		}
		// An honest home that comes back renews instead.
		if info := s.sessionRead(h, "renew"); !info.Renewed || info.Remaining != cp.SessionLease {
			t.Fatalf("session read: %+v", info)
		}
		s.clock.Advance(cp.SessionLease - time.Second)
		_, err = s.reclaim(second, st, "still early", reclaimOpts{counter: 1, boot: "boot-A", class: cp.ClassRestart, head: launch(5)})
		wantRetry(t, err, time.Second)
		s.clock.Advance(time.Second)
		s.reclaimOK(second, st, "on time", reclaimOpts{counter: 1, boot: "boot-A", class: cp.ClassRestart, head: launch(5)})
	})
	t.Run("Lapsed", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(true)
		s.lapse()
		second := s.next(h, "second")
		a, r := s.reclaimOK(second, st, "reclaim", reclaimOpts{counter: 1, boot: "boot-A", class: cp.ClassRestart, head: launch(6)})
		wid, err := cp.KeyID(s.pin)
		check(t, err)
		body, err := s.reclaimBody(st, second, "reclaim", reclaimOpts{counter: 1, boot: "boot-A", class: cp.ClassRestart, head: launch(6)}).Body(wid)
		check(t, err)
		check(t, cp.MatchReceipt(s.pin, st.Epoch, "reclaim", body, r))
		key, err := cp.KeyID(pub(second.session))
		check(t, err)
		if a.State.SessionKeyID != key {
			t.Fatal("reclaim did not install the new session")
		}
		// The old process is fenced.
		_, err = h.c.Advance(s.ctx, advanceFrom(a.State, "old process"))
		want(t, err, cp.ErrRefused)
		info := s.sessionRead(second, "after")
		if !info.Renewed || !info.Hold || info.Reclaims != 1 || info.SinceAck != 1 || info.LastClass != cp.ClassRestart ||
			info.BootID != "boot-A" || info.LastDigest != cp.ReceiptDigest(r) || info.LastLaunch == nil || info.LastLaunch.Sequence != 6 {
			t.Fatalf("status after reclaim: %+v", info)
		}
		// A session-signed read with a key that is not current renews nothing.
		if old := s.sessionRead(h, "old key"); old.Renewed {
			t.Fatal("the fenced session renewed the lease")
		}
		// The read an older home uses is unchanged by all of this.
		q := cp.ReadRequest{Slot: h.slot, Challenge: id("old read"), ReceiptID: id("reclaim")}
		v, err := second.c.Read(s.ctx, q)
		check(t, err)
		check(t, cp.VerifyView(s.pin, q, v))
		if v.Current != a.State || v.Prior == nil || cp.ReceiptDigest(*v.Prior) != cp.ReceiptDigest(r) {
			t.Fatal("older read lost the reclaim")
		}
	})
	t.Run("FreshClaimNotLapsed", func(t *testing.T) {
		s := startSessions(t, factory)
		// The witness has run for an hour when the session is made.
		s.clock.Advance(time.Hour)
		h, st := s.ready(true)
		second := s.next(h, "second")
		_, err := s.reclaim(second, st, "right after", reclaimOpts{counter: 1, boot: "boot-A", class: cp.ClassRestart, head: launch(5)})
		wantRetry(t, err, cp.SessionLease)
		// Each session-signed operation renews: an advance does too.
		s.clock.Advance(cp.SessionLease - time.Second)
		next := st
		if r, err := h.c.Advance(s.ctx, advanceFrom(st, "work")); err != nil {
			t.Fatal(err)
		} else if a, err := cp.VerifyReceipt(s.pin, r); err != nil {
			t.Fatal(err)
		} else {
			next = a.State
		}
		s.clock.Advance(time.Second)
		_, err = s.reclaim(second, next, "after advance", reclaimOpts{counter: 1, boot: "boot-A", class: cp.ClassRestart, head: launch(5)})
		wantRetry(t, err, cp.SessionLease-time.Second)
	})
	t.Run("CounterSkip", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(true)
		s.lapse()
		second := s.next(h, "second")
		o := reclaimOpts{boot: "boot-A", class: cp.ClassRestart, head: launch(5)}
		for _, counter := range []uint64{2, 3} {
			o.counter = counter
			_, err := s.reclaim(second, st, fmt.Sprint("skip ", counter), o)
			wantReason(t, err, cp.ErrStale, cp.PredecessorMismatch)
		}
		o.counter = 1
		a, _ := s.reclaimOK(second, st, "first", o)
		s.lapse()
		third := s.next(h, "third")
		o.counter = 1 // a replay of the count
		_, err := s.reclaim(third, a.State, "replayed count", o)
		wantReason(t, err, cp.ErrStale, cp.PredecessorMismatch)
		o.counter = 2
		s.reclaimOK(third, a.State, "second", o)
	})
	t.Run("ClassMismatch", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(true)
		s.lapse()
		second := s.next(h, "second")
		for _, wrong := range []reclaimOpts{
			{counter: 1, boot: "boot-A", class: cp.ClassReboot, head: launch(5)},  // same boot, called a reboot
			{counter: 1, boot: "boot-B", class: cp.ClassRestart, head: launch(5)}, // another boot, called a restart
		} {
			_, err := s.reclaim(second, st, "wrong class", wrong)
			wantReason(t, err, cp.ErrRefused, cp.ClassMismatch)
		}
		a, r := s.reclaimOK(second, st, "reboot", reclaimOpts{counter: 1, boot: "boot-B", class: cp.ClassReboot, head: launch(5)})
		info := s.sessionRead(second, "after reboot")
		if info.LastClass != cp.ClassReboot || info.BootID != "boot-B" || info.PrevBoot != "boot-A" || info.LastDigest != cp.ReceiptDigest(r) {
			t.Fatalf("recorded boot: %+v", info)
		}
		// The comparison now runs against boot-B.
		s.lapse()
		third := s.next(h, "third")
		_, err := s.reclaim(third, a.State, "stale boot", reclaimOpts{counter: 2, boot: "boot-A", class: cp.ClassRestart, head: launch(5)})
		wantReason(t, err, cp.ErrRefused, cp.ClassMismatch)
		s.reclaimOK(third, a.State, "same boot", reclaimOpts{counter: 2, boot: "boot-B", class: cp.ClassRestart, head: launch(5)})

		// The older claim form records no boot: any class passes and is recorded as unverified.
		old := startSessions(t, factory)
		oh := old.home(t, "west", "s", "one", true)
		ost := old.claim(oh, old.enroll(t, oh), "claim", "boot-A", launch(5))
		ost = old.ownerClaimRoundTrip(oh, ost)
		old.setNotice(true)
		old.policy(oh, "on", true)
		old.lapse()
		other := old.next(oh, "other")
		_, orr := old.reclaimOK(other, ost, "unverified", reclaimOpts{counter: 1, boot: "boot-Z", class: cp.ClassReboot, head: launch(5)})
		if got := old.sessionRead(other, "unverified"); got.LastClass != cp.ClassUnverified || got.BootID != "boot-Z" || got.LastDigest != cp.ReceiptDigest(orr) {
			t.Fatalf("older claim form: %+v", got)
		}
	})
	t.Run("Cap", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(true)
		for i := uint64(1); i <= cp.ReclaimCap; i++ {
			s.lapse()
			p := s.next(h, fmt.Sprint("process ", i))
			a, _ := s.reclaimOK(p, st, fmt.Sprint("reclaim ", i), reclaimOpts{counter: i, boot: "boot-A", class: cp.ClassRestart, head: launch(5)})
			h, st = p, a.State
		}
		s.lapse()
		p := s.next(h, "one too many")
		o := reclaimOpts{counter: cp.ReclaimCap + 1, boot: "boot-A", class: cp.ClassRestart, head: launch(5)}
		_, err := s.reclaim(p, st, "capped", o)
		wantReason(t, err, cp.ErrRefused, cp.CapReached)
		// The owner's acknowledgement restarts the cap; the count carries on.
		s.ack(h, "ack")
		if info := s.status(h, "acked"); info.Hold || info.SinceAck != 0 || info.Reclaims != cp.ReclaimCap {
			t.Fatalf("after acknowledgement: %+v", info)
		}
		s.reclaimOK(p, st, "after ack", o)
	})
	t.Run("CapSurvivesWitnessRestart", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(true)
		for i := uint64(1); i <= cp.ReclaimCap; i++ {
			s.lapse()
			p := s.next(h, fmt.Sprint("process ", i))
			a, _ := s.reclaimOK(p, st, fmt.Sprint("reclaim ", i), reclaimOpts{counter: i, boot: "boot-A", class: cp.ClassRestart, head: launch(5)})
			h, st = p, a.State
		}
		s.restart()
		s.lapse()
		h = s.reconnect(t, h, h.session)
		p := s.next(h, "after restart")
		_, err := s.reclaim(p, st, "capped", reclaimOpts{counter: cp.ReclaimCap + 1, boot: "boot-A", class: cp.ClassRestart, head: launch(5)})
		wantReason(t, err, cp.ErrRefused, cp.CapReached)
		if info := s.status(h, "after restart"); info.SinceAck != cp.ReclaimCap || info.Reclaims != cp.ReclaimCap || !info.Hold || !info.AutoReclaim {
			t.Fatalf("bookkeeping after restart: %+v", info)
		}
	})
	t.Run("NewKeyReused", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(true)
		s.lapse()
		second := s.next(h, "second")
		a, _ := s.reclaimOK(second, st, "first", reclaimOpts{counter: 1, boot: "boot-A", class: cp.ClassRestart, head: launch(5)})
		s.lapse()
		o := reclaimOpts{counter: 2, boot: "boot-A", class: cp.ClassRestart, head: launch(5)}
		// The first process's key, and the current key, were claimed already.
		for name, reused := range map[string]home{"first key": h, "current key": second} {
			_, err := s.reclaim(reused, a.State, "reuse "+name, o)
			wantReason(t, err, cp.ErrStale, cp.SessionConflict)
		}
		if s.current(h, "unchanged") != a.State {
			t.Fatal("a reused key changed the slot")
		}
		s.reclaimOK(s.next(h, "fresh"), a.State, "fresh key", o)
	})
	t.Run("HeadUnchanged", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(false)
		for _, label := range []string{"one", "two"} {
			r, err := h.c.Advance(s.ctx, advanceFrom(st, label))
			check(t, err)
			a, err := cp.VerifyReceipt(s.pin, r)
			check(t, err)
			st = a.State
		}
		s.setNotice(true)
		s.policy(h, "on", true)
		s.lapse()
		a, _ := s.reclaimOK(s.next(h, "second"), st, "reclaim", reclaimOpts{counter: 1, boot: "boot-A", class: cp.ClassRestart, head: launch(5)})
		if a.State.Head != st.Head || a.State.Head.Sequence != 2 {
			t.Fatalf("head moved: %+v -> %+v", st.Head, a.State.Head)
		}
		// The slot keeps its evidence: the receipt before it is still readable.
		q := cp.ReadRequest{Slot: h.slot, Challenge: id("evidence"), ReceiptID: id("two")}
		v, err := s.Admin.Read(s.ctx, q)
		check(t, err)
		check(t, cp.VerifyView(s.pin, q, v))
		if v.Prior == nil {
			t.Fatal("reclaim lost earlier receipts")
		}
	})
	t.Run("LaunchHeadBehindRefused", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(true) // the claim recorded sequence 5
		s.lapse()
		second := s.next(h, "second")
		o := reclaimOpts{counter: 1, boot: "boot-A", class: cp.ClassRestart, head: launch(4)}
		_, err := s.reclaim(second, st, "behind", o)
		wantReason(t, err, cp.ErrRefused, cp.LaunchHeadBehind)
		o.head = launch(5)
		a, _ := s.reclaimOK(second, st, "level", o)
		// A yield and a claim carry the head too.
		_, err = sc(t, second).Yield(s.ctx, cp.Yield{Mutation: mutation(a.State, "behind yield"), Launch: launch(4)})
		wantReason(t, err, cp.ErrRefused, cp.LaunchHeadBehind)
		y, err := sc(t, second).Yield(s.ctx, cp.Yield{Mutation: mutation(a.State, "yield"), Launch: launch(9)})
		check(t, err)
		ya, err := cp.VerifyReceipt(s.pin, y)
		check(t, err)
		third := s.next(h, "third")
		head := launch(8)
		_, err = sc(t, third).Claim(s.ctx, cp.Claim{Mutation: mutation(ya.State, "behind claim"), NewSessionPublicKey: pub(third.session), BootID: "boot-A", Launch: &head})
		wantReason(t, err, cp.ErrRefused, cp.LaunchHeadBehind)
		// Another log is a different counter.
		other := cp.LaunchHead{LogID: "another-log", Sequence: 1, ChainHash: digest("other chain")}
		_, err = sc(t, third).Claim(s.ctx, cp.Claim{Mutation: mutation(ya.State, "other log"), NewSessionPublicKey: pub(third.session), BootID: "boot-A", Launch: &other})
		check(t, err)
	})
	t.Run("WitnessRestartResetsLease", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(true)
		// The session has been silent for longer than L when the witness restarts.
		s.clock.Advance(cp.SessionLease + time.Minute)
		s.restart()
		h = s.reconnect(t, h, h.session)
		second := s.next(h, "second")
		o := reclaimOpts{counter: 1, boot: "boot-A", class: cp.ClassRestart, head: launch(5)}
		_, err := s.reclaim(second, st, "right after restart", o)
		wantRetry(t, err, cp.SessionLease)
		s.clock.Advance(cp.SessionLease)
		s.reclaimOK(second, st, "a lease later", o)
	})
	t.Run("Inhibited", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(true)
		s.lapse()
		second := s.next(h, "second")
		o := reclaimOpts{counter: 1, boot: "boot-A", class: cp.ClassRestart, head: launch(5)}
		s.Inhibit(true)
		_, err := s.reclaim(second, st, "inhibited", o)
		want(t, err, cp.ErrUnavailable)
		s.Inhibit(false)
		if s.current(h, "unchanged") != st {
			t.Fatal("an inhibited witness changed the slot")
		}
		s.reclaimOK(second, st, "after inhibition", o)
	})
}

// ownerClaimRoundTrip releases and claims again with the older claim form, which
// records neither a boot nor a launch head.
func (s *sessions) ownerClaimRoundTrip(h home, st cp.State) cp.State {
	s.t.Helper()
	_, err := s.Admin.Release(s.ctx, mutation(st, "owner release"))
	check(s.t, err)
	h = s.next(h, "older form")
	st = s.fixture.claim(s.t, h, s.current(h, "released"), "older claim")
	return st
}

// RunYield qualifies the yield of a session by its holder.
func RunYield(t *testing.T, factory Factory) {
	t.Run("CurrentSession", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(false)
		q := cp.Yield{Mutation: mutation(st, "yield"), Launch: launch(7)}
		r, err := sc(t, h).Yield(s.ctx, q)
		check(t, err)
		wid, err := cp.KeyID(s.pin)
		check(t, err)
		body, err := q.Body(wid)
		check(t, err)
		check(t, cp.MatchReceipt(s.pin, st.Epoch, "yield", body, r))
		a, err := cp.VerifyReceipt(s.pin, r)
		check(t, err)
		if a.Operation != "yield" || a.State.SessionKeyID != "" || a.State.Fence != st.Fence+1 || a.State.Head != st.Head || a.LeaseSeconds != 0 {
			t.Fatalf("yield result: %+v", a)
		}
		// The next process claims at once.
		second := s.next(h, "second")
		s.claim(second, a.State, "claim after yield", "boot-B", launch(7))
		info := s.sessionRead(second, "after")
		if !info.Hold || info.LastDigest == "" {
			t.Fatalf("claim after yield: %+v", info)
		}
	})
	t.Run("OldSession", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(true)
		s.lapse()
		second := s.next(h, "second")
		a, _ := s.reclaimOK(second, st, "reclaim", reclaimOpts{counter: 1, boot: "boot-A", class: cp.ClassRestart, head: launch(5)})
		// The fenced process cannot yield the session that replaced it.
		_, err := sc(t, h).Yield(s.ctx, cp.Yield{Mutation: mutation(a.State, "old yield"), Launch: launch(5)})
		want(t, err, cp.ErrRefused)
		if s.current(h, "unchanged") != a.State {
			t.Fatal("the old session ended the new one")
		}
		// A yield from a state that is not current is stale.
		_, err = sc(t, second).Yield(s.ctx, cp.Yield{Mutation: mutation(st, "stale yield"), Launch: launch(5)})
		wantReason(t, err, cp.ErrStale, cp.PredecessorMismatch)
		// With no session left there is nothing to yield.
		_, err = sc(t, second).Yield(s.ctx, cp.Yield{Mutation: mutation(a.State, "yield"), Launch: launch(5)})
		check(t, err)
		_, err = sc(t, second).Yield(s.ctx, cp.Yield{Mutation: mutation(s.current(h, "after yield"), "yield again"), Launch: launch(5)})
		want(t, err, cp.ErrRefused)
	})
	t.Run("Retry", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(false)
		q := cp.Yield{Mutation: mutation(st, "yield"), Launch: launch(7)}
		s.LoseNextReply()
		_, err := sc(t, h).Yield(s.ctx, q)
		want(t, err, cp.ErrUnknownOutcome)
		read := cp.ReadRequest{Slot: h.slot, Challenge: id("after lost yield"), ReceiptID: q.ID}
		v, err := s.Admin.Read(s.ctx, read)
		check(t, err)
		if v.Prior == nil || v.Current.SessionKeyID != "" {
			t.Fatal("the lost yield did not commit")
		}
		// The session is gone, and the exact retry still returns the receipt.
		r, err := sc(t, h).Yield(s.ctx, q)
		check(t, err)
		if cp.ReceiptDigest(r) != cp.ReceiptDigest(*v.Prior) {
			t.Fatal("retry returned another receipt")
		}
		// Another yield under the same ID is a conflict, not a retry.
		_, err = sc(t, h).Yield(s.ctx, cp.Yield{Mutation: q.Mutation, Launch: launch(8)})
		wantReason(t, err, cp.ErrStale, cp.MutationConflict)
		// Once another claim supersedes it, the old yield cannot return success.
		second := s.next(h, "second")
		s.claim(second, v.Current, "claim after yield", "boot-B", launch(7))
		_, err = sc(t, h).Yield(s.ctx, q)
		want(t, err, cp.ErrStale)
	})
}

// RunAdvanceHold qualifies the hold on advances after a session that the
// owner did not release.
func RunAdvanceHold(t *testing.T, factory Factory) {
	held := func(t *testing.T, s *sessions, h home, st cp.State, label string) {
		t.Helper()
		_, err := h.c.Advance(s.ctx, advanceFrom(st, label))
		wantReason(t, err, cp.ErrRefused, cp.HoldUnacknowledged)
		if s.current(h, label+" unchanged") != st {
			t.Fatal("a held advance changed the slot")
		}
	}
	t.Run("AfterReclaim", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(true)
		// Before a reclaim the session advances freely.
		r, err := h.c.Advance(s.ctx, advanceFrom(st, "before"))
		check(t, err)
		a, err := cp.VerifyReceipt(s.pin, r)
		check(t, err)
		s.lapse()
		second := s.next(h, "second")
		b, _ := s.reclaimOK(second, a.State, "reclaim", reclaimOpts{counter: 1, boot: "boot-A", class: cp.ClassRestart, head: launch(5)})
		held(t, s, second, b.State, "held")
	})
	t.Run("AfterClaimFollowingYield", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(false)
		y, err := sc(t, h).Yield(s.ctx, cp.Yield{Mutation: mutation(st, "yield"), Launch: launch(5)})
		check(t, err)
		ya, err := cp.VerifyReceipt(s.pin, y)
		check(t, err)
		second := s.next(h, "second")
		// The older claim form, which an old home sends, takes the hold too.
		cs := s.fixture.claim(t, second, ya.State, "claim after yield")
		held(t, s, second, cs, "held")
		// A claim after the owner's release does not.
		s2 := startSessions(t, factory)
		h2, st2 := s2.ready(false)
		_, err = s2.Admin.Release(s2.ctx, mutation(st2, "release"))
		check(t, err)
		third := s2.next(h2, "third")
		cs2 := s2.fixture.claim(t, third, s2.current(h2, "released"), "claim after release")
		_, err = third.c.Advance(s2.ctx, advanceFrom(cs2, "free"))
		check(t, err)
	})
	t.Run("ReadsAllowed", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(true)
		s.lapse()
		second := s.next(h, "second")
		b, _ := s.reclaimOK(second, st, "reclaim", reclaimOpts{counter: 1, boot: "boot-A", class: cp.ClassRestart, head: launch(5)})
		q := cp.ReadRequest{Slot: h.slot, Challenge: id("read under hold"), ReceiptID: h.e.ID}
		v, err := second.c.Read(s.ctx, q)
		check(t, err)
		check(t, cp.VerifyView(s.pin, q, v))
		if v.Current != b.State || v.Prior == nil {
			t.Fatal("a held session could not read")
		}
		if info := s.sessionRead(second, "held session"); !info.Renewed || !info.Hold {
			t.Fatalf("session read under hold: %+v", info)
		}
		if s.current(h, "owner") != b.State {
			t.Fatal("owner read differs")
		}
	})
	t.Run("AckLifts", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(true)
		s.lapse()
		second := s.next(h, "second")
		b, _ := s.reclaimOK(second, st, "reclaim", reclaimOpts{counter: 1, boot: "boot-A", class: cp.ClassRestart, head: launch(5)})
		// The owner acknowledges what the owner saw: a control position that
		// is not the current one is refused.
		q := s.ackOf(h, "ack")
		stale := q
		stale.ID, stale.Expected.Revision, stale.Expected.LastReceiptDigest = id("stale ack"), 0, ""
		_, err := s.Slots.AckReclaim(s.ctx, stale)
		wantReason(t, err, cp.ErrStale, cp.PredecessorMismatch)
		held(t, s, second, b.State, "still held")
		ar, err := s.Slots.AckReclaim(s.ctx, q)
		check(t, err)
		s.ownerControl(h, q, ar, "reclaim-ack")
		if info := s.status(h, "acked"); info.Hold || info.SinceAck != 0 {
			t.Fatalf("after acknowledgement: %+v", info)
		}
		// The acknowledgement did not touch the state the home holds, so the home
		// advances from the very state it had before the owner acted.
		r, err := second.c.Advance(s.ctx, advanceFrom(b.State, "released hold"))
		check(t, err)
		a, err := cp.VerifyReceipt(s.pin, r)
		check(t, err)
		if a.State.Head.Sequence != b.State.Head.Sequence+1 {
			t.Fatal("advance did not commit")
		}
	})
	t.Run("YieldKeepsHold", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(true)
		s.lapse()
		second := s.next(h, "second")
		b, _ := s.reclaimOK(second, st, "reclaim", reclaimOpts{counter: 1, boot: "boot-A", class: cp.ClassRestart, head: launch(5)})
		y, err := sc(t, second).Yield(s.ctx, cp.Yield{Mutation: mutation(b.State, "yield"), Launch: launch(5)})
		check(t, err)
		ya, err := cp.VerifyReceipt(s.pin, y)
		check(t, err)
		if info := s.status(h, "after yield"); !info.Hold || !info.HoldNext {
			t.Fatalf("a yield cleared the hold: %+v", info)
		}
		third := s.next(h, "third")
		cs := s.claim(third, ya.State, "claim third", "boot-B", launch(5))
		held(t, s, third, cs, "still held")
		s.ack(h, "ack")
		_, err = third.c.Advance(s.ctx, advanceFrom(cs, "free"))
		check(t, err)
	})
}

// RunOldHomeNewWitness qualifies that a home built before yield and reclaim
// keeps working against a witness that has them: its records keep their bytes.
func RunOldHomeNewWitness(t *testing.T, factory Factory) {
	members := func(t *testing.T, body []byte) []string {
		t.Helper()
		var m map[string]json.RawMessage
		check(t, json.Unmarshal(body, &m))
		var keys []string
		for k := range m {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		return keys
	}
	t.Run("Read", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(true)
		s.lapse()
		second := s.next(h, "second")
		s.reclaimOK(second, st, "reclaim", reclaimOpts{counter: 1, boot: "boot-A", class: cp.ClassRestart, head: launch(5)})
		q := cp.ReadRequest{Slot: h.slot, Challenge: id("old read"), ReceiptID: h.e.ID}
		v, err := h.c.Read(s.ctx, q)
		check(t, err)
		check(t, cp.VerifyView(s.pin, q, v))
		got := members(t, v.Fresh.Body)
		for _, k := range got {
			switch k {
			case "schema", "operation", "audience", "key_id", "journal_sequence", "previous_digest", "challenge", "guard", "current", "receipt_id", "prior_digest":
			default:
				t.Fatalf("the older read gained member %q", k)
			}
		}
		if len(got) < 9 {
			t.Fatalf("read members: %v", got)
		}
		var cur map[string]json.RawMessage
		var read struct{ Current json.RawMessage }
		check(t, json.Unmarshal(v.Fresh.Body, &read))
		check(t, json.Unmarshal(read.Current, &cur))
		if len(cur) != 10 && len(cur) != 11 {
			t.Fatalf("state members: %d", len(cur))
		}
	})
	t.Run("Claim", func(t *testing.T) {
		s := startSessions(t, factory)
		h := s.home(t, "west", "s", "one", true)
		st := s.enroll(t, h)
		q := cp.Claim{Mutation: mutation(st, "claim"), NewSessionPublicKey: pub(h.session)}
		body, err := q.Body("")
		check(t, err)
		if got := members(t, body); !slices.Equal(got, []string{"audience", "expected", "id", "key_id", "operation", "schema", "session_public_key"}) {
			t.Fatalf("the older claim gained members: %v", got)
		}
		r, err := h.c.Claim(s.ctx, q)
		check(t, err)
		if got := members(t, r.Body); !slices.Equal(got, []string{"audience", "id", "key_id", "operation", "request_digest", "result", "schema"}) {
			t.Fatalf("the older claim receipt gained members: %v", got)
		}
		a, err := cp.VerifyReceipt(s.pin, r)
		check(t, err)
		if a.LeaseSeconds != 0 || a.State.SessionKeyID == "" {
			t.Fatalf("older claim: %+v", a)
		}
		// With no boot on record, a later reclaim is recorded as unverified.
		s.setNotice(true)
		s.policy(h, "on", true)
		s.lapse()
		second := s.next(h, "second")
		_, rr := s.reclaimOK(second, a.State, "reclaim", reclaimOpts{counter: 1, boot: "boot-X", class: cp.ClassReboot, head: launch(1)})
		if info := s.sessionRead(second, "unverified"); info.LastClass != cp.ClassUnverified || info.LastDigest != cp.ReceiptDigest(rr) {
			t.Fatalf("recorded class: %+v", info)
		}
	})
	t.Run("Advance", func(t *testing.T) {
		s := startSessions(t, factory)
		h := s.home(t, "west", "s", "one", true)
		st := s.fixture.claim(t, h, s.enroll(t, h), "claim")
		q := advance(st, "progress")
		body, err := q.Body("")
		check(t, err)
		if got := members(t, body); !slices.Equal(got, []string{"audience", "expected", "id", "key_id", "next", "operation", "schema"}) {
			t.Fatalf("the older advance gained members: %v", got)
		}
		r, err := h.c.Advance(s.ctx, q)
		check(t, err)
		if got := members(t, r.Body); !slices.Equal(got, []string{"audience", "id", "key_id", "operation", "request_digest", "result", "schema"}) {
			t.Fatalf("the older advance receipt gained members: %v", got)
		}
		// Nothing an older home does puts a slot under the hold.
		next, err := cp.VerifyReceipt(s.pin, r)
		check(t, err)
		if info := s.status(h, "plain"); info.Hold || info.HoldNext || info.Reclaims != 0 {
			t.Fatalf("an older home's slot: %+v", info)
		}
		_, err = h.c.Advance(s.ctx, advance(next.State, "again"))
		check(t, err)
		// The owner's release and a later claim stay as before.
		_, err = s.Admin.Release(s.ctx, mutation(s.current(h, "before release"), "release"))
		check(t, err)
	})
}
