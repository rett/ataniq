package enrollment

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	cp "ataniq/internal/checkpoint"
	"golang.org/x/sys/unix"
)

// The documents in testdata/v1 were written by the last code that made version
// 1 records, from one ceremony with the two seeds of goldenSeeds. Only the root
// path and the four numbers of the pin were replaced, before that code encoded
// them. The length and hash are those of the ceremony record it wrote then,
// which goldenCeremony builds again.
const (
	goldenCeremonySize = 1617
	goldenCeremonyHash = "710816d10005fdb61de5c5526fd4eed9882cd33a5dec2ed02de615a8ca98af39"

	goldenRoot   = `"RootPath":"/srv/ataniq-home/state"`
	goldenPin    = `{"RootDevice":31,"RootInode":257,"LedgerDevice":31,"LedgerInode":258}`
	goldenDigest = "e4c9517cf88f2d236c1d113bad24c7762e42fdb5b5d4b8b49a587ba1294d8ebd"
)

func goldenIdentity() Identity {
	return Identity{version1: true, device: identityV1{31, 257, 31, 258}}
}

func golden(t *testing.T, name string) []byte {
	t.Helper()
	return contents(t, filepath.Join("testdata", "v1", name))
}

func stat(t *testing.T, path string) syscall.Stat_t {
	t.Helper()
	var st syscall.Stat_t
	check(t, syscall.Stat(path, &st))
	return st
}

// replace changes exactly one place in a document.
func replace(t *testing.T, raw []byte, old, new string) []byte {
	t.Helper()
	if bytes.Count(raw, []byte(old)) != 1 {
		t.Fatalf("the document does not hold %s once", old)
	}
	return bytes.Replace(raw, []byte(old), []byte(new), 1)
}

// pinV1 is the version 1 pin of a store as its text in a document.
func pinV1(t *testing.T, root, ledger string) string {
	t.Helper()
	r, l := stat(t, root), stat(t, ledger)
	return fmt.Sprintf(`{"RootDevice":%d,"RootInode":%d,"LedgerDevice":%d,"LedgerInode":%d}`, r.Dev, r.Ino, l.Dev, l.Ino)
}

func pinV2(i Identity) string {
	return fmt.Sprintf(`{"RootFilesystem":%d,"RootInode":%d,"LedgerFilesystem":%d,"LedgerInode":%d}`,
		i.RootFilesystem, i.RootInode, i.LedgerFilesystem, i.LedgerInode)
}

func goldenSeeds() (home, witness ed25519.PrivateKey) {
	return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{1}, ed25519.SeedSize)), ed25519.NewKeyFromSeed(bytes.Repeat([]byte{2}, ed25519.SeedSize))
}

// goldenCeremony signs the request of the golden binding again and writes the
// version 1 record around it by hand. The signatures are deterministic, so the
// result must be the record of the earlier code, byte for byte.
func goldenCeremony(t *testing.T) ([]byte, Prepared) {
	t.Helper()
	home, witness := goldenSeeds()
	var doc bindingFile
	check(t, exactJSON(golden(t, "binding.json"), &doc))
	q, err := doc.Binding.request()
	check(t, err)
	proof, err := cp.ProveEnrollment(home, q)
	check(t, err)
	body, err := q.Body("")
	check(t, err)
	p := Prepared{Version: 1, Epoch: doc.Binding.Epoch, WitnessKey: pub(witness), Intent: body, Proof: string(proof)}
	signed, err := p.signingBytes()
	check(t, err)
	sig, err := cp.Sign(cp.HomeNamespace, home, signed)
	check(t, err)
	p.Signature = string(sig)
	request, err := EncodePrepared(p)
	check(t, err)
	raw := []byte(`{"request":` + string(request) + `,"identity":` + goldenPin + `}`)
	if sum := sha256.Sum256(raw); len(raw) != goldenCeremonySize || hex.EncodeToString(sum[:]) != goldenCeremonyHash {
		t.Fatalf("not the ceremony record of the earlier version: %d bytes, %x", len(raw), sum)
	}
	return raw, p
}

// goldenSetup is a fresh root and witness with the keys of the golden ceremony,
// and the ledger of that ceremony.
func goldenSetup(t *testing.T) (*fixture, Prepared) {
	t.Helper()
	f := setup(t)
	f.home, f.witness = goldenSeeds()
	f.newWitness(t)
	_, p := goldenCeremony(t)
	q, err := p.request()
	check(t, err)
	put(t, f.ledgerPath(), q.HeaderBytes)
	return f, p
}

// oldHome is a home that an earlier version enrolled: the golden documents with
// this root's path and numbers, and a witness that holds the registration. It
// returns the path of the binding and the raw enrollment receipt.
func oldHome(t *testing.T) (*fixture, string, []byte) {
	t.Helper()
	f, p := goldenSetup(t)
	receipt, err := Submit(f.ctx, f.w.Administration(), p)
	check(t, err)
	pin := pinV1(t, f.root.Path, f.ledgerPath())
	put(t, f.receiptPath(), replace(t, golden(t, "genesis.json"), goldenPin, pin))
	raw := replace(t, golden(t, "binding.json"), goldenPin, pin)
	path := filepath.Join(t.TempDir(), "binding")
	put(t, path, replace(t, raw, goldenRoot, fmt.Sprintf(`"RootPath":%q`, f.root.Path)))
	f.b, err = ReadBinding(path)
	check(t, err)
	return f, path, receipt
}

// newHome is a home enrolled now, with its binding on disk.
func newHome(t *testing.T) (*fixture, string) {
	t.Helper()
	f := enrolled(t)
	path := filepath.Join(t.TempDir(), "binding")
	check(t, WriteBinding(path, f.b))
	return f, path
}

func (f *fixture) receiptPath() string  { return filepath.Join(f.root.Path, receiptName) }
func (f *fixture) preparedPath() string { return filepath.Join(f.root.Path, preparedName) }

// onStat and onStatfs change what the package reads of an open file until the
// test ends.
func onStat(t *testing.T, change func(*syscall.Stat_t)) {
	t.Helper()
	real := fstat
	t.Cleanup(func() { fstat = real })
	fstat = func(fd int, st *syscall.Stat_t) error {
		err := real(fd, st)
		change(st)
		return err
	}
}

func onStatfs(t *testing.T, change func(directory bool, st *unix.Statfs_t) error) {
	t.Helper()
	real := fstatfs
	t.Cleanup(func() { fstatfs = real })
	fstatfs = func(fd int, st *unix.Statfs_t) error {
		var file syscall.Stat_t
		if err := errors.Join(real(fd, st), syscall.Fstat(fd, &file)); err != nil {
			return err
		}
		return change(file.Mode&syscall.S_IFMT == syscall.S_IFDIR, st)
	}
}

// reboot gives every device another number, as btrfs does at a mount.
func reboot(t *testing.T) {
	t.Helper()
	onStat(t, func(st *syscall.Stat_t) { st.Dev += 2 })
}

// TestVersion1DocumentsAreExact: the documents of the earlier version decode to
// the pin they hold and encode to the same bytes.
func TestVersion1DocumentsAreExact(t *testing.T) {
	var b bindingFile
	var g completedRecord
	var p preparedRecord
	ceremony, _ := goldenCeremony(t)
	for _, tc := range []struct {
		name string
		raw  []byte
		doc  any
		pin  *Identity
	}{
		{"binding", golden(t, "binding.json"), &b, &b.Binding.Identity},
		{"genesis", golden(t, "genesis.json"), &g, &g.Identity},
		{"ceremony", ceremony, &p, &p.Identity},
	} {
		raw := tc.raw
		check(t, exactJSON(raw, tc.doc))
		if *tc.pin != goldenIdentity() {
			t.Fatalf("%s holds %+v", tc.name, *tc.pin)
		}
		again, err := json.Marshal(tc.doc)
		check(t, err)
		if !bytes.Equal(again, raw) {
			t.Fatalf("%s changed when encoded again", tc.name)
		}
	}
	if b.Version != 1 {
		t.Fatal("version", b.Version)
	}
}

func TestIdentityForms(t *testing.T) {
	good := `{"RootFilesystem":1,"RootInode":2,"LedgerFilesystem":3,"LedgerInode":4}`
	var i Identity
	check(t, exactJSON([]byte(good), &i))
	if i != (Identity{RootFilesystem: 1, RootInode: 2, LedgerFilesystem: 3, LedgerInode: 4}) || i.version() != 2 {
		t.Fatalf("%+v", i)
	}
	for _, bad := range []string{
		`null`, `{}`,
		`{"RootFilesystem":0,"RootInode":2,"LedgerFilesystem":3,"LedgerInode":4}`,
		`{"RootFilesystem":1,"RootInode":2,"LedgerFilesystem":0,"LedgerInode":4}`,
		`{"RootDevice":1,"RootInode":2,"LedgerFilesystem":3,"LedgerInode":4}`,
		`{"RootFilesystem":1,"RootInode":2,"LedgerFilesystem":3,"LedgerInode":4,"RootDevice":1}`,
		`{"RootInode":2,"RootFilesystem":1,"LedgerFilesystem":3,"LedgerInode":4}`,
		`{"rootfilesystem":1,"RootInode":2,"LedgerFilesystem":3,"LedgerInode":4}`,
		`{"RootDevice":1,"RootInode":2,"LedgerDevice":3}`,
	} {
		if err := json.Unmarshal([]byte(bad), &i); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	// The same four numbers in the two forms are two identities.
	if (Identity{version1: true, device: identityV1{1, 2, 3, 4}}) == (Identity{RootFilesystem: 1, RootInode: 2, LedgerFilesystem: 3, LedgerInode: 4}) {
		t.Fatal("a version 1 pin equals a version 2 pin")
	}
}

func TestFilesystemIdentifierWords(t *testing.T) {
	const lowest = -1 << 31
	for _, tc := range []struct {
		words [2]int32
		want  uint64
	}{
		{[2]int32{0, 0}, 0},
		{[2]int32{1, 2}, 0x00000001_00000002},
		{[2]int32{-1, 0}, 0xffffffff_00000000},
		{[2]int32{0, -1}, 0x00000000_ffffffff},
		{[2]int32{lowest, 1}, 0x80000000_00000001},
		{[2]int32{1, lowest}, 0x00000001_80000000},
		{[2]int32{lowest, lowest}, 0x80000000_80000000},
	} {
		var st unix.Statfs_t
		st.Fsid.Val = tc.words
		if got := fsidOf(st); got != tc.want {
			t.Fatalf("%v gives %#x, want %#x", tc.words, got, tc.want)
		}
	}
}

func TestRootDigestNamesThePinVersion(t *testing.T) {
	if got := rootDigest(goldenIdentity()); got != goldenDigest {
		t.Fatal("the version 1 digest changed:", got)
	}
	i := Identity{RootFilesystem: 31, RootInode: 257, LedgerFilesystem: 31, LedgerInode: 258}
	raw := []byte("ataniq.enrollment.root-identity.v2\x00")
	for _, v := range []uint64{31, 257, 31, 258} {
		raw = binary.BigEndian.AppendUint64(raw, v)
	}
	sum := sha256.Sum256(raw)
	if got := rootDigest(i); got != hex.EncodeToString(sum[:]) || got == goldenDigest {
		t.Fatal("version 2 digest", got)
	}
}

// TestNewRecordsHoldNoDeviceNumber reads the three records of a new enrollment
// and compares their pins with the numbers of the files themselves.
func TestNewRecordsHoldNoDeviceNumber(t *testing.T) {
	f := setup(t)
	p, err := f.prepare(nil)
	check(t, err)
	var fs unix.Statfs_t
	check(t, unix.Statfs(f.ledgerPath(), &fs))
	want := Identity{RootFilesystem: fsidOf(fs), RootInode: stat(t, f.root.Path).Ino, LedgerFilesystem: fsidOf(fs), LedgerInode: stat(t, f.ledgerPath()).Ino}
	ceremony := contents(t, f.preparedPath())
	receipt, err := Submit(f.ctx, f.w.Administration(), p)
	check(t, err)
	f.b, err = Finalize(f.ctx, f.root, p, receipt, pub(f.witness))
	check(t, err)
	binding, err := EncodeBinding(f.b)
	check(t, err)
	if !bytes.HasPrefix(binding, []byte(`{"version":2,`)) {
		t.Fatalf("binding %.20s", binding)
	}
	for name, raw := range map[string][]byte{"ceremony": ceremony, "genesis": contents(t, f.receiptPath()), "binding": binding} {
		if bytes.Count(raw, []byte(pinV2(want))) != 1 || bytes.Contains(raw, []byte(`Device"`)) {
			t.Fatalf("the %s record does not hold the pin %s: %s", name, pinV2(want), raw)
		}
	}
}

// TestVersion2SurvivesReboot: the device number of the store changes at every
// step of a home's life and nothing refuses.
func TestVersion2SurvivesReboot(t *testing.T) {
	for _, point := range []string{"prepare.reserved", "prepare.pinned", "header.dir-synced"} {
		t.Run("ceremony "+point, func(t *testing.T) {
			f := setup(t)
			_, err := f.prepare(cut(point))
			if !errors.Is(err, errCut) {
				t.Fatal(err)
			}
			reboot(t)
			p, err := ResumePrepared(f.ctx, f.root)
			check(t, err)
			receipt, err := Submit(f.ctx, f.w.Administration(), p)
			check(t, err)
			reboot(t)
			f.b, err = Finalize(f.ctx, f.root, p, receipt, pub(f.witness))
			check(t, err)
			reboot(t)
			f.open(t, nil)
		})
	}
	t.Run("enrolled", func(t *testing.T) {
		f, path := newHome(t)
		before := contents(t, path)
		for i, project := range []string{"one", "two"} {
			reboot(t)
			b, err := ReadBinding(path)
			check(t, err)
			_, head, err := ReadLocalStatus(f.root, pub(f.home), &b)
			check(t, err)
			if head.Sequence != uint64(i) {
				t.Fatal("head", head)
			}
			f.b = b
			s := f.open(t, nil)
			check(t, appendOnly(f.ctx, s, f.seed(t, s, project)))
			check(t, s.Close())
			f.release(t)
		}
		if !bytes.Equal(before, contents(t, path)) {
			t.Fatal("the binding was rewritten")
		}
	})
	t.Run("torn first stage", func(t *testing.T) {
		f, path := newHome(t)
		put(t, filepath.Join(f.root.Path, stageName), []byte("{"))
		reboot(t)
		for _, binding := range []string{path, ""} {
			pending, err := PendingForRestart(f.root, binding, f.slot, f.b.Epoch, pub(f.home), pub(f.witness))
			check(t, err)
			if pending != nil {
				t.Fatal("a torn stage was restored")
			}
		}
		f.open(t, nil)
	})
}

// TestVersion2RefusesAnotherStore: another identifier or inode, of the root or
// of the ledger alone, refuses at every reader of the pin. It stands for a
// snapshot, a copy or another filesystem at the enrolled path.
func TestVersion2RefusesAnotherStore(t *testing.T) {
	identifier := func(root bool) func(*testing.T) {
		return func(t *testing.T) {
			onStatfs(t, func(directory bool, st *unix.Statfs_t) error {
				if directory == root {
					st.Fsid.Val[1] ^= 1
				}
				return nil
			})
		}
	}
	inode := func(kind uint32) func(*testing.T) {
		return func(t *testing.T) {
			onStat(t, func(st *syscall.Stat_t) {
				if st.Mode&syscall.S_IFMT == kind {
					st.Ino++
				}
			})
		}
	}
	for _, tc := range []struct {
		name   string
		change func(*testing.T)
	}{
		{"root identifier", identifier(true)}, {"ledger identifier", identifier(false)},
		{"root inode", inode(syscall.S_IFDIR)}, {"ledger inode", inode(syscall.S_IFREG)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Run("enrolled", func(t *testing.T) {
				f, path := newHome(t)
				put(t, filepath.Join(f.root.Path, stageName), []byte("{"))
				state := f.state(t)
				tc.change(t)
				_, err := ReadBinding(path)
				want(t, err, IdentityMismatch)
				f.refused(t, IdentityMismatch)
				_, _, err = ReadLocalStatus(f.root, pub(f.home), &f.b)
				want(t, err, IdentityMismatch)
				_, err = PendingForRestart(f.root, path, f.slot, f.b.Epoch, pub(f.home), pub(f.witness))
				want(t, err, IdentityMismatch)
				_, err = PendingForRestart(f.root, "", f.slot, f.b.Epoch, pub(f.home), pub(f.witness))
				want(t, err, Interrupted)
				if f.state(t) != state {
					t.Fatal("the witness changed")
				}
			})
			for _, point := range []string{"prepare.reserved", "prepare.pinned", ""} {
				t.Run("prepared "+point, func(t *testing.T) {
					f := setup(t)
					p, err := f.prepare(cut(point))
					if point != "" && !errors.Is(err, errCut) || point == "" && err != nil {
						t.Fatal(err)
					}
					tc.change(t)
					_, err = ResumePrepared(f.ctx, f.root)
					want(t, err, IdentityMismatch)
					if point == "" {
						receipt, err := Submit(f.ctx, f.w.Administration(), p)
						check(t, err)
						_, err = Finalize(f.ctx, f.root, p, receipt, pub(f.witness))
						want(t, err, IdentityMismatch)
					}
				})
			}
		})
	}
}

// TestUnreadableIdentifierIsNotACopy: a failed fstatfs says so for a version 2
// store, and does not matter to a version 1 store.
func TestUnreadableIdentifierIsNotACopy(t *testing.T) {
	f, path := newHome(t)
	prepared := setup(t)
	_, err := prepared.prepare(nil)
	check(t, err)
	old, oldPath, _ := oldHome(t)
	onStatfs(t, func(bool, *unix.Statfs_t) error { return syscall.EIO })
	_, err = ReadBinding(path)
	want(t, err, Insecure)
	if !errors.Is(err, syscall.EIO) {
		t.Fatal(err)
	}
	f.refused(t, Insecure)
	_, err = ResumePrepared(f.ctx, prepared.root)
	want(t, err, Insecure)
	_, err = ReadBinding(oldPath)
	check(t, err)
	old.open(t, nil)
}

func TestPrepareNeedsAnIdentifier(t *testing.T) {
	for _, tc := range []struct {
		name string
		zero func(directory bool) bool
		err  error
	}{
		{"none", func(bool) bool { return true }, nil},
		{"none for the root", func(directory bool) bool { return directory }, nil},
		{"none for the ledger", func(directory bool) bool { return !directory }, nil},
		{"unreadable", func(bool) bool { return false }, syscall.EIO},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			onStatfs(t, func(directory bool, st *unix.Statfs_t) error {
				if tc.zero(directory) {
					st.Fsid = unix.Fsid{}
				}
				return tc.err
			})
			_, err := f.prepare(nil)
			want(t, err, Insecure)
			if tc.err == nil && !strings.Contains(err.Error(), "the filesystem gives no identifier") || !errors.Is(err, tc.err) && tc.err != nil {
				t.Fatal(err)
			}
			files, err := os.ReadDir(f.root.Path)
			check(t, err)
			if len(files) != 0 {
				t.Fatal("a refused prepare wrote", files)
			}
		})
	}
}

// TestVersion1StoreStillRuns: a store started from a version 1 binding starts,
// advances past its genesis record and starts again, and its binding stays as
// it was.
func TestVersion1StoreStillRuns(t *testing.T) {
	f, path, _ := oldHome(t)
	before := contents(t, path)
	// A torn first stage makes both starts read the genesis record.
	put(t, filepath.Join(f.root.Path, stageName), []byte("{"))
	for _, binding := range []string{path, ""} {
		_, err := PendingForRestart(f.root, binding, f.slot, f.b.Epoch, pub(f.home), pub(f.witness))
		check(t, err)
	}
	for i, project := range []string{"one", "two"} {
		_, head, err := ReadLocalStatus(f.root, pub(f.home), &f.b)
		check(t, err)
		if head.Sequence != uint64(i) {
			t.Fatal("head", head)
		}
		s := f.open(t, nil)
		check(t, appendOnly(f.ctx, s, f.seed(t, s, project)))
		check(t, s.Close())
		f.release(t)
	}
	if !bytes.Equal(before, contents(t, path)) {
		t.Fatal("the version 1 binding was rewritten")
	}
}

func TestVersion1StoreReclaims(t *testing.T) {
	f, _, _ := oldHome(t)
	c := &crashed{fixture: f, t: t, now: time.Unix(1_800_000_000, 0), head: cp.LaunchHead{LogID: "launch-log", Sequence: 5, ChainHash: strings.Repeat("a", 64)}}
	f.w.SetClock(func() time.Time { return c.now })
	f.w.SetNoticeReady(true)
	c.next()
	c.policy(true)
	c.interrupt("project")
	c.next()
	c.open(nil)
	if c.rec.count("reclaim") != 1 {
		t.Fatal("calls", c.rec.calls)
	}
	raw := []byte("ataniq.enrollment.root-identity.v1\x00")
	r, l := stat(t, f.root.Path), stat(t, f.ledgerPath())
	for _, v := range []uint64{uint64(r.Dev), r.Ino, uint64(l.Dev), l.Ino} {
		raw = binary.BigEndian.AppendUint64(raw, v)
	}
	sum := sha256.Sum256(raw)
	if got := c.rec.reclaims[0].Local.RootDigest; got != hex.EncodeToString(sum[:]) {
		t.Fatal("version 1 root digest", got)
	}
}

// inOrder requires each part of an owner's step after the one before it.
func inOrder(t *testing.T, text string, parts ...string) {
	t.Helper()
	rest := text
	for _, part := range parts {
		_, after, found := strings.Cut(rest, part)
		if !found {
			t.Fatalf("no %q in its place in %q", part, text)
		}
		rest = after
	}
}

// TestIdentityMismatchAction: the reason has more causes than a changed device
// number and a retirement cannot be undone, so the check comes before it. The
// members it names for the version 1 check are those of a version 1 document,
// and the step gives that check to no other binding.
func TestIdentityMismatchAction(t *testing.T) {
	var doc struct {
		Binding struct{ Identity map[string]uint64 }
	}
	check(t, json.Unmarshal(golden(t, "binding.json"), &doc))
	for _, name := range []string{"RootDevice", "RootInode", "LedgerDevice", "LedgerInode"} {
		if _, found := doc.Binding.Identity[name]; !found {
			t.Fatal("a version 1 binding has no", name)
		}
	}
	step := Action(refuse(IdentityMismatch, nil))
	inOrder(t, step,
		"the root is not the enrolled one, or a key, the ledger header, the launch log or the witness's slot does not match",
		"a plain copy, a btrfs snapshot or another filesystem", "keep it as evidence",
		"cannot be undone", "the check for your binding first",
		"A version 2 binding on ext4 or btrfs", "do not retire a version 2 home for this refusal", "not sure which filesystem holds the root", "reconcile",
		"On some filesystems the identifier follows the block device number", "for example xfs, vfat and f2fs",
		"A version 2 binding on one of them also refuses when a reboot changed that number", "a block-level copy on another device", "docs/home.md",
		"A version 1 binding", "a block-level copy on another device",
		"stat -c %d and stat -c %i", "state root and of its ledger file",
		"RootDevice, RootInode, LedgerDevice and LedgerInode",
		"If either inode differs, or a device is the same, do not retire", "reconcile",
		"If both inodes match, only the devices differ and the path holds the original, not a snapshot or a block-level copy", "retire that home")
	// The rule is the device number, not one filesystem, and retiring is never
	// the default for a reader with such a filesystem or an unsure one.
	for _, part := range []string{"but xfs", "binding on xfs", "retire it", "retire the home"} {
		if strings.Contains(step, part) {
			t.Fatalf("the step names one filesystem or makes retiring the default (%q): %q", part, step)
		}
	}
	others, _, _ := strings.Cut(step, "A version 1 binding")
	for _, part := range []string{"stat -c", "RootDevice", ", retire that home"} {
		if strings.Contains(others, part) {
			t.Fatalf("the step gives %q to other bindings than version 1: %q", part, others)
		}
	}
}

func TestVersion1RefusesAnotherStore(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*syscall.Stat_t)
	}{
		{"device", func(st *syscall.Stat_t) { st.Dev += 2 }},
		{"root device", func(st *syscall.Stat_t) {
			if st.Mode&syscall.S_IFMT == syscall.S_IFDIR {
				st.Dev += 2
			}
		}},
		{"ledger device", func(st *syscall.Stat_t) {
			if st.Mode&syscall.S_IFMT == syscall.S_IFREG {
				st.Dev += 2
			}
		}},
		{"inode", func(st *syscall.Stat_t) { st.Ino++ }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, path, receipt := oldHome(t)
			_, p := goldenCeremony(t)
			put(t, filepath.Join(f.root.Path, stageName), []byte("{"))
			before, state := contents(t, path), f.state(t)
			onStat(t, tc.change)
			_, err := ReadBinding(path)
			want(t, err, IdentityMismatch)
			f.refused(t, IdentityMismatch)
			_, _, err = ReadLocalStatus(f.root, pub(f.home), &f.b)
			want(t, err, IdentityMismatch)
			_, err = PendingForRestart(f.root, path, f.slot, f.b.Epoch, pub(f.home), pub(f.witness))
			want(t, err, IdentityMismatch)
			_, err = PendingForRestart(f.root, "", f.slot, f.b.Epoch, pub(f.home), pub(f.witness))
			want(t, err, Interrupted)
			_, err = Finalize(f.ctx, f.root, p, receipt, pub(f.witness))
			want(t, err, IdentityMismatch)
			if !bytes.Equal(before, contents(t, path)) || f.state(t) != state {
				t.Fatal("a refusal changed the binding or the witness")
			}
		})
	}
}

// TestVersion1CeremonyIsRefused: a ceremony that an earlier version prepared
// cannot be resumed or finalized. The owner starts again in a new root, and
// everything stays where it was.
func TestVersion1CeremonyIsRefused(t *testing.T) {
	for _, name := range []string{preparedName, reservationName} {
		t.Run(name, func(t *testing.T) {
			f, p := goldenSetup(t)
			pin := pinV1(t, f.root.Path, f.ledgerPath())
			path := filepath.Join(f.root.Path, name)
			if name == reservationName {
				// Cut before the header: the reservation is the only file.
				check(t, os.Rename(f.ledgerPath(), path))
			}
			ceremony, _ := goldenCeremony(t)
			raw := replace(t, ceremony, goldenPin, pin)
			put(t, path, raw)
			receipt, err := Submit(f.ctx, f.w.Administration(), p)
			check(t, err)
			files, err := os.ReadDir(f.root.Path)
			check(t, err)
			_, err = ResumePrepared(f.ctx, f.root)
			want(t, err, EnrollmentFailed)
			if !strings.Contains(Action(err), "start the ceremony again in a new empty root") {
				t.Fatal("owner action", Action(err))
			}
			_, err = Finalize(f.ctx, f.root, p, receipt, pub(f.witness))
			if name == preparedName {
				want(t, err, EnrollmentFailed)
				if !strings.Contains(Action(err), "start the ceremony again in a new empty root") {
					t.Fatal("owner action", Action(err))
				}
			} else {
				want(t, err, Unknown) // finalize never read a reservation
			}
			_, err = f.prepare(nil)
			want(t, err, Occupied)
			after, err := os.ReadDir(f.root.Path)
			check(t, err)
			if len(after) != len(files) || !bytes.Equal(raw, contents(t, path)) {
				t.Fatal("the refusal changed the root", after)
			}
		})
	}
}

// TestRecoverableEnrollmentIsNotAbandoned: Enroll gives the same reason for a
// failure that the owner can still recover, so that failure must not carry the
// step to start again.
func TestRecoverableEnrollmentIsNotAbandoned(t *testing.T) {
	for _, tc := range []struct {
		name string
		fail func(*fixture) error
	}{
		{"lost reply", func(f *fixture) error { f.w.LoseNextReply(); return f.enroll(nil) }},
		{"cut after the registration", func(f *fixture) error { return f.enroll(cut("enroll.registered")) }},
		{"cut before the header", func(f *fixture) error { return f.enroll(cut("prepare.reserved")) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			err := tc.fail(f)
			want(t, err, EnrollmentFailed)
			if got := Action(err); got != "" {
				t.Fatal("told the owner to abandon the ceremony:", got)
			}
			p, err := ResumePrepared(f.ctx, f.root)
			check(t, err)
			receipt, err := Submit(f.ctx, f.w.Administration(), p)
			check(t, err)
			f.b, err = Finalize(f.ctx, f.root, p, receipt, pub(f.witness))
			check(t, err)
			f.open(t, nil)
		})
	}
	t.Run("busy root", func(t *testing.T) {
		f := setup(t)
		held, err := f.root.lock(nil)
		check(t, err)
		err = f.enroll(nil)
		want(t, err, EnrollmentFailed)
		if got := Action(err); got != "" {
			t.Fatal("told the owner to abandon the root:", got)
		}
		check(t, held.close())
		check(t, f.enroll(nil))
	})
}

// TestVersion1BindingIsNeverWritten: a repeated finalize of an enrolled version
// 1 home still finds its own binding, and a lost one is not made again.
func TestVersion1BindingIsNeverWritten(t *testing.T) {
	f, path, receipt := oldHome(t)
	_, p := goldenCeremony(t)
	b, err := Finalize(f.ctx, f.root, p, receipt, pub(f.witness))
	check(t, err)
	if !reflect.DeepEqual(b, f.b) {
		t.Fatal("the binding of the genesis record is not the one on disk")
	}
	before := contents(t, path)
	if err = WriteBinding(path, b); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	if !bytes.Equal(before, contents(t, path)) {
		t.Fatal("the version 1 binding was rewritten")
	}
	lost := filepath.Join(t.TempDir(), "binding")
	err = WriteBinding(lost, b)
	want(t, err, EnrollmentFailed)
	if !strings.Contains(Action(err), "start the ceremony again in a new empty root") {
		t.Fatal("owner action", Action(err))
	}
	// The home is enrolled, so the file is looked for before anything is given up.
	inOrder(t, Action(err), "already enrolled", "configured binding path is right", "not moved",
		"restore that file from its backup", "never have been written", "Only if it is truly lost or was never written", "retire")
	if errors.Is(err, errOldCeremony) || !strings.Contains(err.Error(), "not at the configured path") {
		t.Fatal(err)
	}
	if _, err = os.Lstat(lost); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a version 1 binding was written", err)
	}
	_, err = EncodeBinding(b)
	want(t, err, EnrollmentFailed)
	if !errors.Is(err, errOldEncode) || errors.Is(err, errOldCeremony) || Action(err) != "" {
		t.Fatal("encoding a version 1 binding gave", err)
	}
	if !strings.Contains(err.Error(), "never written again") {
		t.Fatal(err)
	}
}

func TestMixedVersionsRefuse(t *testing.T) {
	// Each home gets the genesis record it would have in the other version.
	other := func(t *testing.T, f *fixture) (old, now string) {
		t.Helper()
		var fs unix.Statfs_t
		check(t, unix.Statfs(f.root.Path, &fs))
		old = pinV1(t, f.root.Path, f.ledgerPath())
		now = pinV2(Identity{RootFilesystem: fsidOf(fs), RootInode: stat(t, f.root.Path).Ino, LedgerFilesystem: fsidOf(fs), LedgerInode: stat(t, f.ledgerPath()).Ino})
		return old, now
	}
	refused := func(t *testing.T, f *fixture, path string) {
		t.Helper()
		f.refused(t, Interrupted)
		put(t, filepath.Join(f.root.Path, stageName), []byte("{"))
		f.refused(t, Interrupted)
		_, err := PendingForRestart(f.root, path, f.slot, f.b.Epoch, pub(f.home), pub(f.witness))
		want(t, err, Interrupted)
	}
	t.Run("version 1 binding and version 2 genesis", func(t *testing.T) {
		f, path, _ := oldHome(t)
		old, now := other(t, f)
		put(t, f.receiptPath(), replace(t, contents(t, f.receiptPath()), old, now))
		refused(t, f, path)
	})
	t.Run("version 2 binding and version 1 genesis", func(t *testing.T) {
		f, path := newHome(t)
		old, now := other(t, f)
		put(t, f.receiptPath(), replace(t, contents(t, f.receiptPath()), now, old))
		refused(t, f, path)
	})
	t.Run("version 2 ceremony and version 1 genesis", func(t *testing.T) {
		f := setup(t)
		p, err := f.prepare(nil)
		check(t, err)
		receipt, err := Submit(f.ctx, f.w.Administration(), p)
		check(t, err)
		_, err = finalize(f.ctx, f.root, p, receipt, pub(f.witness), cut("enroll.receipt-synced"))
		if !errors.Is(err, errCut) {
			t.Fatal(err)
		}
		old, now := other(t, f)
		put(t, f.receiptPath(), replace(t, contents(t, f.receiptPath()), now, old))
		_, err = Finalize(f.ctx, f.root, p, receipt, pub(f.witness))
		want(t, err, IdentityMismatch)
	})
	t.Run("document version and pin", func(t *testing.T) {
		f, path, _ := oldHome(t)
		old, now := other(t, f)
		raw := contents(t, path)
		v2 := replace(t, replace(t, raw, old, now), `"version":1`, `"version":2`)
		// The same store does have a valid version 2 document.
		_, err := DecodeBinding(v2)
		check(t, err)
		for _, bad := range [][]byte{
			replace(t, raw, `"version":1`, `"version":2`), replace(t, v2, `"version":2`, `"version":1`),
			replace(t, v2, `"version":2`, `"version":3`), replace(t, raw, `"version":1`, `"version":0`),
		} {
			if _, err := DecodeBinding(bad); !errors.Is(err, cp.ErrRefused) {
				t.Fatal("mixed document", err)
			}
		}
	})
}
