package homewitness

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/assignment"
	"ataniq/internal/checkpoint"
	"ataniq/internal/homeclient"
	"ataniq/internal/homegate"
)

// The made-up values of the fixture: every key, slot, ledger, boot and nonce
// is obvious test bytes.
const (
	tWitness     = "hw-test-slot-witness"
	tAuthority   = "hw-test-slot-authority"
	tStore       = "hw-test-slot-store"
	tIncarnation = "hw-test-incarnation"
	tLedgerID    = "hw-test-ledger-id"
	tBoot        = "hw-test-boot-one"
	tOtherBoot   = "hw-test-boot-two"
)

func testKey(label string) ed25519.PrivateKey {
	seed := sha256.Sum256([]byte("homewitness test key " + label))
	return ed25519.NewKeyFromSeed(seed[:])
}
func pubOf(k ed25519.PrivateKey) ed25519.PublicKey { return k.Public().(ed25519.PublicKey) }
func testID(label string) checkpoint.ID            { return sha256.Sum256([]byte("homewitness test " + label)) }

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// recorder keeps every refusal a case saw and every text a peer chose in it,
// so that RefusalNamesNoPeerText can hold one against the other.
type recorder struct {
	errs  []error
	codes []Code
	peer  []string
}

func (r *recorder) forbid(texts ...string) {
	for _, s := range texts {
		if s != "" {
			r.peer = append(r.peer, s)
		}
	}
}

// world is a checkpoint.Memory witness with one slot, enrolled and claimed in
// the new form with a boot, and the home's session client.
type world struct {
	t        *testing.T
	rec      *recorder
	ctx      context.Context
	mem      *checkpoint.Memory
	witness  ed25519.PrivateKey
	home     ed25519.PrivateKey
	session  ed25519.PrivateKey
	slot     checkpoint.Slot
	ledger   homegate.Ledger
	state    checkpoint.State // the slot's state after the claim
	client   checkpoint.SessionClient
	homeKeys []string
}

// newWorld claims the slot with boot; an empty boot makes the older claim form,
// which signs no boot.
func newWorld(t *testing.T, rec *recorder, boot string) *world {
	t.Helper()
	w := &world{
		t: t, rec: rec, ctx: t.Context(), witness: testKey("witness"), home: testKey("home"), session: testKey("session"),
		slot:   checkpoint.Slot{Witness: tWitness, Authority: tAuthority, Store: tStore},
		ledger: homegate.Ledger{Authority: tAuthority, Store: tStore, Incarnation: tIncarnation, LedgerID: tLedgerID},
	}
	var err error
	w.mem, err = checkpoint.NewMemory(tWitness, 1, w.witness)
	must(t, err)
	homeID, err := checkpoint.KeyID(pubOf(w.home))
	must(t, err)
	header := assignment.Header{Schema: 1, Authority: tAuthority, Store: tStore, LedgerID: tLedgerID, Incarnation: tIncarnation, KeyID: homeID}
	raw, err := header.Bytes()
	must(t, err)
	e := checkpoint.Enrollment{ID: testID("enroll"), Slot: w.slot, HeaderBytes: raw, HomePublicKey: pubOf(w.home)}
	e.ProofOfPossession, err = checkpoint.ProveEnrollment(w.home, e)
	must(t, err)
	must(t, w.mem.Grant(w.slot, pubOf(w.home), true))
	r, err := w.mem.Administration().Enroll(w.ctx, e)
	must(t, err)
	a, err := checkpoint.VerifyReceipt(pubOf(w.witness), r)
	must(t, err)
	w.client = w.connect(w.session)
	claim := checkpoint.Claim{Mutation: checkpoint.Mutation{ID: testID("claim"), Expected: a.State}, NewSessionPublicKey: pubOf(w.session)}
	if boot != "" {
		claim.BootID = boot
		claim.Launch = &checkpoint.LaunchHead{LogID: "hw-test-launch-log", Sequence: 1, ChainHash: strings.Repeat("ab", 32)}
	}
	r, err = w.client.Claim(w.ctx, claim)
	must(t, err)
	a, err = checkpoint.VerifyReceipt(pubOf(w.witness), r)
	must(t, err)
	w.state = a.State
	witnessID, err := checkpoint.KeyID(pubOf(w.witness))
	must(t, err)
	rec.forbid(tWitness, tAuthority, tStore, tIncarnation, tLedgerID, tBoot, tOtherBoot, w.state.SessionKeyID, homeID, witnessID)
	return w
}

func (w *world) connect(session ed25519.PrivateKey) checkpoint.SessionClient {
	w.t.Helper()
	c, err := w.mem.Connect(w.slot, w.home, session, pubOf(w.witness))
	must(w.t, err)
	sc, ok := c.(checkpoint.SessionClient)
	if !ok {
		w.t.Fatal("the memory client is not a session client")
	}
	return sc
}

// pin is the pin of the world as the daemon's config holds it.
func (w *world) pin() Pin {
	return Pin{Key: pubOf(w.witness), Slot: w.slot, SlotEpoch: w.state.Epoch, Ledger: w.ledger, HomeKey: pubOf(w.home)}
}

func (w *world) verifier(p Pin) *Verifier {
	w.t.Helper()
	v, err := New(p)
	must(w.t, err)
	return v
}

// readBy makes a session read by the client with the challenge and returns
// its receipt's text. An inhibited witness's read is returned too.
func (w *world) readBy(c checkpoint.SessionClient, ch checkpoint.ID) string {
	w.t.Helper()
	v, err := c.SessionRead(w.ctx, checkpoint.ReadRequest{Slot: w.slot, Challenge: ch})
	if err != nil && !errors.Is(err, checkpoint.ErrUnavailable) {
		w.t.Fatal(err)
	}
	text := checkpoint.ReceiptText(v.Fresh)
	w.rec.forbid(text, hex.EncodeToString(ch[:]))
	return text
}

func (w *world) read(ch checkpoint.ID) string { w.t.Helper(); return w.readBy(w.client, ch) }

// view is an active view of the receipt text, on the claim's boot.
func view(text string, bound bool) homegate.WitnessView {
	return homegate.WitnessView{State: checkpoint.Active, FreshReceipt: text, SentBoottimeNS: 1_000, BootID: tBoot, NonceBound: bound}
}

// forged is the input of a session-read receipt the test signs with the
// witness key itself, for the views no witness would sign.
type forged struct {
	state     checkpoint.State
	challenge checkpoint.ID
	session   string
	renewed   bool
	boot      string
}

// forge returns the forger's default: the current session's renewed read on
// the claim's boot.
func (w *world) forge() forged {
	return forged{state: w.state, challenge: testID("forged"), session: w.state.SessionKeyID, renewed: true, boot: tBoot}
}

func (w *world) sign(f forged) string {
	w.t.Helper()
	keyID, err := checkpoint.KeyID(pubOf(w.witness))
	must(w.t, err)
	body, err := checkpoint.EncodeSlotView(checkpoint.SlotViewInput{
		Operation: checkpoint.OpSessionRead, KeyID: keyID, Challenge: f.challenge, Guard: "ready", Current: f.state,
		Session: f.session, Renewed: f.renewed, Control: &checkpoint.Control{BootID: f.boot},
	})
	must(w.t, err)
	sig, err := checkpoint.Sign(checkpoint.WitnessNamespace, w.witness, body)
	must(w.t, err)
	text := checkpoint.ReceiptText(checkpoint.Receipt{Body: body, Signature: sig})
	w.rec.forbid(text, hex.EncodeToString(f.challenge[:]))
	return text
}

// wantCode says that err is the refusal of code and records it.
func wantCode(t *testing.T, rec *recorder, what string, got homeclient.WitnessSession, err error, code Code) {
	t.Helper()
	var r *Refusal
	if !errors.As(err, &r) || r.Code != code {
		t.Errorf("%s: got %v, want %s", what, err, code)
		return
	}
	if got != (homeclient.WitnessSession{}) {
		t.Errorf("%s: a refusal returned a session", what)
	}
	rec.errs = append(rec.errs, err)
	if !slices.Contains(rec.codes, code) {
		rec.codes = append(rec.codes, code)
	}
}
