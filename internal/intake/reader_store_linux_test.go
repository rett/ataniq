//go:build linux

package intake

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/intake/verify"
)

// dirWithMode makes a folder with exactly this mode, setgid bit included.
func dirWithMode(t *testing.T, mode uint32) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "records")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	setMode(t, dir, mode)
	return dir
}

// setMode sets the mode and requires that the system kept all of it.
func setMode(t *testing.T, path string, mode uint32) {
	t.Helper()
	if err := unix.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	if st := statOf(t, path); st.Mode&0o7777 != mode {
		t.Fatalf("%s has mode %04o, want %04o", path, st.Mode&0o7777, mode)
	}
}

func statOf(t *testing.T, path string) unix.Stat_t {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		t.Fatal(err)
	}
	return st
}

// otherGroup gives the folder a group of this process that is not the one a
// new file gets by itself, so that a test can tell the two apart. Without such
// a group the folder keeps its own.
func otherGroup(t *testing.T, dir string) {
	t.Helper()
	groups, err := os.Getgroups()
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range groups {
		if g != os.Getegid() && os.Chown(dir, -1, g) == nil {
			return
		}
	}
	t.Log("no second group: the group of a record is the one of the process")
}

// newReadersStore makes a folder in the readers' form and opens it for writing.
func newReadersStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := dirWithMode(t, readersFolderMode)
	s, err := OpenStoreForReaders(dir)
	if err != nil {
		t.Fatalf("OpenStoreForReaders: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s, dir
}

// openReadOnly opens the folder of this account as a reader does.
func openReadOnly(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := OpenStoreReadOnly(dir, uint32(os.Geteuid()))
	if err != nil {
		t.Fatalf("OpenStoreReadOnly: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// sampleIntake is a well-formed intake record that holds ver.
func sampleIntake(ver VerificationRecord) IntakeRecord {
	return IntakeRecord{Version: recordVersion, Time: testNow, Project: testProject,
		TargetRef: upstreamRef, TipRef: leadRef, Base: idOf('c'), Tip: ver.Tip,
		ReviewDigest: strings.Repeat("d", 64), Verification: ver}
}

// TestOpenStoreReadersFolder: in the readers' form a record can be read by the
// folder's group and the raw output cannot, whatever the umask. The two forms
// of a folder are not taken for each other, and the owner's form keeps its
// modes.
func TestOpenStoreReadersFolder(t *testing.T) {
	// fill writes one record of each kind and requires these modes and the
	// folder's group.
	fill := func(t *testing.T, s *Store, dir string, record uint32) {
		t.Helper()
		ver, err := s.PutVerification(testProject, passResult(idOf('a')), testGates)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.putIntake(sampleIntake(ver)); err != nil {
			t.Fatal(err)
		}
		names := mustReadDir(t, dir)
		if len(names) != 3 {
			t.Fatalf("files %q, want two records and an output", names)
		}
		group := statOf(t, dir).Gid
		for _, n := range names {
			want := record
			if strings.HasSuffix(n, ".out") {
				want = 0o600
			}
			if st := statOf(t, filepath.Join(dir, n)); st.Mode&0o7777 != want || st.Gid != group {
				t.Errorf("%s has mode %04o and group %d, want %04o and %d", n, st.Mode&0o7777, st.Gid, want, group)
			}
		}
	}
	for _, umask := range []int{0, 0o022, 0o077, 0o777} {
		t.Run(fmt.Sprintf("umask %04o", umask), func(t *testing.T) {
			dir := dirWithMode(t, 0o700)
			otherGroup(t, dir)
			setMode(t, dir, 0o2750)
			owner := dirWithMode(t, 0o700)
			s, err := OpenStoreForReaders(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			own := openTestStore(t, owner)
			old := unix.Umask(umask)
			defer unix.Umask(old)
			fill(t, s, dir, 0o640)
			fill(t, own, owner, 0o600)
			for name, st := range map[string]*Store{"the writer": s, "a reader": openReadOnly(t, dir)} {
				vers, err := st.Verifications(idOf('a'))
				if err != nil || len(vers) != 1 || !vers[0].passing() {
					t.Errorf("%s: %v, verification records %+v", name, err, vers)
				}
				if ins, err := st.Intakes(); err != nil || len(ins) != 1 || ins[0].Tip != idOf('a') {
					t.Errorf("%s: %v, intake records %+v", name, err, ins)
				}
			}
		})
	}

	if s, err := OpenStore(dirWithMode(t, 0o2750)); !errors.Is(err, ErrStore) || !strings.Contains(err.Error(), "mode 2750, not 0700") {
		t.Errorf("OpenStore of a readers' folder: %v, %v", s, err)
	}
	for _, mode := range []uint32{0o700, 0o750, 0o2700, 0o2770, 0o2755, 0o3750} {
		s, err := OpenStoreForReaders(dirWithMode(t, mode))
		if !errors.Is(err, ErrStore) || !strings.Contains(err.Error(), fmt.Sprintf("mode %04o, not 2750", mode)) {
			t.Errorf("OpenStoreForReaders of mode %04o: %v, %v", mode, s, err)
		}
	}
}

// TestOpenStoreReadOnlyRefusals: another owner, another mode, a symlink and a
// path that is not absolute.
func TestOpenStoreReadOnlyRefusals(t *testing.T) {
	me := uint32(os.Geteuid())
	good := dirWithMode(t, 0o2750)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	type refusal struct {
		dir   string
		owner uint32
		word  string
	}
	cases := map[string]refusal{
		"another owner": {good, me + 1, fmt.Sprintf("owned by the user id %d, not %d", me, me+1)},
		"a symlink":     {link, me, "beneath"},
		"relative":      {"records", me, "absolute"},
		"not clean":     {good + "/.", me, "clean"},
		"missing":       {good + "-missing", me, "no such file"},
	}
	for _, mode := range []uint32{0o700, 0o750, 0o2770, 0o2755} {
		name := fmt.Sprintf("mode %04o", mode)
		cases[name] = refusal{dirWithMode(t, mode), me, name + ", not 2750"}
	}
	for name, c := range cases {
		if s, err := OpenStoreReadOnly(c.dir, c.owner); !errors.Is(err, ErrStore) || !strings.Contains(err.Error(), c.word) {
			t.Errorf("%s: %v, %v, want an ErrStore that says %q", name, s, err, c.word)
		}
	}
	openReadOnly(t, good)
}

// TestReadOnlyStoreWritesNothing: a read-only Store refuses both writes, also
// for the owner of the folder, and does not wait for the lock to say so. It
// reads while another Store holds the lock.
func TestReadOnlyStoreWritesNothing(t *testing.T) {
	w, dir := newReadersStore(t)
	ver, err := w.PutVerification(testProject, passResult(idOf('a')), testGates)
	if err != nil {
		t.Fatal(err)
	}
	ro := openReadOnly(t, dir)
	before := mustReadDir(t, dir)
	refused := func(when string) {
		t.Helper()
		_, err := ro.PutVerification(testProject, passResult(idOf('b')), testGates)
		for what, err := range map[string]error{"PutVerification": err, "putIntake": ro.putIntake(sampleIntake(ver))} {
			if !errors.Is(err, ErrStore) || !strings.Contains(err.Error(), "read-only") {
				t.Errorf("%s, %s: %v, want an ErrStore that says read-only", when, what, err)
			}
		}
		if after := mustReadDir(t, dir); !slices.Equal(after, before) {
			t.Errorf("%s: files %q, want %q", when, after, before)
		}
	}
	refused("the lock is free")
	unlock, err := w.lock()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	within(t, "a read-only Store while the lock is held", func() {
		refused("the lock is held")
		if vers, err := ro.Verifications(idOf('a')); err != nil || len(vers) != 1 {
			t.Errorf("reading while the lock is held: %v, %+v", err, vers)
		}
	})
}

// checksRig is a rig whose verification records another store holds: writer is
// how the account of the checks opens it, and reader how the integration does.
type checksRig struct {
	*rig
	writer, reader *Store
	checksDir      string
}

func newChecksRig(t *testing.T, g *rig) *checksRig {
	t.Helper()
	w, dir := newReadersStore(t)
	return &checksRig{rig: g, writer: w, reader: openReadOnly(t, dir), checksDir: dir}
}

// check stores a result for the lead's tip in the second store.
func (g *checksRig) check(mod func(*verify.Result)) VerificationRecord {
	g.t.Helper()
	res := passResult(g.tip)
	if mod != nil {
		mod(&res)
	}
	rec, err := g.writer.PutVerification(testProject, res, testGates)
	if err != nil {
		g.t.Fatal(err)
	}
	return rec
}

// twoStores makes req read the checks from the second store.
func (g *checksRig) twoStores(req IntegrateRequest) IntegrateRequest {
	req.Verifications = g.reader
	return req
}

// TestIntegrateReadsChecksFromTheSecondStore: with Verifications set, a pass
// counts from there alone, the intake record goes into Store, and nothing is
// written into Verifications. What cannot be read there stops the integration,
// and so does a Store that cannot take the record.
func TestIntegrateReadsChecksFromTheSecondStore(t *testing.T) {
	build := func(t *testing.T) (*checksRig, IntegrateRequest) {
		s := flaggedScene(t)
		g := newChecksRig(t, newRig(t, s))
		return g, g.twoStores(g.req(s.inspect()))
	}
	t.Run("a pass there", func(t *testing.T) {
		g, req := build(t)
		pass := g.check(func(r *verify.Result) { r.Output = []byte("exchange-sample-marker\n") })
		before := mustReadDir(t, g.checksDir)
		// Another number than the caller's, so that the record's number can
		// only come from the Store.
		other := uint32(os.Geteuid()) + 7
		g.reader.owner = other
		ret, err := Integrate(context.Background(), g.source(), req)
		if err != nil {
			t.Fatal(err)
		}
		if got := g.id(upstreamRef); got != g.tip {
			t.Errorf("the target is at %s, want %s", got, g.tip)
		}
		recs := g.intakes()
		if len(recs) != 1 || recs[0].Tip != g.tip || recs[0].Verification.OutputSHA256 != pass.OutputSHA256 {
			t.Errorf("intake records %+v, want one that holds %+v", recs, pass)
		}
		for what, rec := range map[string]IntakeRecord{"returned": ret, "stored": recs[0]} {
			if rec.VerificationOwner == nil || *rec.VerificationOwner != other {
				t.Errorf("the %s record holds the owner %v, want %d", what, rec.VerificationOwner, other)
			}
		}
		if after := mustReadDir(t, g.checksDir); !slices.Equal(after, before) {
			t.Errorf("files of the second store %q, want %q", after, before)
		}
	})
	t.Run("Verifications is Store", func(t *testing.T) {
		// The pass is in the folder of the intake record itself, with or
		// without Verifications, and the record has no such member.
		for name, same := range map[string]bool{"set to Store": true, "not set": false} {
			t.Run(name, func(t *testing.T) {
				g, req := build(t)
				g.record(nil)
				req.Verifications = nil
				if same {
					req.Verifications = g.store
				}
				g.store.owner = uint32(os.Geteuid()) + 9
				ret, err := Integrate(context.Background(), g.source(), req)
				if err != nil {
					t.Fatal(err)
				}
				recs := g.intakes()
				if len(recs) != 1 || ret.VerificationOwner != nil || recs[0].VerificationOwner != nil {
					t.Errorf("returned %v, stored %+v, want no owner", ret.VerificationOwner, recs)
				}
				files, err := filepath.Glob(filepath.Join(g.dir, "*-intake-*.json"))
				if err != nil || len(files) != 1 {
					t.Fatalf("%v, intake files %q", err, files)
				}
				if data, err := os.ReadFile(files[0]); err != nil || strings.Contains(string(data), "verification_owner") {
					t.Errorf("%v, the file holds the member:\n%s", err, data)
				}
			})
		}
	})
	t.Run("an owner that is no account", func(t *testing.T) {
		// The member is in the record before the move, where its form and
		// size are checked, so a number that is no account stops it there.
		g, req := build(t)
		g.check(nil)
		g.reader.owner = 4294967295
		if err := g.refuse("no account", req); !errors.Is(err, ErrStore) || errors.Is(err, ErrRecordMissing) || !strings.Contains(err.Error(), "the verification owner is no account") {
			t.Errorf("%v, want an ErrStore from before the move that names the owner, not ErrRecordMissing", err)
		}
		if got := g.id(upstreamRef); got != g.base {
			t.Errorf("the target is at %s, want %s", got, g.base)
		}
	})
	t.Run("a pass in Store alone", func(t *testing.T) {
		g, req := build(t)
		g.record(nil)
		if err := g.refuse("a pass in Store alone", req); !errors.Is(err, ErrNotVerified) {
			t.Errorf("%v, want ErrNotVerified", err)
		}
	})
	t.Run("a failure there and a later pass in Store", func(t *testing.T) {
		g, req := build(t)
		g.check(func(r *verify.Result) { r.Passed, r.Exit = false, 2 })
		g.record(nil)
		if err := g.refuse("a failure there", req); !errors.Is(err, ErrNotVerified) {
			t.Errorf("%v, want ErrNotVerified", err)
		}
	})
	t.Run("a malformed record there", func(t *testing.T) {
		g, req := build(t)
		g.check(nil)
		name := writeRecord(t, g.checksDir, "20300101T000000.000000000Z", "verification", "{broken")
		if err := g.refuse("a malformed record", req); !errors.Is(err, ErrStore) || errors.Is(err, ErrNotVerified) || !strings.Contains(err.Error(), name) {
			t.Errorf("%v, want an ErrStore that names %s", err, name)
		}
	})
	t.Run("a record there that may not be opened", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root opens every file")
		}
		g, req := build(t)
		g.check(nil)
		if err := os.Chmod(only(t, g.checksDir, ".json"), 0); err != nil {
			t.Fatal(err)
		}
		if err := g.refuse("a closed record", req); !errors.Is(err, os.ErrPermission) || !errors.Is(err, ErrStore) || errors.Is(err, ErrNotVerified) {
			t.Errorf("%v, want an ErrStore for the permission and not ErrNotVerified", err)
		}
	})
	t.Run("a read-only Store", func(t *testing.T) {
		g, req := build(t)
		g.check(nil)
		req.Store = g.reader
		// An inspection would say that this branch does not exist.
		req.Review.BaseRef = "refs/heads/missing"
		for name, verifications := range map[string]*Store{"two stores": g.reader, "one store": nil} {
			req.Verifications = verifications
			if err := g.refuse(name, req); !errors.Is(err, ErrStore) || !strings.Contains(err.Error(), "read-only") {
				t.Errorf("%s: %v, want an ErrStore that says read-only", name, err)
			}
		}
	})
	t.Run("a Store that cannot be listed", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root lists every folder")
		}
		g, req := build(t)
		g.check(nil)
		setMode(t, g.dir, 0)
		_, err := Integrate(context.Background(), g.source(), req)
		setMode(t, g.dir, 0o700)
		if !errors.Is(err, ErrStore) || errors.Is(err, ErrRecordMissing) {
			t.Errorf("%v, want an ErrStore before the move", err)
		}
		if got := g.id(upstreamRef); got != g.base {
			t.Errorf("the target is at %s, want %s", got, g.base)
		}
	})
}

// TestIntegrateFailureInEitherStoreIsFinal: under a policy a failed check in
// either store is final, whatever passed later in both. With passes alone the
// same change is integrated. A record in Store that does not decode could be
// such a failure, so it stops the integration although both stores have a pass.
func TestIntegrateFailureInEitherStoreIsFinal(t *testing.T) {
	for name, c := range map[string]struct {
		inStore, inVerifications bool
		malformed                bool // Store has a record that does not decode
		want                     error
	}{
		"in Store":                       {inStore: true, want: ErrCheckFailed},
		"in Verifications":               {inVerifications: true, want: ErrCheckFailed},
		"in neither":                     {},
		"in a malformed record of Store": {malformed: true, want: ErrStore},
	} {
		t.Run(name, func(t *testing.T) {
			one, r := policyRig(t, "docs/a.md")
			g := newChecksRig(t, one)
			tree := g.id(g.tip + "^{tree}")
			if c.inStore {
				g.record(checked(tree, 2))
			}
			if c.inVerifications {
				g.check(checked(tree, 2))
			}
			g.record(checked(tree, 0))
			g.check(checked(tree, 0))
			req := g.twoStores(g.policyReq(r, FormOrdinary))
			if c.want == nil {
				if _, err := Integrate(context.Background(), g.source(), req); err != nil || g.id(upstreamRef) != g.tip {
					t.Errorf("%v, target at %s, want %s", err, g.id(upstreamRef), g.tip)
				}
				return
			}
			word := ""
			if c.malformed {
				word = writeRecord(t, g.dir, "20300101T000000.000000000Z", "verification", "{broken")
			}
			if err := g.refuse(name, req); !errors.Is(err, c.want) || errors.Is(err, ErrNotVerified) || !strings.Contains(err.Error(), word) {
				t.Errorf("%v, want %v that names %q", err, c.want, word)
			}
		})
	}
}

// TestIntegrateNeedsAStoreThatTakesARecord: what would stop the write of the
// intake record is found before the branch moves: a lock that another writer
// holds, and a newest name without a valid time.
func TestIntegrateNeedsAStoreThatTakesARecord(t *testing.T) {
	refused := func(t *testing.T, g *rig, req IntegrateRequest, word string) {
		t.Helper()
		_, err := Integrate(context.Background(), g.source(), req)
		if !errors.Is(err, ErrStore) || errors.Is(err, ErrRecordMissing) || !strings.Contains(err.Error(), word) {
			t.Errorf("%v, want an ErrStore from before the move that says %q", err, word)
		}
		if got := g.id(upstreamRef); got != g.base {
			t.Errorf("the target is at %s, want %s", got, g.base)
		}
	}
	t.Run("the lock is held", func(t *testing.T) {
		old := lockWait
		lockWait = 50 * time.Millisecond
		defer func() { lockWait = old }()
		s := flaggedScene(t)
		g := newRig(t, s)
		g.record(nil)
		req := g.req(s.inspect())
		unlock, err := openTestStore(t, g.dir).lock()
		if err != nil {
			t.Fatal(err)
		}
		refused(t, g, req, "holds the folder lock")
		unlock()
		if _, err := Integrate(context.Background(), g.source(), req); err != nil || g.id(upstreamRef) != g.tip {
			t.Errorf("after the lock was released: %v, target at %s", err, g.id(upstreamRef))
		}
	})
	t.Run("a name with no valid time", func(t *testing.T) {
		s := flaggedScene(t)
		g := newRig(t, s)
		g.record(nil)
		// An intake record, which no lookup of the checks opens.
		name := writeRecord(t, g.dir, "20309999T000000.000000000Z", "intake", "{}")
		refused(t, g, g.req(s.inspect()), name+" has no valid time")
	})
}

// TestStoreRefusesARecordItCouldNotRead: a verification record of exactly the
// size that is read is written and read back. One byte more is refused and
// nothing is written, and so is an intake record that is too large.
func TestStoreRefusesARecordItCouldNotRead(t *testing.T) {
	s, dir := newTestStore(t)
	put := func(arg int) (VerificationRecord, error) {
		gates := []verify.Gate{{Name: "test", Argv: []string{"make", strings.Repeat("x", arg)}}}
		res := passResult(idOf('a'))
		res.PlanDigest = verify.PlanDigest(gates)
		return s.PutVerification(testProject, res, gates)
	}
	if _, err := put(1); err != nil {
		t.Fatal(err)
	}
	fits := 1 + maxRecordBytes - int(statOf(t, only(t, dir, ".json")).Size)
	ver, err := put(fits)
	if err != nil {
		t.Fatalf("a record of %d bytes: %v", maxRecordBytes, err)
	}
	before := mustReadDir(t, dir)
	_, err = put(fits + 1)
	for what, err := range map[string]error{"a verification record": err, "an intake record": s.putIntake(sampleIntake(ver))} {
		if !errors.Is(err, ErrStore) || !strings.Contains(err.Error(), "more than 1048576") {
			t.Errorf("%s: %v, want an ErrStore that says more than 1048576", what, err)
		}
	}
	if after := mustReadDir(t, dir); !slices.Equal(after, before) {
		t.Errorf("files %q, want %q", after, before)
	}
	if vers, err := s.Verifications(idOf('a')); err != nil || len(vers) != 2 {
		t.Errorf("%v, %d records, want 2", err, len(vers))
	}
}

// TestIntegrateRefusesAnIntakeRecordTooLarge: a verification record that is
// small enough to be read can be too large inside the intake record, where a
// raw "<" is written as six bytes. That is found before the branch moves.
func TestIntegrateRefusesAnIntakeRecordTooLarge(t *testing.T) {
	const marker = "exchange-sample-marker"
	g := newRig(t, flaggedScene(t))
	gates := []verify.Gate{{Name: "test", Argv: []string{"make", marker}}}
	res := passResult(g.tip)
	res.PlanDigest = verify.PlanDigest(gates)
	if _, err := g.store.PutVerification(testProject, res, gates); err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(only(t, g.dir, ".json"))
	if err != nil {
		t.Fatal(err)
	}
	large := strings.Replace(string(text), marker, strings.Repeat("<", maxRecordBytes/4), 1)
	writeRecord(t, g.dir, "20300101T000000.000000000Z", "verification", large)
	r := g.inspect()
	if ver, err := NewestVerification(g.store, testProject, r); err != nil || len(ver.Gates[0].Argv[1]) != maxRecordBytes/4 {
		t.Fatalf("the large record is not the newest pass: %v", err)
	}
	before := mustReadDir(t, g.dir)
	if err := g.refuse("too large", g.req(r)); !errors.Is(err, ErrStore) || errors.Is(err, ErrRecordMissing) || !strings.Contains(err.Error(), "more than 1048576") {
		t.Errorf("%v, want an ErrStore from before the move that says more than 1048576", err)
	}
	if after := mustReadDir(t, g.dir); !slices.Equal(after, before) {
		t.Errorf("files %q, want %q", after, before)
	}
}

// TestIntakeRecordVerificationOwner: the number of the account is written and
// read back, also 0 and the largest that is an account. A record of the form
// before it reads with nil and is written with the same bytes. A value that is
// no number of an account is refused at read, and at write.
func TestIntakeRecordVerificationOwner(t *testing.T) {
	s, dir := newTestStore(t)
	ver, err := s.PutVerification(testProject, passResult(idOf('a')), testGates)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []uint32{0, 4294967294} {
		rec := sampleIntake(ver)
		rec.VerificationOwner = &n
		if err := s.putIntake(rec); err != nil {
			t.Fatalf("owner %d: %v", n, err)
		}
		data, err := json.Marshal(rec)
		if err != nil || !strings.Contains(string(data), fmt.Sprintf(`"verification_owner":%d`, n)) {
			t.Errorf("owner %d: %s, %v", n, data, err)
		}
		var back IntakeRecord
		if err := json.Unmarshal(data, &back); err != nil || back.VerificationOwner == nil || *back.VerificationOwner != n {
			t.Errorf("owner %d read back as %v, %v", n, back.VerificationOwner, err)
		}
	}
	stored, err := s.Intakes()
	if err != nil || len(stored) != 2 || *stored[0].VerificationOwner != 0 || *stored[1].VerificationOwner != 4294967294 {
		t.Errorf("stored records %+v, %v, want the owners 0 and 4294967294", stored, err)
	}

	// An intake record as the base wrote it.
	old := `{"version":1,"time":"2026-11-17T12:30:00Z","project":"ataniq",` +
		`"target_ref":"refs/heads/main","tip_ref":"refs/leads/role/heads/work",` +
		`"base":"` + idOf('c') + `","tip":"` + idOf('a') + `","review_digest":"` + strings.Repeat("d", 64) + `",` +
		`"commits":1,"paths":2,"signed_paths":["a.md"],"verification":{"version":1,"project":"ataniq",` +
		`"tip_ref":"refs/leads/role/heads/work","tip":"` + idOf('a') + `","plan_digest":"` + strings.Repeat("e", 64) + `",` +
		`"gates":[{"name":"test","argv":["make","test"]}],"passed":true,"exit":0,"stopped":"",` +
		`"output_sha256":"` + strings.Repeat("f", 64) + `","output_bytes":0,"output_cut":false,` +
		`"started":"2026-11-17T09:00:00Z","duration_ms":1500}}`
	var rec IntakeRecord
	if err := json.Unmarshal([]byte(old), &rec); err != nil || rec.VerificationOwner != nil || rec.Commits != 1 {
		t.Fatalf("a record of the old form: %v, %+v", err, rec)
	}
	if data, err := json.Marshal(rec); err != nil || string(data) != old {
		t.Errorf("an old record is written as\n%s\nwant\n%s\n%v", data, old, err)
	}

	withOwner := func(value string) string {
		return strings.TrimSuffix(old, "}") + `,"verification_owner":` + value + `}`
	}
	for _, value := range []string{"-1", "1.5", `"1000"`, "4294967295", "4294967296", "true"} {
		if err := json.Unmarshal([]byte(withOwner(value)), &IntakeRecord{}); err == nil {
			t.Errorf("the owner %s was read", value)
		}
	}
	if err := json.Unmarshal([]byte(withOwner("1000")), &rec); err != nil || rec.VerificationOwner == nil || *rec.VerificationOwner != 1000 {
		t.Errorf("an owner of 1000: %v, %v", err, rec.VerificationOwner)
	}

	none := uint32(4294967295)
	bad := sampleIntake(ver)
	bad.VerificationOwner = &none
	before := mustReadDir(t, dir)
	if err := s.putIntake(bad); !errors.Is(err, ErrStore) {
		t.Errorf("putIntake of the owner 4294967295: %v, want ErrStore", err)
	}
	if after := mustReadDir(t, dir); !slices.Equal(after, before) {
		t.Errorf("files %q, want %q", after, before)
	}
}
