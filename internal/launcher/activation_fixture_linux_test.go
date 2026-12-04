package launcher

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"sync"
	"testing"

	"ataniq/internal/activation"
	awire "ataniq/internal/assignment/wire"
)

// The activation fixture: a managed activation record built from the values of
// the test host, encoded and signed with a fixed test seed, with a pin line that
// names the seed's public key, and turned into the State the launcher's reader
// returns by the package's own Verify. Every value is made up; the seeds are
// test values that no key of anyone uses.

// testSelfSHA is the hash the fixture's record names for the launcher and the
// rig gives as Config.SelfSHA256: the bytes of no real executable.
var testSelfSHA = sum([]byte("launcher bytes"))

// activationKey is the fixture signer, and otherActivationKey a second one.
func activationKey() ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed([]byte("launcher fixture act key, test!!"))
}

func otherActivationKey() ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed([]byte("another fixture act key, test!!!"))
}

// pinLineFor is the pin file for pub: one key line, the one namespace.
func pinLineFor(pub ed25519.PublicKey) []byte {
	return []byte("test namespaces=\"" + activation.Namespace + "\" " + sshLine(pub) + "\n")
}

// fromFiles is the reader's work on three byte strings: Verify, then a Valid
// state with the Verified or an Invalid one with the error.
func fromFiles(file []byte, sig string, pin []byte) activation.State {
	v, err := activation.Verify(file, sig, pin)
	if err != nil {
		ae, ok := err.(*activation.Error)
		if !ok {
			ae = &activation.Error{Reason: activation.ReasonInvalid, Detail: err.Error()}
		}
		return activation.State{Status: activation.Invalid, Reason: ae}
	}
	return activation.State{Status: activation.Valid, Verified: &v}
}

// actSpec shapes the fixture's record. The zero value is epoch 1 of the fixture
// host, signed by the fixture signer.
type actSpec struct {
	epoch  uint64
	mutate func(*activation.Record)
	// builds: the bytes of the executables the record names; nil members keep
	// the fixture host's.
	holder, starter, daemon []byte
	// signer signs the record (the fixture signer when nil) in namespace (the
	// record's when empty); pinKey is the key the pin names (the fixture
	// signer's when nil); flip changes one byte of the record after it was
	// signed.
	signer, pinKey ed25519.PrivateKey
	namespace      string
	flip           bool
}

// actFor is the fixture record of the epoch for the daemon incarnation inc: what
// root's instance file names after a restore, and the owner signs anew.
func actFor(epoch uint64, inc string) actSpec {
	return actSpec{epoch: epoch, mutate: func(r *activation.Record) { r.Instance.Incarnation = inc }}
}

// actFiles is a built fixture: the three files, their digest and the State.
type actFiles struct {
	file   []byte
	sig    string
	pin    []byte
	digest string
	rec    activation.Record
}

func (a actFiles) state() activation.State { return stateOf(a) }

// makeActivation builds the record of the spec for the fixture host.
func makeActivation(t testing.TB, s actSpec) actFiles {
	t.Helper()
	if s.epoch == 0 {
		s.epoch = 1
	}
	orDefault := func(b []byte, d string) string {
		if b == nil {
			b = []byte(d)
		}
		return sum(b)
	}
	keyID := "SHA256:" + base64.RawStdEncoding.EncodeToString(make([]byte, sha256.Size))
	rec := activation.Record{
		Format: activation.Format, Schema: activation.Schema, ActivationEpoch: s.epoch,
		Instance: activation.Instance{Authority: tAuthority, Incarnation: tIncarnation},
		Home:     activation.Home{KeyID: keyID, LedgerID: hexOf('e', 32), Store: "store-p", Incarnation: hexOf('d', 32)},
		Witness: activation.Witness{
			Slot:      activation.Slot{Witness: "witness-p", Authority: "witness-a", Store: "witness-s"},
			SlotEpoch: 1, PublicKeySHA256: hexOf('c', 64),
		},
		Scope: []activation.Scope{{Home: tAuthority, Project: tProject}},
		Phase: 1,
		Builds: activation.Builds{
			Release: "0.0.0-test", Ataniqd: orDefault(s.daemon, "daemon bytes"), Holder: orDefault(s.holder, "holder bytes"),
			Launcher: testSelfSHA, Probe: orDefault(s.starter, "starter bytes"), Hook: hexOf('7', 64), Home: hexOf('8', 64),
		},
		ProfileDigests: []string{hexOf('6', 64)}, ReportDigest: hexOf('5', 64),
		Providers: []activation.Provider{{Pack: "pack-p", Build: "build-p"}},
		SignedAt:  "2026-12-01T00:00:00Z",
	}
	fixtureProfile(&rec)
	if s.mutate != nil {
		s.mutate(&rec)
	}
	file, err := activation.Encode(rec)
	if err != nil {
		t.Fatal(err)
	}
	signer, pinKey, namespace := s.signer, s.pinKey, s.namespace
	if signer == nil {
		signer = activationKey()
	}
	if pinKey == nil {
		pinKey = activationKey()
	}
	if namespace == "" {
		namespace = activation.Namespace
	}
	sig, err := awire.SignNamespace(signer, namespace, file)
	if err != nil {
		t.Fatal(err)
	}
	digest := activation.Digest(file)
	if s.flip {
		file = append([]byte(nil), file...)
		file[flipIndex(len(file))] ^= 1
	}
	return actFiles{file: file, sig: sig, pin: pinLineFor(pinKey.Public().(ed25519.PublicKey)), digest: digest, rec: rec}
}

// actReader is the reader a rig passes as Config.Activation: it returns the
// State a test holds and counts its calls.
type actReader struct {
	mu    sync.Mutex
	state activation.State
	calls int
	// forbid, when set, is called with the reader's name at every call: a test
	// that must see no call fails from it.
	forbid func()
}

func (r *actReader) read() activation.State {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	if r.forbid != nil {
		r.forbid()
	}
	return r.state
}

func (r *actReader) set(st activation.State) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.state = st
}

func (r *actReader) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}
