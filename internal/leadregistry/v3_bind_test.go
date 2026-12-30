package leadregistry

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/assignment/wire"
	"ataniq/internal/leadrole"
)

func hex64(seed string) string { return strings.Repeat(seed, 64/len(seed)) }

// v3Profile is the profile a role of the tests is defined with. A
// coordinator's is the one the golden journal (testdata/v3-base) holds, which
// the older code filled in.
func v3Profile(role leadrole.Role) Requested {
	if role.Kind() == leadrole.KindCoordinator {
		return olderCoordProfile()
	}
	return goodProfile()
}

// v3LaunchProfile is the profile whose digest the home signs into the launch
// record of role. The registry takes the digest from the record and does not
// compare it with the defined profile; the golden journal holds the digest of
// the empty profile for a coordinator, and keeps it.
func v3LaunchProfile(role leadrole.Role) Requested {
	if role.Kind() == leadrole.KindCoordinator {
		return Requested{}
	}
	return goodProfile()
}

// assignment is what the daemon read of the home's row of project, at the
// ledger sequence and head revision given.
func (g *v3Rig) assignment(project string, ledgerSeq, revision uint64) Assignment {
	key := assignment.Key{Home: g.id.Authority, Project: project, Role: "lead"}
	return Assignment{
		Head: assignment.Head{BindingID: "bind-" + project, Generation: 1, Key: key,
			Phase: assignment.PhaseConfirmed, Revision: revision},
		Ledger:       LedgerRef{Digest: hex64("9a8b7c6d"), LedgerID: v3Ledger, Sequence: ledgerSeq},
		PublicDigest: hex64("1d2c3b4a"),
	}
}

// define defines role, run by ataniq, with the row of its project at ledger
// sequence 5 and head revision 1.
func (g *v3Rig) define(role leadrole.Role) Entry {
	g.t.Helper()
	e, err := g.r.DefineBound(role, ManagerAtaniq, v3Profile(role), g.assignment(role.Project(), 5, 1))
	if err != nil {
		g.t.Fatalf("DefineBound(%s): %v", role, err)
	}
	return e
}

// intentOf is the launch intent of the tests for a launch of role at epoch.
func intentOf(role leadrole.Role, epoch uint64) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s#%d", role, epoch)))
	return hex.EncodeToString(sum[:16])
}

// bindSpec says what a binding holds beyond the defaults.
type bindSpec struct {
	role       leadrole.Role
	seq, epoch uint64
	supersedes *launchrec.Supersedes
	parent     *launchrec.Parent
	mod        func(*launchrec.Record)
}

// record builds the unsigned record the home would issue for the spec, with
// its unit derived after mod has run.
func (g *v3Rig) record(s bindSpec) launchrec.Record {
	g.t.Helper()
	key := assignment.Key{Home: g.id.Authority, Project: s.role.Project(), Role: "lead"}
	r := launchrec.Record{
		Schema:       launchrec.Schema,
		Sequence:     s.seq,
		PreviousHash: hex64("00112233"),
		LogID:        v3Log,
		Ledger:       launchrec.LedgerRef{Digest: hex64("9a8b7c6d"), LedgerID: v3Ledger, Sequence: 5},
		Key:          key,
		Head: assignment.Head{BindingID: "bind-" + s.role.Project(), Generation: 1, Key: key,
			Phase: assignment.PhaseConfirmed, Revision: 1},
		PublicDigest: hex64("1d2c3b4a"),
		Holder: launchrec.Holder{Authority: g.id.Authority, BindingID: "bind-" + s.role.Project(),
			Incarnation: g.id.Incarnation, Store: launchrec.DaemonStore},
		Role:               s.role.String(),
		RoleEpoch:          s.epoch,
		LaunchIntent:       intentOf(s.role, s.epoch),
		Parent:             s.parent,
		ProfileDigest:      v3LaunchProfile(s.role).Digest(),
		BootID:             v3BootA,
		IssuedBoottimeNS:   1_000_000_000_000 + s.seq*1_000_000,
		NotAfterBoottimeNS: 1_000_000_000_000 + s.seq*1_000_000 + launchrec.StartWindowNS,
		Supersedes:         s.supersedes,
		Session:            launchrec.Session{Fence: 7, SessionKeyID: wire.KeyID(v3OtherKey().Public().(ed25519.PublicKey)), WitnessRevision: 12},
		WitnessView:        launchrec.WitnessView{FreshReceiptDigest: hex64("0e1f2a3b"), SentBoottimeNS: 999_000_000_000, SentRealtimeNS: 1_795_000_000_000_000_000},
		ActivationDigest:   hex64("44556677"),
		RequestID:          intentOf(s.role, s.epoch+100),
		RequestDigest:      hex64("f1e2d3c4"),
	}
	if s.mod != nil {
		s.mod(&r)
	}
	return g.withUnit(r)
}

func (g *v3Rig) withUnit(r launchrec.Record) launchrec.Record {
	g.t.Helper()
	u, err := launchrec.DeriveUnit(r)
	if err != nil {
		g.t.Fatalf("DeriveUnit: %v", err)
	}
	r.Unit = u
	return r
}

// seal signs r with the home key.
func (g *v3Rig) seal(r launchrec.Record) []byte { return g.sealWith(v3HomeKey(), r) }

func (g *v3Rig) sealWith(key ed25519.PrivateKey, r launchrec.Record) []byte {
	g.t.Helper()
	line, err := launchrec.Seal(key, r)
	if err != nil {
		g.t.Fatalf("Seal: %v", err)
	}
	return line
}

// signAsIs signs r even though its unit does not derive from its tuple, which
// Seal refuses: the line of a home that is not honest.
func (g *v3Rig) signAsIs(r launchrec.Record) []byte {
	g.t.Helper()
	msg, err := launchrec.SigningBytes(r)
	if err != nil {
		g.t.Fatalf("SigningBytes: %v", err)
	}
	sig, err := wire.SignNamespace(v3HomeKey(), launchrec.Namespace, msg)
	if err != nil {
		g.t.Fatal(err)
	}
	r.Signature = sig
	line, err := launchrec.Encode(r)
	if err != nil {
		g.t.Fatalf("Encode: %v", err)
	}
	return line
}

// next is the binding the home would issue for role now: the next sequence and
// the next role epoch, superseding the role's current launch and, for a
// coordinator, under its lead's current launch. mods change the record before
// its unit is derived.
func (g *v3Rig) next(role leadrole.Role, mods ...func(*launchrec.Record)) []byte {
	g.t.Helper()
	return g.seal(g.nextRecord(role, mods...))
}

func (g *v3Rig) nextRecord(role leadrole.Role, mods ...func(*launchrec.Record)) launchrec.Record {
	g.t.Helper()
	head, err := g.r.LaunchHead()
	if err != nil {
		g.t.Fatal(err)
	}
	s := bindSpec{role: role, seq: head + 1, epoch: 1}
	if e, err := g.r.Get(role); err == nil {
		s.epoch = e.Epoch + 1
		if in := e.Intent; in != nil {
			s.supersedes = &launchrec.Supersedes{RoleEpoch: in.Epoch, LaunchIntent: in.ID, Outcome: string(in.Outcome)}
		}
	}
	if role.Kind() == leadrole.KindCoordinator {
		if lead, err := g.r.Get(role.Parent()); err == nil && lead.Intent != nil {
			s.parent = &launchrec.Parent{RoleEpoch: lead.Intent.Epoch, LaunchIntent: lead.Intent.ID}
		}
	}
	s.mod = func(r *launchrec.Record) {
		for _, m := range mods {
			m(r)
		}
	}
	return g.record(s)
}

// launch records the next binding of role and returns its intent.
func (g *v3Rig) launch(role leadrole.Role, mods ...func(*launchrec.Record)) Intent {
	g.t.Helper()
	in, err := g.r.BeginLaunchBound(role, g.next(role, mods...))
	if err != nil {
		g.t.Fatalf("BeginLaunchBound(%s): %v", role, err)
	}
	return in
}

// outcome records the outcome of the intent, with the reason.
func (g *v3Rig) outcome(role leadrole.Role, in Intent, o Outcome, reason OutcomeReason) Entry {
	g.t.Helper()
	e, err := g.r.RecordOutcomeWith(role, in.ID, in.Epoch, o, UnitEvidence{}, OutcomeOptions{Reason: reason})
	if err != nil {
		g.t.Fatalf("RecordOutcomeWith(%s, %s): %v", role, o, err)
	}
	return e
}

// size is the size of the journal.
func (g *v3Rig) size() int64 { return int64(len(g.journal())) }

// journalPlus is the journal with extra lines appended.
func (g *v3Rig) journalPlus(extra ...[]byte) []byte {
	g.t.Helper()
	b := g.journal()
	for _, l := range extra {
		b = append(b, l...)
	}
	return b
}

// craft builds a line with a valid chain that follows the whole journal.
func (g *v3Rig) craft(kind string, role leadrole.Role, body any) []byte {
	g.t.Helper()
	lines := journalLines(g.journal())
	return craftIn(g.t, true, lines, len(lines), uint64(len(lines)), kind, role, body)
}

// craftBegin builds the launch-begin line of role for the binding, with the
// members the registry would derive from it, after the whole journal.
func (g *v3Rig) craftBegin(role leadrole.Role, binding []byte) []byte {
	g.t.Helper()
	rec, err := launchrec.Decode(binding)
	if err != nil {
		g.t.Fatalf("Decode: %v", err)
	}
	return g.craft(kindLaunchBegin, role, newBoundBegin(role, rec, binding))
}

// wantCorrupt fails the test unless err is a corrupt journal at line.
func wantCorrupt(t testing.TB, err error, line int, what string) {
	t.Helper()
	var ce *CorruptError
	if !errors.As(err, &ce) || ce.Line != line {
		t.Fatalf("%s: %v, want corrupt at line %d", what, err, line)
	}
}

// refusedBoth checks that the binding is refused when written (with want, and
// nothing is written) and when found in a journal (corrupt at the next line).
func (g *v3Rig) refusedBoth(what string, role leadrole.Role, binding []byte, want ...error) {
	g.t.Helper()
	before := g.size()
	_, err := g.r.BeginLaunchBound(role, binding)
	if err == nil || !errors.Is(err, ErrBindingRefused) && !errors.Is(err, ErrLaunchPending) && !errors.Is(err, ErrLaunchNoParent) && !errors.Is(err, ErrNoRole) {
		g.t.Fatalf("%s: written: %v", what, err)
	}
	for _, w := range want {
		if w != nil && !errors.Is(err, w) {
			g.t.Fatalf("%s: written: %v, want %v", what, err, w)
		}
	}
	if g.size() != before {
		g.t.Fatalf("%s: a refused binding wrote", what)
	}
	n := len(journalLines(g.journal()))
	if _, derr := launchrec.Decode(binding); derr != nil {
		return // a line that does not decode cannot be embedded
	}
	err = g.tryOpen(g.journalPlus(g.craftBegin(role, binding)))
	wantCorrupt(g.t, err, n+1, what+": replayed")
}

func mustReadJournal(t testing.TB, dir string) []byte {
	t.Helper()
	b, _ := fileState(t, dir)
	return b
}
