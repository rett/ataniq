package launcher

import (
	"crypto/ed25519"
	"strings"
	"testing"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	awire "ataniq/internal/assignment/wire"
)

// recOpts shapes the record a test seals. The zero value is the first launch of
// the lead of the fixture project, issued a moment ago in the current boot.
type recOpts struct {
	role     string
	epoch    uint64
	intent   byte
	parent   *launchrec.Parent
	noDecide bool
	key      ed25519.PrivateKey
	boot     string
	logID    string
	incarn   string
	authSeed string
	issued   uint64
	mutate   func(*launchrec.Record)
	// act shapes the activation record the line binds: its digest is the
	// fixture record's. The zero value is the fixture's record of epoch 1.
	act actSpec
	// raw skips the unit derivation of Seal's checks: the unit as mutate leaves it.
	raw bool
}

func hexOf(c byte, n int) string { return strings.Repeat(string(rune(c)), n) }

// testRecord builds the sealed line of a launch (without its LF) and its record.
func testRecord(t testing.TB, o recOpts) (string, launchrec.Record) {
	t.Helper()
	if o.role == "" {
		o.role = "p/lead"
	}
	if o.epoch == 0 {
		o.epoch = 1
	}
	if o.intent == 0 {
		o.intent = 'a'
	}
	if o.key == nil {
		o.key = testKey()
	}
	if o.boot == "" {
		o.boot = bootA
	}
	if o.logID == "" {
		o.logID = tLogID
	}
	if o.incarn == "" {
		o.incarn = tIncarnation
	}
	if o.issued == 0 {
		o.issued = 1_000_000_000_000
	}
	auth := tAuthority
	key := assignment.Key{Home: auth, Project: "p", Role: "lead"}
	r := launchrec.Record{
		Schema: launchrec.Schema, Sequence: 1, PreviousHash: hexOf('0', 64), LogID: o.logID,
		Ledger:       launchrec.LedgerRef{Digest: hexOf('9', 64), LedgerID: hexOf('e', 32), Sequence: 5},
		Key:          key,
		Head:         assignment.Head{BindingID: "bind-p-1", Generation: 4, Key: key, Phase: assignment.PhaseConfirmed, Revision: 9},
		PublicDigest: hexOf('1', 64),
		Holder:       launchrec.Holder{Authority: auth, BindingID: "bind-p-1", Incarnation: o.incarn, Store: launchrec.DaemonStore},
		Role:         o.role, RoleEpoch: o.epoch, LaunchIntent: hexOf(o.intent, 32), Parent: o.parent,
		ProfileDigest: hexOf('b', 64), BootID: o.boot,
		IssuedBoottimeNS: o.issued, NotAfterBoottimeNS: o.issued + launchrec.StartWindowNS,
		Session:          launchrec.Session{Fence: 7, SessionKeyID: awire.KeyID(otherTestKey().Public().(ed25519.PublicKey)), WitnessRevision: 12},
		WitnessView:      launchrec.WitnessView{FreshReceiptDigest: hexOf('0', 64), SentBoottimeNS: 999_000_000_000, SentRealtimeNS: 1_795_000_000_000_000_000},
		ActivationDigest: makeActivation(t, o.act).digest, RequestID: hexOf('a', 31) + string(rune('0'+o.epoch%10)), RequestDigest: hexOf('f', 64),
	}
	if !o.noDecide && o.role == "p/lead" {
		r.Decision = &launchrec.Decision{CardID: "cc-20261128-0001", CardSHA256: hexOf('5', 64), DecidedAt: "2026-11-28T10:45:01Z", Kind: launchrec.DecisionKindSeatStart}
	}
	u, err := launchrec.DeriveUnit(r)
	if err != nil {
		t.Fatal(err)
	}
	r.Unit = u
	if o.mutate != nil {
		o.mutate(&r)
	}
	var line []byte
	if o.raw {
		r.Signature = ""
		msg, err := launchrec.SigningBytes(r)
		if err != nil {
			t.Fatal(err)
		}
		sig, err := awire.SignNamespace(o.key, launchrec.Namespace, msg)
		if err != nil {
			t.Fatal(err)
		}
		r.Signature = sig
		line, err = launchrec.Encode(r)
		if err != nil {
			t.Fatal(err)
		}
	} else {
		line, err = launchrec.Seal(o.key, r)
		if err != nil {
			t.Fatal(err)
		}
	}
	return strings.TrimSuffix(string(line), "\n"), r
}

// leadParent is the parent member a coordinator of the lead of epoch 1 and
// intent 'a' carries.
func leadParent() *launchrec.Parent {
	return &launchrec.Parent{LaunchIntent: hexOf('a', 32), RoleEpoch: 1}
}
