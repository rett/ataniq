package leadregistry

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/instanceid"
	"ataniq/internal/leadrole"
)

// The made-up values of the version 3 fixtures: no host, user, path or secret.
var (
	v3Seed   = []byte("registry v3 fixture home key....")
	v3Ledger = strings.Repeat("e1a7c35f", 4)
	v3Log    = strings.Repeat("d462b91e", 4)
)

const (
	v3BootA = "0f8e7d6c-5b4a-4938-8271-605f4e3d2c1b"
	v3BootB = "9c1d2e3f-4a5b-4c6d-8e7f-0a1b2c3d4e5f"
)

func v3HomeKey() ed25519.PrivateKey { return ed25519.NewKeyFromSeed(v3Seed) }

func v3OtherKey() ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, ed25519.SeedSize))
}

func v3Pins() HomePins {
	return HomePins{
		Key:         v3HomeKey().Public().(ed25519.PublicKey),
		LedgerID:    v3Ledger,
		LaunchLogID: v3Log,
		BootID:      v3BootA,
	}
}

// noRand fails the test when the registry reads randomness: version 3
// allocates nothing.
type noRand struct{ t testing.TB }

func (n noRand) Read([]byte) (int, error) {
	n.t.Helper()
	n.t.Error("the registry read randomness in a managed journal")
	return 0, errors.New("randomness is not available")
}

// v3Rig is a managed registry in a state root of its own.
type v3Rig struct {
	t     *testing.T
	root  string
	dir   string
	id    instanceid.Identity
	pins  HomePins
	clock *fakeClock
	r     *Registry
}

// newV3Root makes a state root with an instance and no registry, and returns
// the folder the registry is to have.
func newV3Root(t testing.TB) (root, dir string, id instanceid.Identity) {
	t.Helper()
	root = filepath.Join(t.TempDir(), "state")
	f, err := instanceid.OpenRoot(root, true)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	id, err = instanceid.InitAt(f, "")
	if err != nil {
		t.Fatal(err)
	}
	return root, filepath.Join(root, "registry"), id
}

func (g *v3Rig) opts() Options { return Options{Now: g.clock.Now, Rand: noRand{g.t}} }

// newV3Rig opens a fresh managed registry in a new state root.
func newV3Rig(t *testing.T) *v3Rig {
	t.Helper()
	root, dir, id := newV3Root(t)
	g := &v3Rig{t: t, root: root, dir: dir, id: id, pins: v3Pins(), clock: &fakeClock{}}
	g.open()
	return g
}

func (g *v3Rig) open() {
	g.t.Helper()
	r, err := OpenManaged(g.dir, g.opts(), g.pins)
	if err != nil {
		g.t.Fatalf("OpenManaged: %v", err)
	}
	g.r = r
	g.t.Cleanup(func() { r.Close() })
}

// reopen closes the registry and opens the journal again with the same pins.
func (g *v3Rig) reopen() {
	g.t.Helper()
	g.r.Close()
	g.open()
}

func (g *v3Rig) journal() []byte {
	g.t.Helper()
	b, err := os.ReadFile(filepath.Join(g.dir, FileName))
	if err != nil {
		g.t.Fatal(err)
	}
	return b
}

// fileState is the bytes and the mode of the journal in dir.
func fileState(t testing.TB, dir string) ([]byte, os.FileMode) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	return b, st.Mode()
}

// wantUntouched fails the test unless the journal in dir has these bytes and
// this mode.
func wantUntouched(t testing.TB, dir string, bytesBefore []byte, modeBefore os.FileMode) {
	t.Helper()
	b, m := fileState(t, dir)
	if !bytes.Equal(b, bytesBefore) || m != modeBefore {
		t.Fatalf("the journal changed: %d bytes mode %v, was %d bytes mode %v", len(b), m, len(bytesBefore), modeBefore)
	}
}

// putJournal replaces the journal of the registry folder dir by data.
func putJournal(t testing.TB, dir string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, FileName), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// craftIn builds a line with a valid chain that would follow lines[:n] as
// record number seq, in a journal of version 3 when v3 is true.
func craftIn(t testing.TB, v3 bool, lines [][]byte, n int, seq uint64, kind string, role leadrole.Role, body any) []byte {
	t.Helper()
	prev := genesis
	for i := 0; i < n; i++ {
		_, sum, err := decodeLineIn(v3, prev, uint64(i), bytes.TrimSuffix(lines[i], []byte("\n")))
		if err != nil {
			t.Fatal(err)
		}
		prev = sum
	}
	line, _, err := encodeLine(prev, seq, (&fakeClock{n: 1000 + int64(seq)}).Now(), kind, role, body)
	if err != nil {
		t.Fatal(err)
	}
	return line
}

// tryOpen replaces the journal of the rig's folder by data and opens it with
// the rig's pins, returning the error, if any. The original journal is put
// back and the rig's registry is open again when it returns.
func (g *v3Rig) tryOpen(data []byte) error {
	g.t.Helper()
	orig := g.journal()
	g.r.Close()
	putJournal(g.t, g.dir, data)
	r, err := OpenManaged(g.dir, g.opts(), g.pins)
	if err == nil {
		r.Close()
	}
	putJournal(g.t, g.dir, orig)
	g.open()
	return err
}
