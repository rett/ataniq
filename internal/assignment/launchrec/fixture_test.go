package launchrec_test

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/assignment/wire"
)

// The update flag rewrites testdata/launches.v1.jsonl and testdata/allowed_signers
// from the fixture values below. The golden constants of golden_test.go are
// written out by hand and checked outside Go (see testdata/README.md), so a
// rewrite that changes a byte fails until a person has checked it again.
var update = flag.Bool("update", false, "rewrite the launch record fixtures")

// The made-up values of the fixture: no host, user, path or secret.
var (
	fxAuthority   = strings.Repeat("8f3a1c5e", 8)
	fxIncarnation = strings.Repeat("2b6094e1", 4)
	fxLedgerID    = strings.Repeat("e1a7c35f", 4)
	fxLogID       = strings.Repeat("d462b91e", 4)
	fxBoot        = "0f8e7d6c-5b4a-4938-8271-605f4e3d2c1b"
	fxStore       = "home-ledger"
)

const (
	fxLead  = "demo/lead"
	fxCoord = "demo/coord/feature-x"
)

func fxHex(seed string, n int) string { return strings.Repeat(seed, n/len(seed)) }

// fxKey returns the fixture home key, from testdata/home-key.seed.
func fxKey(t testing.TB) ed25519.PrivateKey {
	t.Helper()
	raw, err := os.ReadFile("testdata/home-key.seed")
	if err != nil {
		t.Fatal(err)
	}
	seed, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(seed) != ed25519.SeedSize {
		t.Fatal("the fixture seed is not 32 bytes of hex")
	}
	return ed25519.NewKeyFromSeed(seed)
}

func fxPub(t testing.TB) ed25519.PublicKey { return fxKey(t).Public().(ed25519.PublicKey) }

// otherKey is a second key, for signatures by another signer.
func otherKey() ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed([]byte("another fixture key, test only!!"))
}

func fxSessionKeyID() string {
	return wire.KeyID(ed25519.NewKeyFromSeed([]byte("session fixture key, test only!!")).Public().(ed25519.PublicKey))
}

func fxHeader(t testing.TB) launchrec.Header {
	return launchrec.Header{
		Authority:   fxAuthority,
		Format:      launchrec.Format,
		Incarnation: fxIncarnation,
		KeyID:       wire.KeyID(fxPub(t)),
		LedgerID:    fxLedgerID,
		LogID:       fxLogID,
		Schema:      launchrec.Schema,
		Store:       fxStore,
	}
}

func fxLedgerHeader(t testing.TB) assignment.Header {
	return assignment.Header{
		Authority:   fxAuthority,
		Incarnation: fxIncarnation,
		KeyID:       wire.KeyID(fxPub(t)),
		LedgerID:    fxLedgerID,
		Schema:      1,
		Store:       fxStore,
	}
}

// fxAt is the ledger checkpoint the fixture log replays against.
func fxAt() assignment.Checkpoint {
	return assignment.Checkpoint{
		Authority: fxAuthority, Store: fxStore, Incarnation: fxIncarnation, LedgerID: fxLedgerID,
		Digest: fxHex("9a8b7c6d", 64), Sequence: 6,
	}
}

var (
	fxLeadIntent1  = fxHex("a3f1c0de", 32)
	fxLeadIntent2  = fxHex("7b5e9d21", 32)
	fxCoordIntent1 = fxHex("c8d4e6f0", 32)
)

// fxBase is a valid, unsigned record of the fixture lead's first launch with
// every chain member left for the builder. Its unit is derived.
func fxBase() launchrec.Record {
	key := assignment.Key{Home: fxAuthority, Project: "demo", Role: "lead"}
	r := launchrec.Record{
		Schema:       launchrec.Schema,
		Sequence:     1,
		PreviousHash: fxHex("00112233", 64),
		LogID:        fxLogID,
		Ledger: launchrec.LedgerRef{
			Digest: fxHex("9a8b7c6d", 64), LedgerID: fxLedgerID, Sequence: 5,
		},
		Key: key,
		Head: assignment.Head{
			BindingID: "bind-demo-1", Generation: 4, Key: key,
			Phase: assignment.PhaseConfirmed, Revision: 9,
		},
		PublicDigest: fxHex("1d2c3b4a", 64),
		Holder: launchrec.Holder{
			Authority: fxAuthority, BindingID: "bind-demo-1", Incarnation: fxIncarnation,
			Store: launchrec.DaemonStore,
		},
		Role:         fxLead,
		RoleEpoch:    1,
		LaunchIntent: fxLeadIntent1,
		Decision: &launchrec.Decision{
			CardID: "cc-20261128-0001", CardSHA256: fxHex("5c1d9e07", 64),
			DecidedAt: "2026-11-28T10:45:01Z", Kind: launchrec.DecisionKindSeatStart,
		},
		ProfileDigest:      fxHex("b0b1b2b3", 64),
		BootID:             fxBoot,
		IssuedBoottimeNS:   1_000_000_000_000,
		NotAfterBoottimeNS: 1_000_000_000_000 + launchrec.StartWindowNS,
		Session:            launchrec.Session{Fence: 7, SessionKeyID: fxSessionKeyID(), WitnessRevision: 12},
		WitnessView: launchrec.WitnessView{
			FreshReceiptDigest: fxHex("0e1f2a3b", 64), SentBoottimeNS: 999_000_000_000, SentRealtimeNS: 1_795_000_000_000_000_000,
		},
		ActivationDigest: fxHex("44556677", 64),
		RequestID:        fxHex("0a1b2c3d", 32),
		RequestDigest:    fxHex("f1e2d3c4", 64),
	}
	return withUnit(r)
}

// withUnit sets r.Unit to what the tuple derives.
func withUnit(r launchrec.Record) launchrec.Record {
	u, err := launchrec.DeriveUnit(r)
	if err != nil {
		panic(err)
	}
	r.Unit = u
	return r
}

// fxRecords returns the three unsealed records of the fixture log: the lead's
// first launch with a seat decision, a coordinator under it with none, and the
// lead's relaunch (epoch 2) superseding the first with outcome failed. Chain
// members and signature are for the builder.
func fxRecords() []launchrec.Record {
	r1 := fxBase()

	r2 := fxBase()
	r2.Role = fxCoord
	r2.RoleEpoch = 1
	r2.LaunchIntent = fxCoordIntent1
	r2.Parent = &launchrec.Parent{LaunchIntent: fxLeadIntent1, RoleEpoch: 1}
	r2.Decision = nil
	r2.Ledger.Sequence = 5
	r2.IssuedBoottimeNS = 1_020_000_000_000
	r2.NotAfterBoottimeNS = r2.IssuedBoottimeNS + launchrec.StartWindowNS
	r2.RequestID = fxHex("1b2c3d4e", 32)
	r2.RequestDigest = fxHex("e2d3c4b5", 64)
	r2.WitnessView.SentBoottimeNS = 1_019_000_000_000
	r2 = withUnit(r2)

	r3 := fxBase()
	r3.RoleEpoch = 2
	r3.LaunchIntent = fxLeadIntent2
	r3.Ledger.Sequence = 6
	r3.Head.Revision = 11
	r3.Decision = &launchrec.Decision{
		CardID: "cc-20261128-0002", CardSHA256: fxHex("6d2eaf18", 64),
		DecidedAt: "2026-11-28T11:02:30Z", Kind: launchrec.DecisionKindSeatStart,
	}
	r3.Supersedes = &launchrec.Supersedes{LaunchIntent: fxLeadIntent1, Outcome: "failed", RoleEpoch: 1}
	r3.IssuedBoottimeNS = 1_900_000_000_000
	r3.NotAfterBoottimeNS = r3.IssuedBoottimeNS + launchrec.StartWindowNS
	r3.RequestID = fxHex("2c3d4e5f", 32)
	r3.RequestDigest = fxHex("d3c4b5a6", 64)
	r3.WitnessView.SentBoottimeNS = 1_899_000_000_000
	r3 = withUnit(r3)
	return []launchrec.Record{r1, r2, r3}
}

// chainFix may change a record after the builder filled its chain members and
// before it derives the unit and signs.
type chainFix func(i int, r *launchrec.Record)

// buildLog chains recs (sequence from 1, previous_hash, log_id), lets fix change
// each, derives the unit of the result, seals it with the fixture key and
// returns the whole file and its lines. A header line comes first.
func buildLog(t testing.TB, recs []launchrec.Record, fix chainFix) (file []byte, lines [][]byte) {
	t.Helper()
	header, err := launchrec.EncodeHeader(fxHeader(t))
	if err != nil {
		t.Fatal(err)
	}
	file = append(file, header...)
	prev := launchrec.HeaderHash(header)
	for i, r := range recs {
		r = cloneRecord(r)
		r.Sequence = uint64(i + 1)
		r.PreviousHash = prev
		r.LogID = fxLogID
		if fix != nil {
			fix(i, &r)
		}
		r = withUnit(r)
		line, err := launchrec.Seal(fxKey(t), r)
		if err != nil {
			t.Fatalf("record %d: %v", i+1, err)
		}
		prev = launchrec.ChainHash(line)
		file = append(file, line...)
		lines = append(lines, line)
	}
	return file, lines
}

// clone is a deep copy of the record's pointers, for tests that mutate.
func cloneRecord(r launchrec.Record) launchrec.Record {
	if r.Parent != nil {
		p := *r.Parent
		r.Parent = &p
	}
	if r.Decision != nil {
		d := *r.Decision
		r.Decision = &d
	}
	if r.Supersedes != nil {
		s := *r.Supersedes
		r.Supersedes = &s
	}
	return r
}

// signRaw signs r with key as Seal would but without Seal's checks, so a test
// can build a validly signed record that Seal refuses. The unit is as r has it.
func signRaw(t testing.TB, key ed25519.PrivateKey, r launchrec.Record) []byte {
	t.Helper()
	r.Signature = ""
	msg, err := launchrec.SigningBytes(r)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := wire.SignNamespace(key, launchrec.Namespace, msg)
	if err != nil {
		t.Fatal(err)
	}
	r.Signature = sig
	line, err := launchrec.Encode(r)
	if err != nil {
		t.Fatal(err)
	}
	return line
}

// sealed returns the fixture records sealed as a chained log, without header.
func sealedFixture(t testing.TB) (file []byte, lines [][]byte) {
	return buildLog(t, fxRecords(), nil)
}

// allowedSigners is the one line of testdata/allowed_signers for pub.
func allowedSigners(pub ed25519.PublicKey) string {
	blob := binary.BigEndian.AppendUint32(nil, uint32(len("ssh-ed25519")))
	blob = append(blob, "ssh-ed25519"...)
	blob = binary.BigEndian.AppendUint32(blob, uint32(len(pub)))
	blob = append(blob, pub...)
	return "fixture ssh-ed25519 " + base64.StdEncoding.EncodeToString(blob) + "\n"
}

func writeFixtures(t *testing.T) {
	file, _ := sealedFixture(t)
	if err := os.WriteFile(filepath.Join("testdata", "launches.v1.jsonl"), file, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("testdata", "allowed_signers"), []byte(allowedSigners(fxPub(t))), 0o644); err != nil {
		t.Fatal(err)
	}
}

// readGolden returns the fixture log file.
func readGolden() ([]byte, error) { return os.ReadFile(filepath.Join("testdata", "launches.v1.jsonl")) }
