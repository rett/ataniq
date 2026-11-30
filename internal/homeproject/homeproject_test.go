package homeproject

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"testing"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/wire"
)

const testIntent = "0123456789abcdef0123456789abcdef"

// authority is a 64-hex instance authority, as the daemon's identity has.
var authority = func() string {
	sum := sha256.Sum256([]byte("homeproject test instance"))
	return hex.EncodeToString(sum[:])
}()

type fixture struct {
	header   assignment.Header
	project  Project
	signer   assignment.Signer
	verifier assignment.Verifier
	ledger   assignment.Ledger
	events   []assignment.Event
}

// openSSHBlob is the ssh-ed25519 public key blob wire.LoadPublicKey reads.
func openSSHBlob(pub ed25519.PublicKey) []byte {
	var b []byte
	for _, s := range [][]byte{[]byte("ssh-ed25519"), pub} {
		b = binary.BigEndian.AppendUint32(b, uint32(len(s)))
		b = append(b, s...)
	}
	return b
}

func newFixture(t *testing.T, home string) *fixture {
	t.Helper()
	seed := sha256.Sum256([]byte("homeproject test key"))
	priv := ed25519.NewKeyFromSeed(seed[:])
	line := "home ssh-ed25519 " + base64.StdEncoding.EncodeToString(openSSHBlob(priv.Public().(ed25519.PublicKey))) + "\n"
	pin, id, err := wire.LoadPublicKey(line)
	if err != nil {
		t.Fatal(err)
	}
	h := assignment.Header{Authority: home, Store: "home-store", Incarnation: "first", KeyID: id, LedgerID: "ledger-1", Schema: 1}
	s, err := wire.NewSigner(h, priv)
	if err != nil {
		t.Fatal(err)
	}
	v, err := wire.NewVerifier(h, pin)
	if err != nil {
		t.Fatal(err)
	}
	l, err := assignment.NewLedger(h)
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{header: h, signer: s, verifier: v, ledger: l, project: Project{
		Header: h, Key: assignment.Key{Home: home, Project: "p1", Role: "lead"},
		Holder: assignment.Binding{Kind: "managed", ID: "daemon-1", Authority: home, Store: DaemonStore,
			Incarnation: "inc-1", Conversation: "conv-1"},
		Actor: "owner", Authorization: "approval-1",
	}}
}

// apply appends a built event to the fixture's ledger value, as the caller
// does after the witness advance.
func (f *fixture) apply(t *testing.T, e assignment.Event, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	f.ledger, err = assignment.Apply(f.ledger, e)
	if err != nil {
		t.Fatal(err)
	}
	f.events = append(f.events, e)
}

func (f *fixture) enroll(t *testing.T) {
	t.Helper()
	e, err := Seed(f.ledger, f.project, f.signer)
	f.apply(t, e, err)
	for _, r := range f.project.Routes() {
		e, err := ConfirmReceipt(f.ledger, f.project, f.signer, r)
		f.apply(t, e, err)
	}
	e, err = Open(f.ledger, f.project, f.signer)
	f.apply(t, e, err)
}

func (f *fixture) row(t *testing.T) assignment.Row {
	t.Helper()
	r, ok := f.ledger.Row(f.project.Key)
	if !ok {
		t.Fatal("no row")
	}
	return r
}

func is(t *testing.T, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestHomeProject(t *testing.T) {
	t.Run("SeedConfirmOpen", func(t *testing.T) {
		f := newFixture(t, authority)
		f.project.ExtraRoutes = []string{"worker"}

		// Confirm and Open are not available before their predecessors.
		_, err := ConfirmReceipt(f.ledger, f.project, f.signer, Route)
		is(t, err, ErrStep)
		_, err = Open(f.ledger, f.project, f.signer)
		is(t, err, ErrStep)

		e, err := Seed(f.ledger, f.project, f.signer)
		f.apply(t, e, err)
		r := f.row(t)
		if r.Head.Phase != assignment.PhaseCommittedClosed || r.Head.Generation != 1 || r.Head.Revision != 1 || r.Holder != f.project.Holder {
			t.Fatalf("after Seed: %+v", r)
		}
		_, err = Seed(f.ledger, f.project, f.signer)
		is(t, err, ErrApplied)
		other := f.project
		other.Holder.ID = "daemon-2"
		_, err = Seed(f.ledger, other, f.signer)
		is(t, err, ErrStep)

		_, err = Open(f.ledger, f.project, f.signer)
		is(t, err, ErrStep)
		_, err = ConfirmReceipt(f.ledger, f.project, f.signer, "unknown")
		is(t, err, ErrProject)
		e, err = ConfirmReceipt(f.ledger, f.project, f.signer, Route)
		f.apply(t, e, err)
		_, err = ConfirmReceipt(f.ledger, f.project, f.signer, Route)
		is(t, err, ErrApplied)
		_, err = Open(f.ledger, f.project, f.signer)
		is(t, err, ErrStep) // the extra route is not confirmed
		e, err = ConfirmReceipt(f.ledger, f.project, f.signer, "worker")
		f.apply(t, e, err)
		e, err = Open(f.ledger, f.project, f.signer)
		f.apply(t, e, err)
		r = f.row(t)
		if r.Head.Phase != assignment.PhaseConfirmed || r.Head.Generation != 1 || r.Head.TransferID != "" {
			t.Fatalf("after Open: %+v", r.Head)
		}
		_, err = Open(f.ledger, f.project, f.signer)
		is(t, err, ErrApplied)
		_, err = ConfirmReceipt(f.ledger, f.project, f.signer, "worker")
		is(t, err, ErrApplied)

		// The signed events replay under the enrolled key to the same head.
		replayed, err := assignment.Replay(f.header, f.events, f.verifier)
		if err != nil {
			t.Fatal(err)
		}
		if replayed.Checkpoint() != f.ledger.Checkpoint() {
			t.Fatal("replay head differs")
		}

		// Open carries the Seed's authorization.
		g := newFixture(t, authority)
		e, err = Seed(g.ledger, g.project, g.signer)
		g.apply(t, e, err)
		e, err = ConfirmReceipt(g.ledger, g.project, g.signer, Route)
		g.apply(t, e, err)
		g.project.Authorization = "approval-2"
		_, err = Open(g.ledger, g.project, g.signer)
		is(t, err, assignment.ErrEvidence)
	})

	t.Run("HolderManagedNoLaunch", func(t *testing.T) {
		f := newFixture(t, authority)
		for name, mutate := range map[string]func(*assignment.Binding){
			"legacy":      func(b *assignment.Binding) { b.Kind = "legacy" },
			"other-store": func(b *assignment.Binding) { b.Store = "mirror-store" },
			"role-epoch":  func(b *assignment.Binding) { b.RoleEpoch = 3 },
			"intent":      func(b *assignment.Binding) { b.LaunchIntent = testIntent },
			"both":        func(b *assignment.Binding) { b.RoleEpoch, b.LaunchIntent = 3, testIntent },
			"authority":   func(b *assignment.Binding) { b.Authority = "other" },
			"no-id":       func(b *assignment.Binding) { b.ID = "" },
		} {
			p := f.project
			mutate(&p.Holder)
			if _, err := Seed(f.ledger, p, f.signer); !errors.Is(err, ErrHolder) {
				t.Errorf("%s: got %v, want ErrHolder", name, err)
			}
		}
		// The ledger refuses the same candidate on its own, so a hand-built
		// Seed cannot slip launch members past this package.
		scope := assignment.Head{Key: f.project.Key}
		c := f.project.command(assignment.Seed, scope, "seed")
		c.Candidate = f.project.Holder
		c.Candidate.RoleEpoch, c.Candidate.LaunchIntent = 3, testIntent
		c.Evidence = []assignment.Evidence{
			NewEvidence("enrollment", c.Candidate.ID, "verified", scope, "", TransferID),
			NewEvidence("route", Route, "enabled", scope, "", TransferID),
		}
		if _, _, err := assignment.Decide(f.ledger, c); !errors.Is(err, assignment.ErrInvalid) {
			t.Fatalf("ledger accepted launch members: %v", err)
		}

		f.enroll(t)
		h := f.row(t).Holder
		if h.Kind != "managed" || h.Store != "ataniqd" || h.RoleEpoch != 0 || h.LaunchIntent != "" {
			t.Fatalf("holder: %+v", h)
		}
	})

	t.Run("AdmitsLaunchUnderRow", func(t *testing.T) {
		f := newFixture(t, authority)
		launch := assignment.LaunchID{Epoch: 1, Intent: testIntent}
		live := func(r assignment.Row) assignment.LiveFacts {
			return assignment.LiveFacts{
				Activation: true, Session: "s1", BoundSession: "s1",
				Launch: launch, BoundLaunch: launch,
				LaunchKey: r.Head.Key, LaunchGeneration: r.Head.Generation, LaunchBindingID: r.Head.BindingID,
			}
		}
		admit := func(r assignment.Row, l assignment.LiveFacts) error {
			return assignment.Admit(r, r.Head, r.Holder, r.PublicDigest, l)
		}

		e, err := Seed(f.ledger, f.project, f.signer)
		f.apply(t, e, err)
		r := f.row(t)
		if err := admit(r, live(r)); !errors.Is(err, assignment.ReasonPhase) {
			t.Fatalf("committed-closed row admitted: %v", err)
		}
		e, err = ConfirmReceipt(f.ledger, f.project, f.signer, Route)
		f.apply(t, e, err)
		e, err = Open(f.ledger, f.project, f.signer)
		f.apply(t, e, err)
		r = f.row(t)

		if err := admit(r, live(r)); err != nil {
			t.Fatalf("open row refused: %v", err)
		}
		// A relaunch at the same head is admitted for its own launch only.
		relaunch := assignment.LaunchID{Epoch: 2, Intent: "fedcba9876543210fedcba9876543210"}
		l := live(r)
		l.Launch, l.BoundLaunch = relaunch, relaunch
		if err := admit(r, l); err != nil {
			t.Fatalf("relaunch refused: %v", err)
		}
		l.BoundLaunch = launch
		if err := admit(r, l); !errors.Is(err, assignment.ReasonRoleEpoch) {
			t.Fatalf("old launch admitted: %v", err)
		}
		l = live(r)
		l.Launch, l.BoundLaunch = assignment.LaunchID{}, assignment.LaunchID{}
		if err := admit(r, l); !errors.Is(err, assignment.ReasonRoleEpoch) {
			t.Fatalf("launchless request admitted: %v", err)
		}
		l = live(r)
		l.LaunchGeneration++
		if err := admit(r, l); !errors.Is(err, assignment.ReasonLaunchStale) {
			t.Fatalf("launch of another generation admitted: %v", err)
		}
		l = live(r)
		l.LaunchBindingID = "other"
		if err := admit(r, l); !errors.Is(err, assignment.ReasonLaunchStale) {
			t.Fatalf("launch of another binding admitted: %v", err)
		}
		if err := assignment.Admit(r, r.Head, r.Holder, "", live(r)); !errors.Is(err, assignment.ReasonDigest) {
			t.Fatalf("empty digest admitted: %v", err)
		}
	})

	t.Run("MirrorLedgerRefused", func(t *testing.T) {
		// A free-label authority is the mirror's; no builder acts on it.
		m := newFixture(t, "home-ledger-1")
		m.project.Key.Home = "home-ledger-1"
		m.project.Holder.Authority = "home-ledger-1"
		if _, err := Seed(m.ledger, m.project, m.signer); !errors.Is(err, ErrMirror) {
			t.Fatalf("Seed: %v", err)
		}
		if _, err := ConfirmReceipt(m.ledger, m.project, m.signer, Route); !errors.Is(err, ErrMirror) {
			t.Fatalf("ConfirmReceipt: %v", err)
		}
		if _, err := Open(m.ledger, m.project, m.signer); !errors.Is(err, ErrMirror) {
			t.Fatalf("Open: %v", err)
		}

		// The mirror's synthetic key is refused even under a real authority.
		f := newFixture(t, authority)
		p := f.project
		p.Key.Project, p.Key.Role = "mirror-1", "mirror-lead"
		if _, err := Seed(f.ledger, p, f.signer); !errors.Is(err, ErrMirror) {
			t.Fatalf("mirror key: %v", err)
		}

		// A ledger that already holds the mirror's row is refused, so a
		// managed project is never added to a mirror ledger.
		mk := assignment.Key{Home: authority, Project: "mirror-1", Role: "mirror-lead"}
		scope := assignment.Head{Key: mk}
		legacy := assignment.Binding{Kind: "legacy", ID: "mirror-holder", Authority: authority,
			Store: "mirror-store", Incarnation: "mirror-instance", Conversation: "mirror-conversation"}
		c := f.project.command(assignment.Seed, scope, "seed")
		c.TransferID, c.Candidate = "mirror-seed", legacy
		c.Evidence = []assignment.Evidence{
			NewEvidence("enrollment", legacy.ID, "verified", scope, "", "mirror-seed"),
			NewEvidence("route", Route, "enabled", scope, "", "mirror-seed"),
		}
		e, _, err := assignment.Decide(f.ledger, c)
		if err != nil || e == nil {
			t.Fatal(err)
		}
		body, err := e.SigningBytes()
		if err != nil {
			t.Fatal(err)
		}
		if e.Signature, err = f.signer.Sign(f.header, body); err != nil {
			t.Fatal(err)
		}
		f.apply(t, *e, nil)
		if _, err := Seed(f.ledger, f.project, f.signer); !errors.Is(err, ErrMirror) {
			t.Fatalf("ledger with mirror row: %v", err)
		}

		// A project that does not match its ledger is refused too.
		g := newFixture(t, authority)
		g.project.Header.LedgerID = "ledger-2"
		if _, err := Seed(g.ledger, g.project, g.signer); !errors.Is(err, ErrProject) {
			t.Fatalf("other ledger: %v", err)
		}
	})
}
