//go:build linux

package serve

import (
	"encoding/hex"
	"errors"
	"net"
	"strings"
	"testing"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/peercred"
	"ataniq/internal/terminalconsole/sessionpane"
)

// The holder's side of the daemon's view relay (N4 J6): the enrolled daemon
// registers a bound viewer ticket for one desk view stream, attaches with a
// bound Hello, relays, and detaches when the desk side ends. A reconnect is a
// new ticket for a new desk connection and a fresh snapshot.
func TestN4ViewRelay(t *testing.T) {
	t.Run("FreshSnapshotAfterReconnect", testRelayFreshSnapshotAfterReconnect)
	t.Run("ViewRelayNoInput", testRelayViewerNoInput)
	t.Run("DetachFreesViewerAtOnce", testRelayDetachFreesViewer)
	t.Run("SecondViewerBusy", testRelaySecondViewerBusy)
}

// newManagedEcho is newManaged with an agent that reports every byte it
// reads on its screen ("RX:" and the hex), so that input reaching it shows,
// and so that a test can make output with no viewer attached.
func newManagedEcho(t *testing.T) *mrig {
	t.Helper()
	tr := newTree(t, testPeer())
	m := &mrig{t: t, tree: tr, peers: &testPeers{}}
	m.peers.set(func(f *peercred.Fake) { f.Cred = m.daemon() })
	cfg, spec := preStartConfig(t)
	m.rig = &rig{secret: cf01Secret(), binding: cf01Binding(), spec: spec, want: cfg.Launch, dnonce: []byte("AB0123456789AB0123456789AB012345")}
	m.rig.e = newEnv(t, "raw; say READY; echo", func(o *envOpts) {
		o.cfg = func(c *Config) {
			c.Launch, c.holderHello = cfg.Launch, cfg.holderHello
			c.LaunchAuth = &LaunchAuth{Binding: m.binding, Secret: append([]byte(nil), m.secret...), Nonce: &seqReader{next: 0x80}}
			c.Dir, c.DaemonLock = "", ""
			c.Enrolled = &Enrolled{LaunchDir: tr.launch}
			c.Peers = m.peers
			c.PeerCred = func(*net.UnixConn) (PeerCred, error) {
				t.Error("a managed holder read the scratch peer credentials")
				return PeerCred{}, errors.New("unused")
			}
			c.PidfdPID = func(int) (int, error) {
				t.Error("a managed holder read a pidfd's pid by the scratch rule")
				return 0, errors.New("unused")
			}
		}
	})
	waitScreen(t, m.e.sess, "READY")
	return m
}

// relayAttach registers a bound viewer ticket for the desk connection dc and
// attaches with it, as the relay does; it returns the connection once the
// first snapshot has come.
func (m *mrig) relayAttach(dc string) *pipe {
	m.t.Helper()
	return m.attachBound(m.issue(dc), m.bindFor(dc))
}

// untilOutput reads the holder's frames on c until an Output frame carries
// want, and fails on a notice or the end.
func untilOutput(t *testing.T, c net.Conn, want string) {
	t.Helper()
	rd := wire.NewReader(c, wire.ToClient)
	var got []byte
	for !strings.Contains(string(got), want) {
		f, err := rd.Next()
		if err != nil {
			t.Fatalf("the viewer's stream ended before %q: %v", want, err)
		}
		if f.Type == wire.TypeOutput {
			_, data, err := wire.DecodeOutput(f.Payload)
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, data...)
		}
	}
}

func rxHex(s string) string { return "RX:" + hex.EncodeToString([]byte(s)) }

func testRelayFreshSnapshotAfterReconnect(t *testing.T) {
	m := newManagedEcho(t)
	s := m.e.srv
	dcA, dcB := deskHash("view stream A"), deskHash("view stream B")
	a := m.relayAttach(dcA)
	m.e.sess.Input([]byte("one"))
	untilOutput(t, a.client, rxHex("one"))
	// The desk side of A ends: the relay detaches, and the holder lets A go.
	if err := wire.Write(a.client, wire.ToHolder, wire.TypeDetach, nil); err != nil {
		t.Fatal(err)
	}
	mustEnd(t, a)
	waitClosed(t, a.done, "the end of A's connection")
	if v, _ := viewerNow(s); v != nil {
		t.Fatal("the viewer place is taken after A's Detach")
	}
	// Output while no viewer is attached.
	m.e.sess.Input([]byte("two"))
	waitRX(t, m.e.sess, "onetwo")
	// B's ticket registers with no busy, and B's first frames are the
	// Welcome and then a snapshot that holds what was written meanwhile.
	tk := m.issue(dcB)
	b := m.attach(m.daemon())
	if err := wire.Write(b.client, wire.ToHolder, wire.TypeHello, helloFor(t, tk, ptr(m.bindFor(dcB)))); err != nil {
		t.Fatal(err)
	}
	rd := wire.NewReader(b.client, wire.ToClient)
	f, err := rd.Next()
	if err != nil || f.Type != wire.TypeWelcome {
		t.Fatalf("B's first frame %q, %v; want the Welcome", wire.TypeName(f.Type), err)
	}
	for {
		f, err = rd.Next()
		if err != nil {
			t.Fatal(err)
		}
		if f.Type == wire.TypeOutput || f.Type == wire.TypeCheck || f.Type == wire.TypeNotice {
			t.Fatalf("B got %s before its snapshot", wire.TypeName(f.Type))
		}
		if f.Type == wire.TypeSnapshot {
			break
		}
	}
	_, snap, err := wire.DecodeSnapshot(f.Payload)
	if err != nil {
		t.Fatal(err)
	}
	cols, rows := m.e.sess.Size()
	p := sessionpane.New(cols, rows, sessionpane.Options{})
	defer p.Close()
	if err := p.Restore(snap); err != nil {
		t.Fatal(err)
	}
	if got := string(rxBytes(paneText(p))); got != "onetwo" {
		t.Fatalf("B's snapshot shows %q, want what A saw and what came after it", got)
	}
}

func ptr[T any](v T) *T { return &v }

func testRelayViewerNoInput(t *testing.T) {
	m := newManagedEcho(t)
	v := m.relayAttach(deskHash("view stream"))
	paste, err := wire.EncodePaste("y")
	if err != nil {
		t.Fatal(err)
	}
	resize, err := wire.EncodeResize(wire.Size{Columns: 120, Rows: 40})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []struct {
		typ byte
		p   []byte
	}{{wire.TypeInput, []byte("x")}, {wire.TypePaste, paste}, {wire.TypeResize, resize}} {
		if err := wire.Write(v.client, wire.ToHolder, f.typ, f.p); err != nil {
			t.Fatal(err)
		}
	}
	rd := wire.NewReader(v.client, wire.ToClient)
	for n := 0; n < 3; {
		f, err := rd.Next()
		if err != nil {
			t.Fatalf("after %d notices: %v", n, err)
		}
		if f.Type != wire.TypeNotice {
			continue
		}
		if no, err := wire.DecodeNotice(f.Payload); err != nil || no.Reason != wire.ReasonViewerInputRefused {
			t.Fatalf("notice %+v, %v", no, err)
		}
		n++
	}
	m.e.waitCount(cntViewerInput, 3)
	if cols, rows := m.e.sess.Size(); cols != 100 || rows != 30 {
		t.Errorf("the viewer's resize changed the session to %dx%d", cols, rows)
	}
	if got := rxBytes(screenText(m.e.sess)); len(got) != 0 {
		t.Fatalf("the agent received %q from the relayed viewer", got)
	}
}

func testRelayDetachFreesViewer(t *testing.T) {
	m := newManagedEcho(t)
	s := m.e.srv
	v := m.relayAttach(deskHash("view stream"))
	if c, _ := viewerNow(s); c == nil || m.tickets() != 0 {
		t.Fatal("the attached viewer does not hold the place, or its ticket is still listed")
	}
	if err := wire.Write(v.client, wire.ToHolder, wire.TypeDetach, nil); err != nil {
		t.Fatal(err)
	}
	// The holder takes the viewer out before it closes the connection: by
	// the time the end comes, the place and the ticket list are free.
	mustEnd(t, v)
	if c, n := viewerNow(s); c != nil || n != 0 || m.tickets() != 0 {
		t.Fatalf("after the Detach: viewer %v, %d clients, %d tickets", c != nil, n, m.tickets())
	}
	waitClosed(t, v.done, "the end of the connection")
	// The place takes the next relay's ticket at once.
	m.relayAttach(deskHash("next view stream"))
}

func testRelaySecondViewerBusy(t *testing.T) {
	m := newManagedEcho(t)
	v := m.relayAttach(deskHash("view stream A"))
	b := m.bindFor(deskHash("view stream B"))
	before := registry(m.e.srv)
	resp := m.ask(encodeRequest(t, ticketRequest(t, wire.RoleViewer, &b)))
	mustRefuse(t, m.e.srv, before, resp, wire.CodeBusy, "a ticket for a second view stream")
	// The attached viewer keeps streaming.
	m.e.sess.Input([]byte("still"))
	untilOutput(t, v.client, rxHex("still"))
	if c, _ := viewerNow(m.e.srv); c == nil {
		t.Fatal("the attached viewer lost its place")
	}
}
