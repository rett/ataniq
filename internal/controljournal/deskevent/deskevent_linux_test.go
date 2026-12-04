package deskevent

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/controljournal"
	"ataniq/internal/deskcontrol"
)

// The cases of TestN4 are registered by the files of the package, so that a
// slice of the work brings its own cases and the one test name stays.
type n4Case struct {
	name string
	run  func(*testing.T)
}

var n4Cases []n4Case

func n4(name string, run func(*testing.T)) { n4Cases = append(n4Cases, n4Case{name, run}) }

func TestN4(t *testing.T) {
	for _, c := range n4Cases {
		t.Run(c.name, c.run)
	}
}

var (
	deskP = deskcontrol.Principal{Issuer: "instance", ClientID: "desk:owner"}

	nonce1 = "0123456789abcdef0123456789abcdef"
	nonce2 = "fedcba9876543210fedcba9876543210"
	digest = strings.Repeat("ab", 32)
)

// connCtx is a context that carries a connection ID the way the managed
// server's does, which the desk reads with clientapi.ConnFromContext. The key
// of that value is private to its package, so the context answers the one key
// whose type has that name.
type connCtx struct {
	context.Context
	id deskcontrol.ConnID
}

func (c connCtx) Value(key any) any {
	if reflect.TypeOf(key).Name() == "connIDKey" {
		return c.id
	}
	return c.Context.Value(key)
}

func connID(b byte) deskcontrol.ConnID {
	var id deskcontrol.ConnID
	for i := range id {
		id[i] = b + byte(i)
	}
	return id
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(time.Millisecond)
	return c.t
}

type rows struct {
	mu sync.Mutex
	m  map[deskcontrol.Target]deskcontrol.LaunchID
}

func (r *rows) Launch(_ deskcontrol.Principal, t deskcontrol.Target) (deskcontrol.LaunchID, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	l, ok := r.m[t]
	return l, ok
}

func (r *rows) set(t deskcontrol.Target, l deskcontrol.LaunchID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.m == nil {
		r.m = map[deskcontrol.Target]deskcontrol.LaunchID{}
	}
	r.m[t] = l
}

type home struct {
	mu sync.Mutex
	v  deskcontrol.HomeView
}

func (h *home) Current() deskcontrol.HomeView {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.v
}

func (h *home) session(s deskcontrol.Session) {
	h.mu.Lock()
	h.v = deskcontrol.HomeView{Session: s, ViewFresh: true}
	h.mu.Unlock()
}

// rig is a real Desk over a journal in a temporary folder, with fakes for the
// directory, the home and the connection end.
type rig struct {
	t      *testing.T
	dir    string
	opts   controljournal.Options
	j      *controljournal.Journal
	d      *deskcontrol.Desk
	rows   *rows
	home   *home
	mu     sync.Mutex
	events []deskcontrol.Event
	errs   []error
}

func (r *rig) onErr(err error) {
	r.mu.Lock()
	r.errs = append(r.errs, err)
	r.mu.Unlock()
}

func (r *rig) sinkErrs() []error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.errs)
}

func (r *rig) seen() []deskcontrol.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.events)
}

func newOptions() controljournal.Options {
	return controljournal.Options{Now: (&clock{t: time.Unix(1_800_000_000, 0)}).now, Rand: rand.NewChaCha8([32]byte{9, 8, 7})}
}

// newRig makes the journal with opts and a Desk that writes through it. A
// phase 2 desk allows send and interrupt as well.
func newRig(t *testing.T, opts controljournal.Options, ops ...deskcontrol.Op) *rig {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	j, err := controljournal.Create(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = j.Close() })
	r := &rig{t: t, dir: dir, opts: opts, j: j, rows: &rows{}, home: &home{}}
	r.home.session("S1")
	r.d = r.desk(j, ops...)
	return r
}

func (r *rig) desk(j *controljournal.Journal, ops ...deskcontrol.Op) *deskcontrol.Desk {
	r.t.Helper()
	sink := Sink(j, r.onErr)
	d, err := deskcontrol.New(deskcontrol.Config{
		Now: (&clock{t: time.Unix(1_800_000_000, 0)}).now, Rand: rand.NewChaCha8([32]byte{1, 2, 3}),
		Directory: r.rows, Home: r.home, Admissions: Admissions(j), Ops: ops,
		Sink: func(ev deskcontrol.Event) {
			r.mu.Lock()
			r.events = append(r.events, ev)
			r.mu.Unlock()
			sink(ev)
		},
		EndConn: func(deskcontrol.Principal, deskcontrol.ConnID) {},
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return d
}

func (r *rig) open(id deskcontrol.ConnID) {
	r.t.Helper()
	if err := r.d.OpenControl(connCtx{context.Background(), id}, deskP, id); err != nil {
		r.t.Fatalf("OpenControl: %v", err)
	}
}

func (r *rig) request(id deskcontrol.ConnID, nonce string, ops []deskcontrol.Op, refs ...deskcontrol.TargetRef) deskcontrol.RequestInfo {
	r.t.Helper()
	info, err := r.d.Request(deskP, id, deskcontrol.WindowRequest{Targets: refs, Ops: ops, Nonce: nonce})
	if err != nil {
		r.t.Fatalf("Request: %v", err)
	}
	return info
}

var testDecision = deskcontrol.DecisionEvidence{DecisionDigest: digest, AssertionDigest: digest, SeatKeyID: digest[:16]}

func (r *rig) approve(id deskcontrol.RequestID) {
	r.t.Helper()
	if out, err := r.d.DecideVerified(id, true, testDecision); err != nil || !out.Approved {
		r.t.Fatalf("Decide: %+v %v", out, err)
	}
}

// reopen closes the journal and opens it again, as a restart does.
func (r *rig) reopen() *controljournal.Journal {
	r.t.Helper()
	_ = r.j.Close()
	j, err := controljournal.Open(r.dir, r.opts)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { _ = j.Close() })
	r.j = j
	return j
}

func fileRecords(t *testing.T, dir string) []controljournal.Record {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, controljournal.FileName))
	if err != nil {
		t.Fatal(err)
	}
	var out []controljournal.Record
	for _, line := range bytes.SplitAfter(b, []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		rec, err := controljournal.Decode(line)
		if err != nil {
			t.Fatalf("line %d: %v", len(out)+1, err)
		}
		out = append(out, rec)
	}
	return out
}

func ref(t, l string) deskcontrol.TargetRef {
	return deskcontrol.TargetRef{Target: deskcontrol.Target(t), Launch: deskcontrol.LaunchID(l)}
}

var stopStart = []deskcontrol.Op{deskcontrol.OpStop, deskcontrol.OpStart}

func init() {
	n4("DeskEventsJournaled", func(t *testing.T) {
		r := newRig(t, newOptions())
		r.rows.set("lead-a", "L1")
		r.rows.set("lead-b", "L1")
		c1, c2 := connID(1), connID(100)
		r.open(c1)
		first := r.request(c1, nonce1, stopStart, ref("lead-a", "L1"), ref("lead-b", "L1"))
		_ = first
		second := r.request(c1, nonce1, stopStart, ref("lead-a", "L1"), ref("lead-b", "L1")) // withdraws the first
		if _, err := r.d.DecideVerified(second.ID, false, testDecision); err != nil {
			t.Fatal(err)
		}
		third := r.request(c1, nonce2, stopStart, ref("lead-a", "L1"), ref("lead-b", "L1"))
		r.approve(third.ID)
		// A start rebinds lead-a to a new launch.
		auth, err := r.d.Authorize(deskP, c1, ref("lead-a", "L1"), deskcontrol.OpStart)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.d.StartRebind(auth, "L2"); err != nil {
			t.Fatal(err)
		}
		r.rows.set("lead-a", "L2")
		r.d.LaunchChanged("lead-b", "L9") // drops lead-b; lead-a stays
		renew, err := r.d.RenewRequest(deskP, c1, deskcontrol.RenewRequest{Nonce: nonce1})
		if err != nil {
			t.Fatal(err)
		}
		r.approve(renew.ID)
		if err := r.d.CloseFromConsole(deskP, c1); err != nil {
			t.Fatal(err)
		}
		if err := r.d.OpenControl(connCtx{context.Background(), c2}, deskP, c2); !errors.Is(err, deskcontrol.ErrSecondControl) {
			t.Fatalf("second connection: %v", err)
		}
		if err := r.d.LockFromConsole(deskP, c1); err != nil {
			t.Fatal(err)
		}
		if err := r.d.Unlock(deskP); err != nil {
			t.Fatal(err)
		}
		r.d.BrakeOff(deskP)
		if err := r.d.Unlock(deskP); err != nil { // the brake comes back
			t.Fatal(err)
		}
		c3 := connID(200)
		r.open(c3)
		if _, err := r.d.Brake(deskP, c3, "lead-a"); err != nil {
			t.Fatal(err)
		}
		if _, err := r.d.Decide("no-such-request", true); !errors.Is(err, deskcontrol.ErrVoid) {
			t.Fatalf("Decide of an unknown request: %v", err)
		}

		// Every one of the 14 kinds happened, in the order the script has.
		evs := r.seen()
		var kinds []deskcontrol.EventKind
		for _, ev := range evs {
			kinds = append(kinds, ev.Kind)
		}
		wantKinds := []deskcontrol.EventKind{
			"requested", "withdrawn", "requested", "denied", "requested", "opened", "rebound", "target-dropped",
			"requested", "renewed", "closed", "second-connection", "locked", "unlocked", "brake-off", "unlocked", "brake", "void",
		}
		if !slices.Equal(kinds, wantKinds) {
			t.Fatalf("desk events %v", kinds)
		}
		if errs := r.sinkErrs(); len(errs) != 0 {
			t.Fatalf("sink errors: %v", errs)
		}

		// After a reopen, the journal holds each event with the right kind,
		// desk_seq, principal, conn_hash and reason.
		r.reopen()
		var got []controljournal.Record
		for _, rec := range fileRecords(t, r.dir) {
			if rec.Kind != controljournal.KindHeader && rec.Kind != controljournal.KindRun {
				got = append(got, rec)
			}
		}
		if len(got) != len(evs) {
			t.Fatalf("%d records for %d events", len(got), len(evs))
		}
		for i, ev := range evs {
			g := got[i]
			if string(g.Kind) != string(ev.Kind) || g.DeskSeq != ev.Seq || g.DeskSeq != uint64(i+1) {
				t.Fatalf("event %d: %s seq %d, record %s seq %d", i, ev.Kind, ev.Seq, g.Kind, g.DeskSeq)
			}
			wantHash := ""
			if !ev.Conn.IsZero() {
				wantHash = deskcontrol.HashConn(ev.Conn)
			}
			if g.ConnHash != wantHash || g.Issuer != ev.Principal.Issuer || g.ClientID != ev.Principal.ClientID ||
				g.RequestID != string(ev.Request) || g.WindowEpoch != ev.Epoch || g.Target != string(ev.Target) ||
				g.LaunchID != string(ev.Launch) || g.Reason != ev.Reason {
				t.Fatalf("event %d (%s):\n record %+v\n event  %+v", i, ev.Kind, g, ev)
			}
		}
		// Some of the fields, said out loud.
		byKind := map[controljournal.Kind][]controljournal.Record{}
		for _, g := range got {
			byKind[g.Kind] = append(byKind[g.Kind], g)
		}
		if g := byKind["requested"][0]; g.Reason != "window" || g.ConnHash != deskcontrol.HashConn(c1) || g.Issuer != "instance" || g.ClientID != "desk:owner" {
			t.Fatalf("requested: %+v", g)
		}
		if g := byKind["withdrawn"][0]; g.Reason != "replaced" {
			t.Fatalf("withdrawn: %+v", g)
		}
		if g := byKind["opened"][0]; g.WindowEpoch != 1 {
			t.Fatalf("opened: %+v", g)
		}
		if g := byKind["rebound"][0]; g.Target != "lead-a" || g.LaunchID != "L2" {
			t.Fatalf("rebound: %+v", g)
		}
		if g := byKind["target-dropped"][0]; g.Target != "lead-b" || g.LaunchID != "L1" || g.Reason != "launch-changed" {
			t.Fatalf("target-dropped: %+v", g)
		}
		if g := byKind["renewed"][0]; g.Reason != "1" || g.WindowEpoch != 2 {
			t.Fatalf("renewed: %+v", g)
		}
		if g := byKind["closed"][0]; g.Reason != "console" {
			t.Fatalf("closed: %+v", g)
		}
		if g := byKind["second-connection"][0]; g.ConnHash != deskcontrol.HashConn(c2) || g.Reason != "refused" {
			t.Fatalf("second-connection: %+v", g)
		}
		if g := byKind["locked"][0]; g.Reason != "lock" || g.Actor != "console" || g.ConnHash != deskcontrol.HashConn(c1) {
			t.Fatalf("locked: %+v", g)
		}
		if g := byKind["brake"][0]; g.Target != "lead-a" || g.LaunchID != "L2" || g.ConnHash != deskcontrol.HashConn(c3) {
			t.Fatalf("brake: %+v", g)
		}
		if g := byKind["void"][0]; g.Issuer != "" || g.ClientID != "" || g.ConnHash != "" || g.Reason != "unknown" || g.RequestID != "no-such-request" {
			t.Fatalf("void for an unknown request: %+v", g)
		}
	})

	n4("EventKindsCovered", func(t *testing.T) {
		all := []deskcontrol.EventKind{
			deskcontrol.EventRequested, deskcontrol.EventWithdrawn, deskcontrol.EventDenied, deskcontrol.EventVoid,
			deskcontrol.EventOpened, deskcontrol.EventRenewed, deskcontrol.EventClosed, deskcontrol.EventTargetDropped,
			deskcontrol.EventSecondConn, deskcontrol.EventRebound, deskcontrol.EventLocked, deskcontrol.EventUnlocked,
			deskcontrol.EventBrakeOff, deskcontrol.EventBrake,
		}
		if len(all) != 14 || len(controljournal.DeskKinds()) != 14 {
			t.Fatal("the desk has 14 event words")
		}
		for _, k := range all {
			ev := deskcontrol.Event{Seq: 3, Kind: k, Principal: deskP}
			switch k {
			case deskcontrol.EventRequested:
				ev.Conn, ev.Request, ev.Reason = connID(1), deskcontrol.RequestID(digest[:32]), "window"
				ev.WindowRequest = &deskcontrol.RequestAudit{Targets: []deskcontrol.TargetRef{ref("lead-a", "L1")}, Ops: stopStart, NonceDigest: digest, ShortCodeDigest: digest, IdleLimit: time.Minute, AbsoluteLimit: time.Hour, RequestTTL: time.Minute}
			case deskcontrol.EventOpened, deskcontrol.EventDenied, deskcontrol.EventRenewed:
				ev.Conn, ev.Request, ev.Epoch, ev.Decision = connID(1), deskcontrol.RequestID(digest[:32]), 2, testDecision
				if k == deskcontrol.EventRenewed {
					ev.Reason = "1"
				}
			case deskcontrol.EventClosed:
				ev.Conn, ev.Epoch, ev.Actor, ev.Reason = connID(1), 2, "daemon", "idle"
			case deskcontrol.EventLocked:
				ev.Actor, ev.Reason = "seat", "lock"
			}
			rec, err := Record(ev)
			if err != nil {
				t.Fatalf("%s: %v", k, err)
			}
			if string(rec.Kind) != string(k) || !slices.Contains(controljournal.DeskKinds(), rec.Kind) {
				t.Fatalf("%s mapped to %q", k, rec.Kind)
			}
			rec.N, rec.At = 1, time.Unix(1, 0)
			if _, err := controljournal.Encode(rec); err != nil {
				t.Fatalf("%s: the record is not valid: %v", k, err)
			}
		}
		if _, err := Record(deskcontrol.Event{Seq: 3, Kind: "mystery", Principal: deskP}); err == nil {
			t.Fatal("an unknown kind was mapped")
		}
		if _, err := Record(deskcontrol.Event{Seq: 3, Kind: ""}); err == nil {
			t.Fatal("an empty kind was mapped")
		}
		if _, err := Record(deskcontrol.Event{Kind: deskcontrol.EventLocked}); err == nil {
			t.Fatal("an event without its sequence number was mapped")
		}
		// The zero connection and the zero principal are omitted, the time is
		// not written, and the connection goes in as its hash.
		rec, err := Record(deskcontrol.Event{Seq: 1, Kind: deskcontrol.EventVoid, Request: "r", Reason: "unknown", At: time.Now()})
		if err != nil || rec.ConnHash != "" || rec.Issuer != "" || rec.ClientID != "" || !rec.At.IsZero() {
			t.Fatalf("%+v %v", rec, err)
		}
		rec, _ = Record(deskcontrol.Event{Seq: 1, Kind: deskcontrol.EventBrake, Conn: connID(5), Principal: deskP, Target: "t", Launch: "l"})
		if rec.ConnHash != deskcontrol.HashConn(connID(5)) {
			t.Fatalf("conn_hash %q", rec.ConnHash)
		}
	})

	n4("NoCodeOrNonceJournaled", func(t *testing.T) {
		r := newRig(t, newOptions())
		r.rows.set("lead-a", "L1")
		c1, c2 := connID(33), connID(77)
		r.open(c1)
		info := r.request(c1, nonce1, stopStart, ref("lead-a", "L1"))
		if len(info.Code) < 6 {
			t.Fatalf("short code %q", info.Code)
		}
		r.approve(info.ID)
		code2 := r.request2(c1, nonce2)
		_ = r.d.OpenControl(connCtx{context.Background(), c2}, deskP, c2)
		_ = r.d.LockFromConsole(deskP, c1)
		r.reopen()
		file, err := os.ReadFile(filepath.Join(r.dir, controljournal.FileName))
		if err != nil {
			t.Fatal(err)
		}
		for name, secret := range map[string]string{
			"the short code":           info.Code,
			"the renewal's short code": code2,
			"the first nonce":          nonce1,
			"the second nonce":         nonce2,
			"the first connection":     hex.EncodeToString(c1[:]),
			"the second connection":    hex.EncodeToString(c2[:]),
			"the short connection":     c1.Short(),
		} {
			if secret == "" {
				t.Fatalf("%s is empty", name)
			}
			if bytes.Contains(file, []byte(secret)) {
				t.Errorf("%s (%q) is in the journal", name, secret)
			}
			if bytes.Contains(file, []byte(strings.ToUpper(secret))) {
				t.Errorf("%s (upper case) is in the journal", name)
			}
		}
		// The hash of the connection is there instead.
		if !bytes.Contains(file, []byte(deskcontrol.HashConn(c1))) {
			t.Fatal("the connection's hash is not in the journal")
		}
	})

	n4("SinkRefusalBreaksJournal", func(t *testing.T) {
		adm := func(id string) controljournal.Admitted {
			return controljournal.Admitted{CommandID: id, AdmissionID: strings.Repeat("a", 32), DeskSeq: 9,
				Issuer: "i", ClientID: "c", ConnHash: digest, WindowEpoch: 1, Target: "t", LaunchID: "l", Op: controljournal.OpStop, PayloadDigest: digest}
		}
		for _, tc := range []struct {
			name string
			ev   deskcontrol.Event
		}{
			// The desk takes a quote in a target; the journal's rule does not.
			{"outside the journal's rule", deskcontrol.Event{Seq: 1, Kind: deskcontrol.EventClosed, Target: "bad\"target"}},
			{"unmapped kind", deskcontrol.Event{Seq: 1, Kind: "mystery"}},
			{"no sequence", deskcontrol.Event{Kind: deskcontrol.EventClosed}},
		} {
			r := newRig(t, newOptions())
			if err := r.j.Admitted(adm("cmd-before")); err != nil {
				t.Fatalf("%s: before: %v", tc.name, err)
			}
			var got []error
			Sink(r.j, func(err error) { got = append(got, err) })(tc.ev)
			if len(got) != 1 || errors.Is(got[0], controljournal.ErrBroken) {
				t.Fatalf("%s: the refusal is reported as it is: %v", tc.name, got)
			}
			if err := r.j.Admitted(adm("cmd-after")); !errors.Is(err, controljournal.ErrBroken) {
				t.Fatalf("%s: the admission after a refused event: %v", tc.name, err)
			}
			// The same through the log the desk uses.
			if err := Admissions(r.j).AppendAdmitted(deskcontrol.AdmittedRecord{CommandID: "cmd-log"}); !errors.Is(err, controljournal.ErrBroken) {
				t.Fatalf("%s: the admission log after a refused event: %v", tc.name, err)
			}
			// A nil onErr breaks it as well.
			r2 := newRig(t, newOptions())
			Sink(r2.j, nil)(tc.ev)
			if err := r2.j.Admitted(adm("cmd-after")); !errors.Is(err, controljournal.ErrBroken) {
				t.Fatalf("%s: with a nil onErr: %v", tc.name, err)
			}
		}
	})

	n4("SinkErrorReported", func(t *testing.T) {
		r := newRig(t, newOptions())
		r.rows.set("lead-a", "L1")
		c1 := connID(1)
		r.open(c1)
		r.request(c1, nonce1, stopStart, ref("lead-a", "L1"))
		if errs := r.sinkErrs(); len(errs) != 0 {
			t.Fatalf("before the failure: %v", errs)
		}
		// Break the journal: the name no longer points at the open file.
		path := filepath.Join(r.dir, controljournal.FileName)
		if err := os.Rename(path, path+".moved"); err != nil {
			t.Fatal(err)
		}
		if err := r.d.CloseFromConsole(deskP, c1); err != nil {
			t.Fatalf("the desk change is not undone by the journal: %v", err)
		}
		errs := r.sinkErrs()
		if len(errs) == 0 || !errors.Is(errs[0], controljournal.ErrBroken) {
			t.Fatalf("sink errors: %v", errs)
		}
		// Later events are reported too, and an admission is refused.
		n := len(errs)
		r.d.BrakeOff(deskP)
		if errs := r.sinkErrs(); len(errs) != n+1 || !errors.Is(errs[n], controljournal.ErrBroken) {
			t.Fatalf("later event: %v", errs)
		}
		err := r.j.Admitted(controljournal.Admitted{CommandID: "cmd-1", AdmissionID: strings.Repeat("a", 32), DeskSeq: 9,
			Issuer: "i", ClientID: "c", ConnHash: digest, WindowEpoch: 1, Target: "t", LaunchID: "l", Op: controljournal.OpStop, PayloadDigest: digest})
		if !errors.Is(err, controljournal.ErrBroken) {
			t.Fatalf("Admitted after the failure: %v", err)
		}
		// A nil onErr is allowed, and so is an event that does not map.
		Sink(r.j, nil)(deskcontrol.Event{Seq: 1, Kind: "mystery"})
		var mapped []error
		Sink(r.j, func(err error) { mapped = append(mapped, err) })(deskcontrol.Event{Seq: 1, Kind: "mystery"})
		if len(mapped) != 1 {
			t.Fatalf("an unknown kind: %v", mapped)
		}
	})
}

// request2 renews the open window and returns the renewal's short code.
func (r *rig) request2(id deskcontrol.ConnID, nonce string) string {
	r.t.Helper()
	info, err := r.d.RenewRequest(deskP, id, deskcontrol.RenewRequest{Nonce: nonce})
	if err != nil {
		r.t.Fatalf("RenewRequest: %v", err)
	}
	return info.Code
}

func TestFullWindowRequestSurvivesRestart(t *testing.T) {
	r := newRig(t, newOptions())
	conn := connID(1)
	r.open(conn)
	var refs []deskcontrol.TargetRef
	for i := range 16 {
		project := fmt.Sprintf("p%02d", i)
		row := clientapi.DirectoryTarget{Authority: digest, ProjectID: project, LeadRole: project + "/lead", Generation: 1, BindingID: strings.Repeat("b", 128)}
		target := ref(row.ID(), "1/"+nonce1)
		r.rows.set(target.Target, target.Launch)
		refs = append(refs, target)
	}
	req := r.request(conn, nonce1, stopStart, refs...)
	if errs := r.sinkErrs(); len(errs) != 0 {
		t.Fatalf("full request: %v", errs)
	}
	r.approve(req.ID)
	other := deskcontrol.Principal{Issuer: deskP.Issuer, ClientID: "desk:second"}
	brake := func(id string) {
		t.Helper()
		c := connID(100)
		if err := r.d.OpenControl(connCtx{context.Background(), c}, other, c); err != nil {
			t.Fatal(err)
		}
		_, err := r.d.AdmitBrake(other, c, deskcontrol.AdmitRequest{CommandID: id, Ref: refs[0], Op: deskcontrol.OpBrakeStop, PayloadDigest: digest})
		if err != nil {
			t.Fatalf("independent brake: %v", err)
		}
	}
	brake("before-restart")
	r.d = r.desk(r.reopen())
	brake("after-restart")
	for _, rec := range fileRecords(t, r.dir) {
		if rec.Kind == controljournal.KindRequested && rec.RequestID == string(req.ID) && len(rec.Targets) == len(refs) {
			for i, ref := range refs {
				if rec.Targets[i].Target != ref.Target.JournalID() || rec.Targets[i].LaunchID != string(ref.Launch) {
					t.Fatal("request scope changed")
				}
			}
			return
		}
	}
	t.Fatal("full request missing after restart")
}
