package witnessd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ataniq/internal/peercred"
	"ataniq/internal/renderbroker/ipc"
	"ataniq/internal/renderbroker/rbstate"
)

func brokerDir(t *testing.T) string { return newState(t) }

// The client sends each change of rbstate's write as the request it is:
// genesis, prepare, commit and generation, and the anchor follows the
// witness's last mark.
func TestWitnessClientRoundTrip(t *testing.T) {
	dir := newState(t)
	s := serve(t, dir, Config{})
	anchor := brokerDir(t)
	c := s.client(t, anchor)
	if _, err := c.LoadWitness(); !errors.Is(err, ErrEmpty) {
		t.Fatalf("empty witness: %v", err)
	}
	g := genesis()
	first := summary(0, false)
	ev := registrationEvidence(t, "renv-a", first, "", nil)
	prepared := g.with("renv-a", &rbstate.WitnessEntry{Current: first})
	prepared.last = "2026-12-09T10:00:00Z"
	committed := prepared.with("renv-a", &rbstate.WitnessEntry{Current: marked(first)})
	raisedDoc := committed
	raisedDoc.gen = 2
	global := raisedDoc
	global.audit = 1
	for i, d := range []docOf{g, prepared, committed, raisedDoc, global} {
		if _, err := c.LoadWitness(); err != nil && !errors.Is(err, ErrEmpty) {
			t.Fatal(err)
		}
		var evidence rbstate.Evidence
		switch i {
		case 0:
			evidence.BrokerKey = fixtureKey.public()
		case 1:
			evidence = ev
		}
		if err := c.SaveWitness(d.wire(t), evidence); err != nil {
			t.Fatalf("save %+v: %v", d, err)
		}
	}
	got, err := c.LoadWitness()
	if err != nil || !bytes.Equal(got, global.wire(t)) {
		t.Fatalf("load: %v", err)
	}
	equalKinds(t, dir, MarkGenesis, MarkPrepare, MarkCommit, MarkGeneration, MarkPrepare)
	a, _ := OpenAnchor(anchor)
	m, err := a.Load()
	if err != nil || m.Seq != 5 {
		t.Fatalf("anchor: %+v %v", m, err)
	}
	// A save without a load first reads the witness itself.
	c2 := s.client(t, anchor)
	next := global
	next.audit = 2
	if err := c2.SaveWitness(next.wire(t), rbstate.Evidence{}); err != nil {
		t.Fatal(err)
	}
	// A refused change reaches rbstate as an error and writes nothing.
	back := next
	back.audit = 1
	if err := c2.SaveWitness(back.wire(t), rbstate.Evidence{}); !errors.Is(err, ErrHistory) {
		t.Fatalf("history: %v", err)
	}
	equalKinds(t, dir, MarkGenesis, MarkPrepare, MarkCommit, MarkGeneration, MarkPrepare, MarkPrepare)
}

// A change made on a state the broker did not last read is refused: two
// clients cannot both write from what they read.
func TestWitnessClientConflict(t *testing.T) {
	s := serve(t, newState(t), Config{})
	a := s.client(t, brokerDir(t))
	b := s.client(t, brokerDir(t))
	if err := a.SaveWitness(genesis().wire(t), rbstate.Evidence{BrokerKey: fixtureKey.public()}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.LoadWitness(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.LoadWitness(); err != nil {
		t.Fatal(err)
	}
	one := genesis()
	one.audit = 1
	if err := b.SaveWitness(one.wire(t), rbstate.Evidence{}); err != nil {
		t.Fatal(err)
	}
	two := one
	two.audit = 2
	err := a.SaveWitness(two.wire(t), rbstate.Evidence{})
	var refused *RefusedError
	if !errors.Is(err, ErrConflict) || !errors.As(err, &refused) || refused.Code != CodeConflict {
		t.Fatalf("stale save: %v", err)
	}
	if _, err := a.LoadWitness(); !errors.Is(err, ErrForeign) {
		t.Fatalf("load after a refused save: %v", err)
	}
	if err := a.SaveWitness(two.wire(t), rbstate.Evidence{}); !errors.Is(err, ErrForeign) {
		t.Fatalf("retry after a refused save: %v", err)
	}
}

// Only the broker's account may connect: another peer is closed with
// nothing written, before it is greeted.
func TestWitnessServerPeer(t *testing.T) {
	const broker = 4242
	for _, c := range []struct {
		name  string
		peer  peercred.Reader
		admit bool
	}{
		{"broker", &peercred.Fake{Cred: peercred.Cred{UID: broker}}, true},
		{"another user", &peercred.Fake{Cred: peercred.Cred{UID: broker + 1}}, false},
		{"root", &peercred.Fake{Cred: peercred.Cred{UID: 0}}, false},
		{"unreadable", &peercred.Fake{Err: peercred.ErrNoPidfd}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := newState(t)
			s := serve(t, dir, Config{BrokerUID: broker, Peer: c.peer})
			cl := s.client(t, brokerDir(t))
			err := cl.SaveWitness(genesis().wire(t), rbstate.Evidence{BrokerKey: fixtureKey.public()})
			if c.admit {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil {
				t.Fatal("a peer of another user was served")
			}
			conn := dialRaw(t, s.socket)
			conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			if n, err := conn.Read(make([]byte, 1)); n != 0 || !errors.Is(err, io.EOF) {
				t.Fatalf("a refused peer read %d bytes: %v", n, err)
			}
			s.stop()
			w := openWitness(t, dir)
			if st, err := w.Read(0); err != nil || st.Seq != 0 {
				t.Fatalf("a refused peer wrote: %+v %v", st, err)
			}
		})
	}
	if _, err := NewServer(Config{Witness: &Witness{}, BrokerUID: 0}); err == nil {
		t.Fatal("a server for a root broker")
	}
}

// The client refuses a server whose hello is not the witness account's.
func TestWitnessClientRefusesImpostor(t *testing.T) {
	s := serve(t, newState(t), Config{})
	a, _ := OpenAnchor(brokerDir(t))
	c, err := NewClient(ClientConfig{Socket: s.socket, WitnessUID: uint32(os.Geteuid()) + 1, Anchor: a})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.LoadWitness(); !errors.Is(err, ErrNotWitness) {
		t.Fatalf("impostor: %v", err)
	}
	// A hello sent without credentials is refused as well.
	s.restart(Config{Greet: func(c net.Conn, b []byte) error { _, err := c.Write(b); return err }})
	c, _ = NewClient(ClientConfig{Socket: s.socket, WitnessUID: uint32(os.Geteuid()), Anchor: a})
	if _, err := c.LoadWitness(); err == nil {
		t.Fatal("a hello without credentials was taken")
	}
}

// A frame that is not a request is refused as MALFORMED.
func TestWitnessServerMalformed(t *testing.T) {
	s := serve(t, newState(t), Config{})
	for _, body := range []string{
		`{"format":"render-witness/2","kind":"prepare"}`,
		`{"at":0,"format":"render-witness/2","kind":"read","more":1}`,
		`{"at":-1,"format":"render-witness/2","kind":"read"}`,
		`{"after":0,"format":"render-witness/2","kind":"prepare","witness":"!!"}`,
		`{"format":"render-witness/2", "kind":"read","at":0}`,
		`{"at":0,"format":"render-ipc/1","kind":"read"}`,
		`{"at":0,"format":"render-witness/2","kind":"rewrite"}`,
	} {
		conn := dialRaw(t, s.socket)
		conn.SetDeadline(time.Now().Add(5 * time.Second))
		if _, err := ipc.ReadFrame(conn, maxFrame, 0, 0); err != nil {
			t.Fatal(err)
		}
		if err := ipc.WriteFrame(conn, []byte(body), maxFrame); err != nil {
			t.Fatal(err)
		}
		reply, err := ipc.ReadFrame(conn, maxFrame, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := decodeReply(reply); !errors.Is(err, ErrMalformed) {
			t.Fatalf("%s: %v", body, err)
		}
	}
	s.mu.Lock()
	logged := strings.Join(s.logs, "\n")
	s.mu.Unlock()
	if !strings.Contains(logged, "refused") {
		t.Fatal("no refusal was logged")
	}
}

// A witness restored alone, or replaced, is behind the broker's anchor: the
// client refuses it, so the broker serves nothing; it never takes the older
// history as current.
func TestRestoreWitnessBehindAnchor(t *testing.T) {
	setup := func(t *testing.T) (*served, string, string, string) {
		dir := newState(t)
		s := serve(t, dir, Config{})
		anchor := brokerDir(t)
		c := s.client(t, anchor)
		if err := c.SaveWitness(genesis().wire(t), rbstate.Evidence{BrokerKey: fixtureKey.public()}); err != nil {
			t.Fatal(err)
		}
		s.stop()
		snap := filepath.Join(t.TempDir(), "snap")
		copyTree(t, dir, snap)
		s.start(Config{})
		if _, err := c.LoadWitness(); err != nil {
			t.Fatal(err)
		}
		if err := c.SaveWitness(func() docOf { d := genesis(); d.gen = 2; return d }().wire(t), rbstate.Evidence{}); err != nil {
			t.Fatal(err)
		}
		s.stop()
		return s, dir, snap, anchor
	}
	t.Run("restored", func(t *testing.T) {
		s, dir, snap, anchor := setup(t)
		replaceTree(t, snap, dir)
		s.start(Config{})
		if _, err := s.client(t, anchor).LoadWitness(); !errors.Is(err, ErrBehind) {
			t.Fatalf("restored witness: %v", err)
		}
		if err := s.client(t, anchor).SaveWitness(genesis().wire(t), rbstate.Evidence{BrokerKey: fixtureKey.public()}); !errors.Is(err, ErrBehind) {
			t.Fatalf("save to a restored witness: %v", err)
		}
	})
	t.Run("replaced", func(t *testing.T) {
		s, dir, _, anchor := setup(t)
		os.RemoveAll(dir)
		os.Mkdir(dir, 0o700)
		s.start(Config{})
		c := s.client(t, anchor)
		if _, err := c.LoadWitness(); !errors.Is(err, ErrBehind) {
			t.Fatalf("emptied witness: %v", err)
		}
		other := s.client(t, brokerDir(t))
		if err := other.SaveWitness(genesis().wire(t), rbstate.Evidence{BrokerKey: fixtureKey.public()}); err != nil {
			t.Fatal(err)
		}
		if _, err := other.LoadWitness(); err != nil {
			t.Fatal(err)
		}
		if err := other.SaveWitness(func() docOf { d := genesis(); d.audit = 1; return d }().wire(t), rbstate.Evidence{}); err != nil {
			t.Fatal(err)
		}
		if _, err := c.LoadWitness(); !errors.Is(err, ErrBehind) {
			t.Fatalf("replaced witness at the anchor's sequence: %v", err)
		}
	})
	t.Run("current", func(t *testing.T) {
		s, _, _, anchor := setup(t)
		s.start(Config{})
		if _, err := s.client(t, anchor).LoadWitness(); err != nil {
			t.Fatal(err)
		}
	})
}

// The anchor file is private, canonical and replaced whole.
func TestWitnessAnchorFile(t *testing.T) {
	dir := brokerDir(t)
	a, err := OpenAnchor(dir)
	if err != nil {
		t.Fatal(err)
	}
	if m, err := a.Load(); err != nil || m != (Mark{}) {
		t.Fatalf("no anchor: %+v %v", m, err)
	}
	m := Mark{Seq: 3, Head: hash("mark")}
	if err := a.Save(m); err != nil {
		t.Fatal(err)
	}
	if got, err := a.Load(); err != nil || got != m {
		t.Fatalf("anchor: %+v %v", got, err)
	}
	if err := a.Save(Mark{}); err == nil {
		t.Fatal("saved no mark")
	}
	path := filepath.Join(dir, AnchorName)
	os.WriteFile(path, []byte(`{"format":"render-witness-anchor/1","head":"x","seq":3}`), 0o600)
	if _, err := a.Load(); !errors.Is(err, ErrDamaged) {
		t.Fatalf("damaged anchor: %v", err)
	}
	os.Chmod(path, 0o644)
	if _, err := a.Load(); !errors.Is(err, ErrNotPrivate) {
		t.Fatalf("open anchor: %v", err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("left files: %v", entries)
	}
	if _, err := OpenAnchor("relative"); err == nil {
		t.Fatal("a relative anchor folder")
	}
	open := filepath.Join(t.TempDir(), "open")
	os.Mkdir(open, 0o755)
	if _, err := OpenAnchor(open); !errors.Is(err, ErrNotPrivate) {
		t.Fatalf("open folder: %v", err)
	}
}

func TestWitnessVersionMismatch(t *testing.T) {
	oldRequest := []byte(`{"at":0,"format":"render-witness/1","kind":"read"}`)
	const uid = 1234
	srv, err := NewServer(Config{Witness: &Witness{}, BrokerUID: uid, Peer: &peercred.Fake{Cred: peercred.Cred{UID: uid}},
		Greet: func(c net.Conn, hello []byte) error { _, err := c.Write(hello); return err }})
	if err != nil {
		t.Fatal(err)
	}
	client, server := net.Pipe()
	defer client.Close()
	go srv.ServeConn(context.Background(), server)
	client.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := ipc.ReadFrameBy(client, maxFrame, time.Now().Add(5*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := ipc.WriteFrame(client, oldRequest, maxFrame); err != nil {
		t.Fatal(err)
	}
	reply, err := ipc.ReadFrameBy(client, maxFrame, time.Now().Add(5*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeReply(reply); !errors.Is(err, ErrVersion) {
		t.Fatalf("old request: %v", err)
	}
	if err := checkHello([]byte(`{"format":"render-witness/1","kind":"hello"}`)); !errors.Is(err, ErrVersion) {
		t.Fatalf("old hello: %v", err)
	}
}

func TestWitnessRefusesKeylessJournal(t *testing.T) {
	dir := newState(t)
	w := openWitness(t, dir)
	wire := genesis().wire(t)
	if _, err := w.Genesis(0, wire, fixtureKey.public()); err != nil {
		t.Fatal(err)
	}
	w.Close()
	// Recreate the previous format's genesis, which had no broker_key.
	m := mark{Format: journalFormat, Generation: 1, Kind: MarkGenesis, Seq: 1, Witness: ptr(digest(wire))}
	line, err := m.encode()
	if err != nil {
		t.Fatal(err)
	}
	old := append(line, '\n')
	path := filepath.Join(dir, JournalName)
	if err := os.WriteFile(path, old, 0o600); err != nil {
		t.Fatal(err)
	}
	if w, err := Open(dir); !errors.Is(err, ErrBrokerKey) {
		if w != nil {
			w.Close()
		}
		t.Fatalf("legacy witness: %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, old) {
		t.Fatalf("legacy journal changed: %v", err)
	}
}
