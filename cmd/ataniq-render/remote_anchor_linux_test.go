package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"

	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"ataniq/internal/checkpoint/anchor"
	"ataniq/internal/hostlayout"
	"ataniq/internal/renderbroker/anchorlink"
	"ataniq/internal/renderbroker/hostkey"
	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbstate"
	"ataniq/internal/renderbroker/witnessd"
)

// Use A1's real signing and acceptance rules without a socket.
type testAuthority struct {
	*anchor.Store
	pub                  ed25519.PublicKey
	dir                  string
	autoEnroll           bool
	offline, loseReceipt bool
	competingAdvance     bool
	unreachableAdvance   bool
	advances, reads      int
}

func newTestAuthority(t *testing.T, dir string) *testAuthority {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := anchor.NewMemory(anchor.Config{Authority: priv, Epoch: 1})
	if err != nil {
		t.Fatal(err)
	}
	return &testAuthority{Store: s, pub: pub, dir: dir, autoEnroll: true}
}
func (h *fakeHost) anchorPins(l hostlayout.Layout) (anchorPins, error) {
	if h.usePinFile {
		return loadAnchorPins(l, uint32(os.Getuid()))
	}
	return anchorPins{Authority: h.authority.pub, Epoch: 1}, nil
}
func (h *fakeHost) anchorPeer(_ anchorPins, k brokerAnchorKey, timeout time.Duration) (witnessd.AnchorPeer, error) {
	a := h.authority
	if a.offline {
		return nil, os.ErrDeadlineExceeded
	}
	if a.autoEnroll {
		// Existing startup fixtures model an enrolled broker. The probe
		// for an absent key never gets a slot.
		if _, err := os.Stat(filepath.Join(a.dir, hostkey.KeyFile)); err == nil {
			if _, err = a.Status(k.KeyID()); errors.Is(err, anchor.ErrUnknownKey) {
				if err = a.Enroll(k.Public()); err != nil {
					return nil, err
				}
			}
		}
	}
	return testPeer{a, k}, nil
}

type testPeer struct {
	*testAuthority
	key brokerAnchorKey
}

func (p testPeer) Read(n anchor.Challenge) (*anchor.Record, error) {
	p.reads++
	b, err := p.Store.Read(p.key.KeyID(), n)
	if err != nil {
		return nil, err
	}
	r, code, err := anchor.VerifyRead(p.pub, p.key.Public(), 1, n, b)
	if code != "" {
		return nil, &anchorlink.Refusal{Reason: code}
	}
	return r, err
}
func (p testPeer) Advance(b []byte) ([]byte, error) {
	p.advances++
	if p.unreachableAdvance {
		return nil, os.ErrDeadlineExceeded
	}
	if p.competingAdvance {
		p.competingAdvance = false
		competing, err := anchor.VerifyRecord(p.key.Public(), b)
		if err != nil {
			return nil, err
		}
		competing.Head = rbjson.ByteDigest([]byte("other head"))
		wire, err := anchor.SignRecord(p.key, competing)
		if err != nil {
			return nil, err
		}
		if _, err = p.Store.Advance(wire); err != nil {
			return nil, err
		}
	}
	answer, err := p.Store.Advance(b)
	if err != nil {
		return nil, err
	}
	a, err := anchor.VerifyAdvance(p.pub, 1, b, answer)
	if err != nil {
		return nil, err
	}
	if a.Reason != "" {
		return nil, &anchorlink.Refusal{Reason: a.Reason}
	}
	if p.loseReceipt {
		p.loseReceipt = false
		return nil, os.ErrDeadlineExceeded
	}
	return answer, nil
}

// An in-process witness for command ordering tests. Each save also updates
// the real file anchor. Journal ancestry is checked by sequence and digest.
type startupJournal struct {
	records []anchor.Record
	doc     []byte
	file    witnessd.Anchor
	observe func(anchor.Record, bool)
}

func (j *startupJournal) Position() anchor.Record {
	if len(j.records) == 0 {
		return anchor.Record{}
	}
	return j.records[len(j.records)-1]
}
func (j *startupJournal) CheckMark(m anchor.Mark) error {
	if m.Seq > int64(len(j.records)) || m.Seq <= 0 || j.records[m.Seq-1].Mark != m {
		return witnessd.ErrBehind
	}
	return nil
}
func (j *startupJournal) LoadWitness() ([]byte, error) {
	if j.doc == nil {
		return nil, witnessd.ErrEmpty
	}
	return j.doc, nil
}
func (j *startupJournal) SaveWitness(b []byte, _ rbstate.Evidence) error {
	doc, err := rbstate.ParseWitness(b)
	if err != nil {
		return err
	}
	d := rbjson.ByteDigest(b)
	m := anchor.Mark{Seq: int64(len(j.records) + 1), Head: rbjson.ByteDigest([]byte(j.Position().Head + d))}
	j.doc = bytes.Clone(b)
	j.records = append(j.records, anchor.Record{Mark: m, Generation: doc.Generation, WitnessDigest: &d})
	err = j.file.Save(witnessd.Mark{Seq: m.Seq, Head: m.Head})
	if err == nil && j.observe != nil {
		j.observe(j.Position(), false)
	}
	return err
}

type closedGate struct {
	done     chan struct{}
	once     sync.Once
	onAccept func()
}

func (g *closedGate) Accept() (net.Conn, error) { g.onAccept(); <-g.done; return nil, net.ErrClosed }
func (g *closedGate) Close() error              { g.once.Do(func() { close(g.done) }); return nil }
func (g *closedGate) Addr() net.Addr            { return &net.UnixAddr{} }

type anchorTestHost struct {
	*fakeHost
	accept func()
}

func (h anchorTestHost) Gate(string, uint32) (net.Listener, error) {
	return &closedGate{done: make(chan struct{}), onAccept: h.accept}, nil
}

// exercise runs the actual serve path to its first accept, then stops it.
// Only the local witness transport, relay and systemd listener are replaced.
func exercise(t *testing.T, l hostlayout.Layout, h *fakeHost, j *startupJournal, bound time.Duration) (int, string) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	onAccept := func() {
		if !h.usePinFile {
			k, _, err := hostkey.LoadOrCreate(l.RenderStateDir)
			if err != nil {
				t.Error(err)
			} else {
				s, err := h.authority.Status(k.KeyID())
				if err != nil || s.Generation != j.Position().Generation || j.CheckMark(s.Mark) != nil {
					t.Errorf("gate accepted before the generation was anchored: %+v %v", s, err)
				}
				for _, r := range j.records {
					if r.Generation == s.Generation {
						if r.Mark != s.Mark {
							t.Errorf("expected the generation mark %+v; got %+v", r.Mark, s.Mark)
						}
						break
					}
				}
			}
		}
		cancel()
	}
	var out safeBuffer
	code := run(ctx, []string{"serve"}, &out, anchorTestHost{h, onAccept}, l, options{anchorBound: bound,
		openWitness: func(c witnessd.ClientConfig) (localWitness, error) {
			j.file = c.Anchor
			j.observe = c.OnSave
			return j, nil
		}})
	return code, out.String()
}

func TestRemoteAnchorRestoresAndEnrollment(t *testing.T) {
	l := layoutIn(t)
	h := goodHost(t, l)
	h.authority.autoEnroll = false
	j := new(startupJournal)
	run := func(want int, reason string) {
		t.Helper()
		code, log := exercise(t, l, h, j, anchorStartBound)
		if code != want || !strings.Contains(log, reason) {
			t.Fatalf("exit %d; wanted %d with %q: %s", code, want, reason, log)
		}
	}
	run(1, "unknown-key")
	if j.Position().Seq != 0 {
		t.Fatal("unenrolled start wrote genesis")
	}
	k, _, err := hostkey.LoadOrCreate(l.RenderStateDir)
	if err != nil {
		t.Fatal(err)
	}
	code, log := exercise(t, l, h, j, anchorStartBound)
	if code != 1 || !strings.Contains(log, k.PinText()) || !strings.Contains(log, "unknown-key") {
		t.Fatalf("existing unenrolled key: %d %s", code, log)
	}
	if err = h.authority.Enroll(k.Public()); err != nil {
		t.Fatal(err)
	}
	run(0, "started at generation")
	// Restart's recoveries follow the accepted generation. A matching
	// local snapshot at this newer point is allowed to start.
	oldState := stateFiles(t, l.RenderStateDir)
	oldJournal := *j
	held, err := h.authority.Status(k.KeyID())
	if err != nil || oldJournal.Position().Seq <= held.Mark.Seq {
		t.Fatalf("expected an extension of %+v", held)
	}
	restore := func(files map[string]string) {
		t.Helper()
		if err := os.RemoveAll(l.RenderStateDir); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(l.RenderStateDir, 0700); err != nil {
			t.Fatal(err)
		}
		for _, p := range slices.Sorted(maps.Keys(files)) {
			if strings.HasSuffix(p, "/") {
				if err := os.MkdirAll(filepath.Join(l.RenderStateDir, p), 0700); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(filepath.Join(l.RenderStateDir, p), []byte(files[p]), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	// A local write can move both the file anchor and journal before the
	// next periodic advance. Restore the saved extension in both places.
	if err := j.SaveWitness(j.doc, rbstate.Evidence{}); err != nil {
		t.Fatal(err)
	}
	restore(oldState)
	*j = oldJournal
	run(0, "started at generation")
	// Now the same snapshot lies behind a later accepted generation.
	restore(oldState)
	*j = oldJournal
	checkBehind := func() {
		t.Helper()
		before := stateFiles(t, l.RenderStateDir)
		m := j.Position()
		run(1, witnessd.ErrBehind.Error())
		if !maps.Equal(before, stateFiles(t, l.RenderStateDir)) || m.Mark != j.Position().Mark {
			t.Fatal("behind refusal wrote state or took a generation")
		}
	}
	checkBehind()
	restore(map[string]string{hostkey.KeyFile: oldState[hostkey.KeyFile]})
	*j = startupJournal{}
	checkBehind()
	restore(nil)
	code, log = exercise(t, l, h, j, anchorStartBound)
	if code != 1 || !strings.Contains(log, "broker_public_key ") || strings.Index(log, "unknown-key") < strings.Index(log, "broker_public_key ") {
		t.Fatalf("wipe: exit %d: %s", code, log)
	}
	newKey, _, err := hostkey.LoadOrCreate(l.RenderStateDir)
	if err != nil || newKey.KeyID() == k.KeyID() || j.Position().Seq != 0 {
		t.Fatal("wipe did not stop at new identity")
	}
}

func TestRemoteAnchorUnreachableAtStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := layoutIn(t)
		h := goodHost(t, l)
		h.authority.offline = true
		before := stateFiles(t, l.RenderStateDir)
		const bound = 20 * time.Millisecond
		start := time.Now()
		code, log := exercise(t, l, h, new(startupJournal), bound)
		if code != 1 || !strings.Contains(log, "anchor-unavailable") || time.Since(start) != bound || !maps.Equal(before, stateFiles(t, l.RenderStateDir)) {
			t.Fatalf("outage: exit %d in %s: %s", code, time.Since(start), log)
		}
	})
}

func TestRemoteAnchorPinConfiguration(t *testing.T) {
	l := layoutIn(t)
	h := goodHost(t, l)
	h.usePinFile = true
	code, log := exercise(t, l, h, new(startupJournal), anchorStartBound)
	if optionalAnchor {
		if code != 0 || strings.Count(log, "remote anchor is off") != 1 {
			t.Fatalf("missing dev pins: %d %s", code, log)
		}
	} else if code != 1 || !strings.Contains(log, l.RenderAnchorPinsPath) {
		t.Fatalf("missing release pins: %d %s", code, log)
	}
	writePeers(t, l.RenderAnchorPinsPath, "{}")
	code, log = exercise(t, l, h, new(startupJournal), anchorStartBound)
	if code != 1 || !strings.Contains(log, "anchor-config") || strings.Contains(log, "remote anchor is off") {
		t.Fatalf("invalid pins: %d %s", code, log)
	}
}

func TestRemoteAnchorGenerationRefusal(t *testing.T) {
	l := layoutIn(t)
	h := goodHost(t, l)
	j := new(startupJournal)
	if code, log := exercise(t, l, h, j, anchorStartBound); code != 0 {
		t.Fatal(log)
	}
	before := j.Position()
	h.authority.competingAdvance = true
	code, log := exercise(t, l, h, j, anchorStartBound)
	if code != 1 || !strings.Contains(log, "anchor-conflict") || j.Position().Seq != before.Seq+1 || j.Position().Generation != before.Generation+1 {
		t.Fatalf("generation refusal: %d %s; marks %v -> %v", code, log, before, j.Position())
	}
}

func TestRemoteAnchorGenerationTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := layoutIn(t)
		h := goodHost(t, l)
		j := new(startupJournal)
		if code, log := exercise(t, l, h, j, anchorStartBound); code != 0 {
			t.Fatal(log)
		}
		before := j.Position()
		store := stateFiles(t, filepath.Join(l.RenderStateDir, "store"))
		h.authority.unreachableAdvance = true
		start := time.Now()
		code, log := exercise(t, l, h, j, 3*anchorRetry)
		if code != 1 || !strings.Contains(log, "anchor generation: refused: anchor-unavailable") || time.Since(start) != 3*anchorRetry {
			t.Fatalf("advance timeout: %d after %s: %s", code, time.Since(start), log)
		}
		if j.Position().Seq != before.Seq+1 || !maps.Equal(store, stateFiles(t, filepath.Join(l.RenderStateDir, "store"))) {
			t.Fatal("advance timeout wrote recovery")
		}
	})
}

func TestRemoteAnchorRunning(t *testing.T) {
	for _, scenario := range []string{"stale", "recovered", "conflict", "lost receipt", "periodic", "owner", "idle online", "idle offline", "idle conflict"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				l := layoutIn(t)
				h := goodHost(t, l)
				k, _, err := hostkey.LoadOrCreate(l.RenderStateDir)
				if err != nil {
					t.Fatal(err)
				}
				remote := remoteAnchor(h, anchorPins{Epoch: 1}, k, nil)
				m := anchor.Record{Mark: anchor.Mark{Seq: 1, Head: rbjson.ByteDigest([]byte("first"))}, Generation: 1}
				if _, err = remote.Advance(m, time.Now(), time.Second); err != nil {
					t.Fatal(err)
				}
				// BROKER_DOWN is the real rbstate request fence, also used by IPC.
				b := new(rbstate.Broker)
				var logs bytes.Buffer
				tip := &journalTip{changed: make(chan struct{}, 1)}
				w := &anchorWorker{remote: remote, tip: tip, last: time.Now(), requests: make(chan chan bool), done: make(chan struct{}), halt: b.Crash,
					logf: func(f string, a ...any) { fmt.Fprintf(&logs, f, a...) }}
				ctx, cancel := context.WithCancel(t.Context())
				defer func() { cancel(); <-w.done }()
				if scenario == "stale" || scenario == "recovered" {
					w.last = time.Now().Add(-anchorStale + time.Minute)
					h.authority.offline = true
				}
				if !strings.HasPrefix(scenario, "idle") {
					m.Seq++
					m.Head = rbjson.ByteDigest([]byte("second"))
				}
				tip.save(m, false)
				tip.owner.Store(m.Seq)
				go w.run(ctx)
				synctest.Wait()
				switch scenario {
				case "idle online":
					time.Sleep(25 * time.Hour)
					synctest.Wait()
					if b.Down() || h.authority.advances != 1 || h.authority.reads != 50 {
						t.Fatalf("idle with a reachable authority: advances=%d reads=%d %s", h.authority.advances, h.authority.reads, logs.String())
					}
				case "idle offline":
					h.authority.offline = true
					time.Sleep(anchorStale - time.Nanosecond)
					synctest.Wait()
					if b.Down() {
						t.Fatal("idle broker halted before cutoff")
					}
					time.Sleep(time.Nanosecond)
					synctest.Wait()
					if !b.Down() || !strings.Contains(logs.String(), "anchor-stale") {
						t.Fatalf("idle at cutoff: %s", logs.String())
					}
				case "idle conflict":
					other := remoteAnchor(h, anchorPins{Epoch: 1}, k, &m.Mark)
					r := m
					r.Seq++
					r.Head = rbjson.ByteDigest([]byte("other writer"))
					if _, err := other.Advance(r, time.Now(), time.Second); err != nil {
						t.Fatal(err)
					}
					time.Sleep(anchorPeriod)
					synctest.Wait()
					if !b.Down() || !strings.Contains(logs.String(), "anchor-conflict") ||
						!strings.Contains(logs.String(), m.Head) || !strings.Contains(logs.String(), r.Head) {
						t.Fatalf("idle conflict: %s", logs.String())
					}
				case "periodic":
					time.Sleep(anchorPeriod - time.Nanosecond)
					if h.authority.advances != 1 {
						t.Fatal("early advance")
					}
					time.Sleep(time.Nanosecond)
					synctest.Wait()
					if h.authority.advances != 2 {
						t.Fatal("missed periodic advance")
					}
					time.Sleep(anchorPeriod)
					synctest.Wait()
					if h.authority.advances != 2 {
						t.Fatal("unchanged journal was advanced")
					}
				case "owner":
					tip.save(m, true)
					synctest.Wait()
					if h.authority.advances != 2 {
						t.Fatal("owner commit waited for periodic advance")
					}
					m.Seq++
					m.Head = rbjson.ByteDigest([]byte("ordinary spend"))
					tip.save(m, false)
					if a := w.confirm(rbstate.Answer{Kind: "ack"}); a.Kind != "ack" || h.authority.advances != 2 {
						t.Fatal("replayed owner success advanced ordinary spend")
					}
				case "conflict":
					h.authority.competingAdvance = true
					w.confirm(rbstate.Answer{Kind: "ack"})
					synctest.Wait()
					if !b.Down() || !strings.Contains(logs.String(), "anchor-conflict") || !strings.Contains(logs.String(), m.Head) || !strings.Contains(logs.String(), rbjson.ByteDigest([]byte("first"))) {
						t.Fatal(logs.String())
					}
				case "lost receipt":
					h.authority.loseReceipt = true
					if a := w.confirm(rbstate.Answer{Kind: "ack"}); a.Code == nil || *a.Code != rbrecord.BrokerDown {
						t.Fatal(a)
					}
					m.Seq++
					m.Head = rbjson.ByteDigest([]byte("third"))
					tip.save(m, false)
					time.Sleep(2 * anchorRetry)
					synctest.Wait()
					s, err := h.authority.Status(k.KeyID())
					if err != nil || s.Mark != m.Mark || s.Count != 3 || b.Down() {
						t.Fatalf("retry: %+v, %v", s, err)
					}
				default:
					// Move the injected clock close to expiry before failing the
					// next periodic attempt, keeping this test independent of
					// the number of one-second retries in a day.
					time.Sleep(time.Second)
					synctest.Wait()
					if b.Down() {
						t.Fatal("halted before cutoff")
					}
					if scenario == "recovered" {
						h.authority.offline = false
					}
					time.Sleep(time.Minute)
					synctest.Wait()
					if b.Down() != (scenario == "stale") {
						t.Fatalf("at cutoff: %s", logs.String())
					}
					if scenario == "stale" {
						if a := b.Launch(nil, false); a.Code == nil || *a.Code != rbrecord.BrokerDown {
							t.Fatal(a)
						}
					}
				}
			})
		})
	}
}

func TestRemoteAnchorCommandSurface(t *testing.T) {
	want := []string{"key", "operator", "register", "reconcile", "release", "lookup", "receipts"}
	if !slices.Equal(operatorCommands, want) {
		t.Fatalf("operator commands: %v", operatorCommands)
	}
	for _, line := range strings.Split(usage, "\n") {
		fields := strings.Fields(line)
		for _, f := range fields {
			if strings.HasPrefix(f, "--") || strings.Contains(f, "restore") || strings.Contains(f, "reanchor") {
				t.Fatalf("unexpected startup control: %s", line)
			}
		}
	}
	for _, args := range [][]string{{"serve", "--accept-restored"}, {"serve", "--reanchor"}, {"restore"}, {"reanchor"}} {
		if code := run(t.Context(), args, new(bytes.Buffer), nil, hostlayout.Layout{}, options{}); code != 2 {
			t.Fatalf("accepted %v", args)
		}
	}
}

// A conflict at startup is final: it is not retried for the whole budget and
// reported as anchor-unavailable.
func TestAwaitAnchorConflictIsFinal(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	calls := 0
	err := awaitAnchor(ctx, func(time.Duration) error {
		calls++
		return fmt.Errorf("%w: accepted=a authority=b", witnessd.ErrAnchorConflict)
	})
	if !errors.Is(err, witnessd.ErrAnchorConflict) || calls != 1 {
		t.Fatalf("awaitAnchor = %v after %d calls, want the conflict after 1", err, calls)
	}
}
