package hostkey

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/assignment/wire"
	"ataniq/internal/hostlayout"
	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbsig"
	"ataniq/internal/renderbroker/rbstate"
	"ataniq/internal/renderbroker/rbvector"
)

// The instance key is the core's Signer.
var _ rbstate.Signer = (*Key)(nil)

const keysJSON = "../testdata/render-broker/vectors/common/keys.json"

type vectorKeys struct {
	Ed25519 struct {
		Keys map[string]struct {
			KeyID   string `json:"key_id"`
			Public  string `json:"public"`
			SeedHex string `json:"seed_hex"`
		} `json:"keys"`
	} `json:"ed25519"`
	Owner struct {
		AllowedSigners string            `json:"allowed_signers_file"`
		KeyID          string            `json:"key_id"`
		Namespaces     map[string]string `json:"namespaces"`
		Principal      string            `json:"principal"`
	} `json:"owner"`
}

func loadVectorKeys(t *testing.T) vectorKeys {
	t.Helper()
	b, err := os.ReadFile(keysJSON)
	if err != nil {
		t.Fatal(err)
	}
	var k vectorKeys
	if err := json.Unmarshal(b, &k); err != nil {
		t.Fatal(err)
	}
	return k
}

// keyDir makes a fresh 0700 key folder.
func keyDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func writeFile(t *testing.T, path string, b []byte, mode fs.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, b, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func brokerSeed(t *testing.T) ([]byte, string) {
	t.Helper()
	k := loadVectorKeys(t).Ed25519.Keys["broker"]
	seed, err := hex.DecodeString(k.SeedHex)
	if err != nil || len(seed) != ed25519.SeedSize {
		t.Fatalf("vector broker seed: %v", err)
	}
	return seed, k.KeyID
}

func TestKeyDirIsTheRenderStateFolder(t *testing.T) {
	if got, want := KeyDir(), hostlayout.Current().RenderStateDir; got != want || want == "" {
		t.Fatalf("KeyDir %q, want the layout's RenderStateDir %q", got, want)
	}
}

func TestCreateOnFirstStartThenLoad(t *testing.T) {
	dir := keyDir(t)
	k, created, err := LoadOrCreate(dir)
	if err != nil || !created {
		t.Fatalf("first start: created %v, err %v", created, err)
	}
	path := filepath.Join(dir, KeyFile)
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode() != 0o600 || fi.Size() != ed25519.SeedSize {
		t.Fatalf("key file mode %v size %d, want 0600 and %d bytes", fi.Mode(), fi.Size(), ed25519.SeedSize)
	}
	if _, err := os.Lstat(filepath.Join(dir, tempKeyFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("temporary key name left behind: %v", err)
	}
	want, _ := rbsig.KeyID(k.Public())
	if k.KeyID() != want || !strings.HasPrefix(want, "SHA256:") {
		t.Fatalf("KeyID %q, want %q", k.KeyID(), want)
	}
	before, _ := os.ReadFile(path)

	again, created, err := LoadOrCreate(dir)
	if err != nil || created {
		t.Fatalf("second start: created %v, err %v", created, err)
	}
	if again.KeyID() != k.KeyID() {
		t.Fatalf("second start loaded %s, want %s", again.KeyID(), k.KeyID())
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Fatal("the key file changed on the second start")
	}
}

func TestLoadsTheVectorKeyAndNeverOverwrites(t *testing.T) {
	seed, wantID := brokerSeed(t)
	dir := keyDir(t)
	path := filepath.Join(dir, KeyFile)
	writeFile(t, path, seed, 0o600)
	k, created, err := LoadOrCreate(dir)
	if err != nil || created {
		t.Fatalf("load: created %v, err %v", created, err)
	}
	if k.KeyID() != wantID {
		t.Fatalf("KeyID %s, want the vectors' broker key id %s", k.KeyID(), wantID)
	}
	if k.KeyID() != rbvector.VectorSigner().KeyID() {
		t.Fatal("KeyID differs from the vector fake signer")
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, seed) {
		t.Fatal("the key file was rewritten")
	}
	// A 0400 key is still private.
	if err := os.Chmod(path, 0o400); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadOrCreate(dir); err != nil {
		t.Fatalf("0400 key refused: %v", err)
	}
}

func TestSignAndVerify(t *testing.T) {
	seed, _ := brokerSeed(t)
	dir := keyDir(t)
	writeFile(t, filepath.Join(dir, KeyFile), seed, 0o600)
	k, _, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	msg := []byte(`{"format":"render-receipt/1"}`)
	sig, err := k.Sign(msg)
	if err != nil {
		t.Fatal(err)
	}
	fake, err := rbvector.VectorSigner().Sign(msg)
	if err != nil || sig != fake {
		t.Fatalf("signature %+v differs from the vector fake signer's %+v (%v)", sig, fake, err)
	}
	if err := k.Verify(msg, sig); err != nil {
		t.Fatalf("Verify own signature: %v", err)
	}
	if err := rbsig.VerifyEd25519(k.Public(), msg, sig); err != nil {
		t.Fatalf("VerifyEd25519 with Public: %v", err)
	}
	if err := k.Verify([]byte(`{"format":"render-receipt/2"}`), sig); !errors.Is(err, rbsig.ErrSignature) {
		t.Fatalf("Verify of another message: %v, want ErrSignature", err)
	}
	other, _, err := LoadOrCreate(keyDir(t))
	if err != nil {
		t.Fatal(err)
	}
	otherSig, _ := other.Sign(msg)
	if err := k.Verify(msg, otherSig); !errors.Is(err, rbsig.ErrKey) {
		t.Fatalf("Verify of another key's signature: %v, want ErrKey", err)
	}
	pub := k.Public()
	pub[0] ^= 1
	if err := k.Verify(msg, sig); err != nil {
		t.Fatal("Public returned the key's own storage")
	}
}

func TestSignsCoreRecords(t *testing.T) {
	k, _, err := LoadOrCreate(keyDir(t))
	if err != nil {
		t.Fatal(err)
	}
	r := rbrecord.Registration{}
	r.Envelope.ID = "env-1"
	r.Envelope.SHA256 = rbrecord.Digest("sha256:" + strings.Repeat("ab", 32))
	r.Owner = rbsig.OwnerPin{Principal: "owner@test.invalid", KeyID: k.KeyID()}
	r.Pack.Name = "pack"
	r.Pack.SHA256 = rbrecord.Digest("sha256:" + strings.Repeat("cd", 32))
	r.EnvelopeState = "open"
	r.RegisteredAt = "2026-01-01T00:00:00Z"
	r.Time = "2026-01-01T00:00:00Z"
	wireRec, err := rbrecord.NewRegistration(k, r)
	if err != nil {
		t.Fatalf("NewRegistration: %v", err)
	}
	rec, err := rbrecord.Decode(wireRec)
	if err != nil {
		t.Fatal(err)
	}
	reg := rec.(*rbrecord.Registration)
	if reg.BrokerKeyID != k.KeyID() {
		t.Fatalf("broker_key_id %s, want %s", reg.BrokerKeyID, k.KeyID())
	}
	message, err := rbjson.RecordBytes(wireRec)
	if err != nil {
		t.Fatal(err)
	}
	if err := k.Verify(message, reg.Signature); err != nil {
		t.Fatalf("the registration does not verify under the key: %v", err)
	}
}

func TestPinText(t *testing.T) {
	seed, wantID := brokerSeed(t)
	dir := keyDir(t)
	writeFile(t, filepath.Join(dir, KeyFile), seed, 0o600)
	k, _, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	line := k.PublicLine()
	pub, _, err := wire.LoadPublicKey(line)
	if err != nil || !pub.Equal(k.Public()) {
		t.Fatalf("PublicLine %q does not parse back: %v", line, err)
	}
	want := "broker_key_id " + wantID + "\nbroker_public_key " + line + "\n"
	if got := k.PinText(); got != want {
		t.Fatalf("PinText %q, want %q", got, want)
	}
}

func TestKeyRefusals(t *testing.T) {
	seed, _ := brokerSeed(t)
	cases := []struct {
		name  string
		setup func(t *testing.T, dir string)
		class error
	}{
		{"file 0640", func(t *testing.T, dir string) { writeFile(t, filepath.Join(dir, KeyFile), seed, 0o640) }, ErrUntrusted},
		{"file 0604", func(t *testing.T, dir string) { writeFile(t, filepath.Join(dir, KeyFile), seed, 0o604) }, ErrUntrusted},
		{"file 0620", func(t *testing.T, dir string) { writeFile(t, filepath.Join(dir, KeyFile), seed, 0o620) }, ErrUntrusted},
		{"file 0644", func(t *testing.T, dir string) { writeFile(t, filepath.Join(dir, KeyFile), seed, 0o644) }, ErrUntrusted},
		{"empty", func(t *testing.T, dir string) { writeFile(t, filepath.Join(dir, KeyFile), nil, 0o600) }, ErrMalformed},
		{"31 bytes", func(t *testing.T, dir string) { writeFile(t, filepath.Join(dir, KeyFile), seed[:31], 0o600) }, ErrMalformed},
		{"33 bytes", func(t *testing.T, dir string) {
			writeFile(t, filepath.Join(dir, KeyFile), append(bytes.Clone(seed), 0), 0o600)
		}, ErrMalformed},
		{"64-byte private key", func(t *testing.T, dir string) {
			writeFile(t, filepath.Join(dir, KeyFile), ed25519.NewKeyFromSeed(seed), 0o600)
		}, ErrMalformed},
		{"symlink to a good key", func(t *testing.T, dir string) {
			real := filepath.Join(dir, "real.key")
			writeFile(t, real, seed, 0o600)
			if err := os.Symlink(real, filepath.Join(dir, KeyFile)); err != nil {
				t.Fatal(err)
			}
		}, ErrUntrusted},
		{"dangling symlink", func(t *testing.T, dir string) {
			if err := os.Symlink(filepath.Join(dir, "absent"), filepath.Join(dir, KeyFile)); err != nil {
				t.Fatal(err)
			}
		}, ErrUntrusted},
		{"folder at the key path", func(t *testing.T, dir string) {
			if err := os.Mkdir(filepath.Join(dir, KeyFile), 0o700); err != nil {
				t.Fatal(err)
			}
		}, ErrUntrusted},
		{"second link", func(t *testing.T, dir string) {
			writeFile(t, filepath.Join(dir, KeyFile), seed, 0o600)
			if err := os.Link(filepath.Join(dir, KeyFile), filepath.Join(dir, "copy")); err != nil {
				t.Fatal(err)
			}
		}, ErrUntrusted},
		{"folder 0750", func(t *testing.T, dir string) { chmod(t, dir, 0o750) }, ErrUntrusted},
		{"folder 0755", func(t *testing.T, dir string) { chmod(t, dir, 0o755) }, ErrUntrusted},
		{"folder 0711", func(t *testing.T, dir string) { chmod(t, dir, 0o711) }, ErrUntrusted},
		{"folder 0500", func(t *testing.T, dir string) { chmod(t, dir, 0o500) }, ErrUntrusted},
		{"folder sticky", func(t *testing.T, dir string) { chmod(t, dir, 0o700|fs.ModeSticky) }, ErrUntrusted},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := keyDir(t)
			c.setup(t, dir)
			before := snapshot(t, dir)
			k, created, err := LoadOrCreate(dir)
			if !errors.Is(err, c.class) || k != nil || created {
				t.Fatalf("got key %v created %v err %v, want %v", k != nil, created, err, c.class)
			}
			chmod(t, dir, 0o700)
			if after := snapshot(t, dir); after != before {
				t.Fatalf("the key folder changed on a refusal:\n%s\nwant\n%s", after, before)
			}
		})
	}
}

func TestKeyFolderRefusals(t *testing.T) {
	root := t.TempDir()
	real := keyDir(t)
	link := filepath.Join(root, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "file")
	writeFile(t, file, nil, 0o700)
	cases := []struct {
		name, dir string
		class     error
	}{
		{"symlink to a good folder", link, ErrUntrusted},
		{"a file", file, ErrUntrusted},
		{"missing", filepath.Join(root, "absent"), ErrMissing},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, _, err := LoadOrCreate(c.dir); !errors.Is(err, c.class) {
				t.Fatalf("err %v, want %v", err, c.class)
			}
		})
	}
	if entries, _ := os.ReadDir(real); len(entries) != 0 {
		t.Fatalf("a key was created through the symlink: %v", entries)
	}
	if _, err := os.Lstat(filepath.Join(root, "absent")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("a missing key folder was created")
	}
}

func TestKeyOwnerRefusals(t *testing.T) {
	uid := uint32(os.Getuid())
	dir := keyDir(t)
	if _, _, err := loadOrCreate(dir, uid+1); !errors.Is(err, ErrUntrusted) || !strings.Contains(err.Error(), "key folder") {
		t.Fatalf("folder of another uid: %v, want ErrUntrusted", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("a key was created in a folder of another uid: %v", entries)
	}
	// The file rule alone, on a status the test cannot make without root.
	good := stat{mode: 0o600, uid: uid, nlink: 1}
	if err := trustKeyFile(good, uid); err != nil {
		t.Fatalf("good key file status refused: %v", err)
	}
	other := good
	other.uid = uid + 1
	if err := trustKeyFile(other, uid); !errors.Is(err, ErrUntrusted) {
		t.Fatalf("key file of another uid: %v, want ErrUntrusted", err)
	}
	setuid := good
	setuid.mode |= fs.ModeSetuid
	if err := trustKeyFile(setuid, uid); !errors.Is(err, ErrUntrusted) {
		t.Fatalf("setuid key file: %v, want ErrUntrusted", err)
	}
}

func TestLeftoverTemporaryKeyIsReplaced(t *testing.T) {
	seed, wantID := brokerSeed(t)
	t.Run("alone", func(t *testing.T) {
		dir := keyDir(t)
		writeFile(t, filepath.Join(dir, tempKeyFile), seed[:7], 0o600)
		k, created, err := LoadOrCreate(dir)
		if err != nil || !created || k.KeyID() == wantID {
			t.Fatalf("created %v err %v", created, err)
		}
		if _, err := os.Lstat(filepath.Join(dir, tempKeyFile)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal("leftover temporary key not removed")
		}
	})
	t.Run("linked to the key", func(t *testing.T) {
		dir := keyDir(t)
		writeFile(t, filepath.Join(dir, KeyFile), seed, 0o600)
		if err := os.Link(filepath.Join(dir, KeyFile), filepath.Join(dir, tempKeyFile)); err != nil {
			t.Fatal(err)
		}
		k, created, err := LoadOrCreate(dir)
		if err != nil || created || k.KeyID() != wantID {
			t.Fatalf("created %v err %v", created, err)
		}
	})
}

// onCreate sets createHook for the test and restores it at the end.
func onCreate(t *testing.T, hook func()) {
	t.Helper()
	old := createHook
	createHook = hook
	t.Cleanup(func() { createHook = old })
}

// TestOverlappingFirstStarts: a second start that begins while the first
// is creating the key waits for it, then loads the key the first made. The
// first reports created and the second does not, so the fingerprint is
// printed once, and neither removes the other's temporary name.
func TestOverlappingFirstStarts(t *testing.T) {
	dir := keyDir(t)
	type result struct {
		k       *Key
		created bool
		err     error
	}
	second := make(chan result, 1)
	var once sync.Once
	onCreate(t, func() {
		once.Do(func() {
			go func() {
				k, created, err := LoadOrCreate(dir)
				second <- result{k, created, err}
			}()
			// Give the second start time to run as far as it can while
			// the first holds its new key under the temporary name.
			select {
			case r := <-second:
				second <- r
			case <-time.After(200 * time.Millisecond):
			}
		})
	})
	k, created, err := LoadOrCreate(dir)
	if err != nil || !created {
		t.Fatalf("first start: created %v, err %v", created, err)
	}
	r := <-second
	if r.err != nil || r.created {
		t.Fatalf("overlapping start: created %v, err %v", r.created, r.err)
	}
	if r.k.KeyID() != k.KeyID() {
		t.Fatalf("overlapping start loaded %s, want %s", r.k.KeyID(), k.KeyID())
	}
	checkOneKey(t, dir, k)
}

// TestCreationHoldsTheFolderLock: the key folder is flocked while a key is
// created, and the lock is dropped when the start returns.
func TestCreationHoldsTheFolderLock(t *testing.T) {
	dir := keyDir(t)
	tryLock := func() error {
		d, err := os.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		return syscall.Flock(int(d.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	}
	var during error
	onCreate(t, func() { during = tryLock() })
	if _, created, err := LoadOrCreate(dir); err != nil || !created {
		t.Fatalf("created %v, err %v", created, err)
	}
	if !errors.Is(during, syscall.EWOULDBLOCK) {
		t.Fatalf("lock taken while the key was created: %v, want EWOULDBLOCK", during)
	}
	if err := tryLock(); err != nil {
		t.Fatalf("lock still held after the start: %v", err)
	}
}

// TestManyConcurrentFirstStarts: of many starts at once on an empty folder
// exactly one creates the key and every one loads it.
func TestManyConcurrentFirstStarts(t *testing.T) {
	for range 20 {
		dir := keyDir(t)
		const n = 8
		var (
			wg      sync.WaitGroup
			keys    [n]*Key
			created [n]bool
			errs    [n]error
		)
		for i := range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				keys[i], created[i], errs[i] = LoadOrCreate(dir)
			}()
		}
		wg.Wait()
		makers := 0
		for i := range n {
			if errs[i] != nil {
				t.Fatalf("start %d: %v", i, errs[i])
			}
			if created[i] {
				makers++
			}
			if keys[i].KeyID() != keys[0].KeyID() {
				t.Fatalf("start %d loaded %s, start 0 %s", i, keys[i].KeyID(), keys[0].KeyID())
			}
		}
		if makers != 1 {
			t.Fatalf("%d starts reported created, want 1", makers)
		}
		checkOneKey(t, dir, keys[0])
	}
}

// checkOneKey checks that dir holds k's seed as the key file alone.
func checkOneKey(t *testing.T, dir string, k *Key) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(dir, KeyFile))
	if err != nil || !bytes.Equal(got, k.priv.Seed()) {
		t.Fatalf("key file %x (%v), want the loaded key's seed", got, err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("the key folder holds %d names, want the key file alone", len(entries))
	}
}

func chmod(t *testing.T, path string, mode fs.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// snapshot lists the folder's names, modes and contents.
func snapshot(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		fi, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		content := ""
		if fi.Mode().IsRegular() {
			c, _ := os.ReadFile(p)
			content = hex.EncodeToString(c)
		}
		b.WriteString(e.Name() + " " + fi.Mode().String() + " " + content + "\n")
	}
	return b.String()
}
