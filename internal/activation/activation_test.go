package activation

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/assignment/wire"
	"ataniq/internal/hostlayout"
)

// The cases of TestActivation are registered by the files of the package, so
// that each file brings its own cases and the one test name stays.
type activationCase struct {
	name string
	run  func(*testing.T)
}

var activationCases []activationCase

func register(name string, run func(*testing.T)) {
	activationCases = append(activationCases, activationCase{name, run})
}

func TestActivation(t *testing.T) {
	if hostlayout.Mode != "release" {
		t.Skip("the cases of TestActivation are the release profile's; TestDevWaiver is the dev profile's")
	}
	for _, c := range activationCases {
		t.Run(c.name, c.run)
	}
}

var update = flag.Bool("update", false, "regenerate the activation golden fixtures")

// goldenDigest is the written-out digest of testdata/record.json: the SHA-256
// of the namespace, a NUL byte and the file, from
// (printf 'ataniq.managed.activation.v1\0'; cat record.json) | sha256sum.
const goldenDigest = "d1a0c714dde245ba35be3ed56ac30f5aa512339c74756c8277fd04d2b5415f14"

// The values of the dev waiver fixture, testdata/waiver.json. They are written
// out, and each was checked outside Go once:
//
//	(printf 'ataniq.devlaunch.waiver.v1\0'; cat testdata/waiver.json) | sha256sum
//	printf 'ataniq.devlaunch.machine\0%s' 00112233445566778899aabbccddeeff | sha256sum
//	sha256sum testdata/production-pins
//
// The machine ID is made up; the tests that read a tree write it to
// etc/machine-id there.
const (
	waiverGoldenDigest = "59a0660f0c90ebd3110a55cb1cb9b933796b3db2e28ce366d7214015fee461c4"
	waiverMachineID    = "00112233445566778899aabbccddeeff"
	waiverMachineHash  = "2b1179fd4818834e35328ef200b7ca23f571654ffd86baa0fb7807115e89e09b"
	waiverPinsHash     = "8f68e65c707739c143dbc88eea223ecd35c92819b29fb7fb330d91924ad5d22a"
)

// witnessKeyHash is the SHA-256 of the 32 raw bytes of the key of
// testdata/witness-key.seed.
const witnessKeyHash = "be70f570" + "6593ee27530294e87963165ee8aa2decd672374a5ad8605782d914af"

// fixtureRecord is the golden record. Every value is made up.
func fixtureRecord() Record {
	return Record{
		Format:          Format,
		Schema:          Schema,
		ActivationEpoch: 3,
		Instance: Instance{
			Authority:   "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			Incarnation: "00112233445566778899aabbccddeeff",
		},
		Home: Home{
			KeyID:       "SHA256:Gig69XssBGeWwssq4cXMcw03lGsz1rR/jTREy0EAMoE",
			LedgerID:    "ffeeddccbbaa99887766554433221100",
			Store:       "home-store",
			Incarnation: "0f1e2d3c4b5a69788796a5b4c3d2e1f0",
		},
		Witness: Witness{
			Slot:            Slot{Witness: "witness-one", Authority: "authority-one", Store: "witness-store"},
			SlotEpoch:       2,
			PublicKeySHA256: witnessKeyHash,
		},
		Scope: []Scope{
			{Home: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", Project: "alpha"},
			{Home: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", Project: "beta"},
			{Home: "89abcdef0123456789abcdef0123456789abcdef0123456789abcdef01234567", Project: "gamma"},
		},
		Phase: 1,
		Builds: Builds{
			Release:  "0.1.0-test",
			Ataniqd:  "984421547a2b06c04c757ac150fb723f931096ddbe3a7ea571fd1b5f0045918a",
			Holder:   "5f3fb2cd9db7480736902d994d0015a43c4b8ef29b21ef58ee98accd41af93b4",
			Launcher: "61e611a4cbcd1bcb328271cbad599f8495d476c57373c0eca085903a411041dd",
			Probe:    "95b3f8e73e598caa8b4cef7fc5d65c4ee2009f25bb2f19fb1f3adc298fef1737",
			Hook:     "48798a4fa2aa8033d4da1512a1108210bf033261179240ec06050b73e44ef20f",
			Home:     "28130f454a043594d39b7a0594fcd43fd007921d450924a702dab0a4ed5023af",
		},
		ProfileDigests: []string{
			"0e6e83df5f191b313dc936769201cd3b4d1f3910717e811acfe11a7557a7488f",
			"a2fc13f22f663db0857cb487de5a0b2040c6aef5be0d776d5890ef4ae81639c9",
		},
		ReportDigest: "c39cb890e7d2885211b24ffa9d0cc193f36c74affc92ab1f9ed9434b97f2a6d6",
		Providers: []Provider{
			{Pack: "pack-a", Build: "build-1"},
			{Pack: "pack-b", Build: "build-2"},
		},
		SignedAt: "2026-01-02T03:04:05Z",
	}
}

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// fixtureFile is the encoded fixture record.
func fixtureFile(t *testing.T) []byte {
	t.Helper()
	b, err := Encode(fixtureRecord())
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// pending collects the golden files that -update rewrites, after every check
// of the run has passed.
type pendingGoldens map[string][]byte

func (p pendingGoldens) check(t *testing.T, name string, want []byte) {
	t.Helper()
	if *update {
		p[name] = bytes.Clone(want)
		return
	}
	if got := readFixture(t, name); !bytes.Equal(got, want) {
		t.Fatalf("%s differs from golden", name)
	}
}

func (p pendingGoldens) flush(t *testing.T) {
	t.Helper()
	for name, b := range p {
		if err := os.WriteFile(filepath.Join("testdata", name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// A tree is the fixture record as parsed JSON, to mutate one member at a time.
// A loc is a list of object keys (string) and list indexes (int).
type loc []any

func (p loc) String() string {
	var b strings.Builder
	for _, s := range p {
		switch s := s.(type) {
		case string:
			if b.Len() > 0 {
				b.WriteByte('.')
			}
			b.WriteString(s)
		case int:
			fmt.Fprintf(&b, "[%d]", s)
		}
	}
	return b.String()
}

func parseTree(t *testing.T, file []byte) any {
	t.Helper()
	d := json.NewDecoder(bytes.NewReader(file))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// emit returns the canonical file bytes of a tree.
func emit(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	canon, err := wire.CanonicalizeLimit(raw, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	return append(canon, '\n')
}

// nodes lists the loc of every member, list element and leaf below v.
func nodes(v any, at loc) []loc {
	var out []loc
	switch v := v.(type) {
	case map[string]any:
		for k, c := range v {
			p := append(loc{}, at...)
			p = append(p, k)
			out = append(out, p)
			out = append(out, nodes(c, p)...)
		}
	case []any:
		for i, c := range v {
			p := append(loc{}, at...)
			p = append(p, i)
			out = append(out, p)
			out = append(out, nodes(c, p)...)
		}
	}
	slices.SortFunc(out, func(a, b loc) int { return strings.Compare(a.String(), b.String()) })
	return out
}

func get(v any, p loc) any {
	for _, s := range p {
		switch s := s.(type) {
		case string:
			v = v.(map[string]any)[s]
		case int:
			v = v.([]any)[s]
		}
	}
	return v
}

// set replaces the node at p (a non-empty loc) with x, or deletes it for del.
func set(v any, p loc, x any, del bool) {
	parent := get(v, p[:len(p)-1])
	switch last := p[len(p)-1].(type) {
	case string:
		m := parent.(map[string]any)
		if del {
			delete(m, last)
		} else {
			m[last] = x
		}
	case int:
		parent.([]any)[last] = x
	}
}

// mutate returns the fixture file with one change made to its tree.
func mutate(t *testing.T, change func(root any)) []byte {
	t.Helper()
	root := parseTree(t, fixtureFile(t))
	change(root)
	return emit(t, root)
}

func isLeaf(v any) bool {
	switch v.(type) {
	case map[string]any, []any:
		return false
	}
	return true
}

// wantInvalid fails unless Decode refuses file as invalid with a reason that
// names member (and, when value is not empty, never repeats value).
func wantInvalid(t *testing.T, file []byte, member, value string) {
	t.Helper()
	_, err := Decode(file)
	if err == nil {
		t.Fatalf("%s: decoded", member)
	}
	e, ok := err.(*Error)
	if !ok || e.Reason != ReasonInvalid {
		t.Fatalf("%s: got %v, want an invalid *Error", member, err)
	}
	if member != "" && !strings.Contains(e.Detail, member) {
		t.Fatalf("%s: reason %q does not name the member", member, e.Detail)
	}
	if value != "" && strings.Contains(e.Detail, value) {
		t.Fatalf("%s: reason %q repeats a value", member, e.Detail)
	}
}
