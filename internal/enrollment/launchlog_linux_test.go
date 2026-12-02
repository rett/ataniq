package enrollment

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	a "ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	cp "ataniq/internal/checkpoint"
)

// lfix is a fixture whose ledger header can head a launch log: its authority
// is 64 lower-case hex digits, as a managed home's is. The binding directory is
// a folder of its own, outside the state root.
type lfix struct {
	*fixture
	bind  string
	clock *fakeClock
}

const (
	testBoot       = "0f8e7d6c-5b4a-4938-8271-605f4e3d2c1b"
	testHolderAuth = "c3d4e5f6c3d4e5f6c3d4e5f6c3d4e5f6c3d4e5f6c3d4e5f6c3d4e5f6c3d4e5f6"
	testHolderInc  = "0123456789abcdef0123456789abcdef"
)

func hexOf(seed string, n int) string { return strings.Repeat(seed, n/len(seed)) }

func newLfix(t *testing.T) *lfix {
	t.Helper()
	f := &fixture{ctx: t.Context(), root: privateRoot(t), home: key(t), session: key(t), witness: key(t),
		slot: cp.Slot{Witness: "w", Authority: hexOf("ab12ef34", 64), Store: "store"}}
	f.newWitness(t)
	check(t, f.enroll(nil))
	bind := t.TempDir()
	check(t, os.Chmod(bind, 0700))
	return &lfix{fixture: f, bind: bind, clock: newFakeClock(nil)}
}

func (l *lfix) logPath() string  { return filepath.Join(l.root.Path, launchLogName) }
func (l *lfix) headPath() string { return filepath.Join(l.bind, launchHeadName) }

func (l *lfix) config() LaunchLog {
	return LaunchLog{BindingDir: l.bind, HomeKey: l.home, Clock: l.clock}
}

func (l *lfix) startWith(fault Fault, restart *Restart, cfg LaunchLog) (*Store, error) {
	return StartWithLaunchLog(l.ctx, l.root, l.b, l.client, l.session, fault, restart, cfg)
}

func (l *lfix) start(fault Fault) (*Store, error) { return l.startWith(fault, nil, l.config()) }

func (l *lfix) open(t *testing.T, fault Fault) *Store {
	t.Helper()
	s, err := l.start(fault)
	check(t, err)
	t.Cleanup(func() { check(t, s.Close()) })
	return s
}

// refusedStart starts with the launch log and expects the reason, with the
// witness unchanged and no store.
func (l *lfix) refusedStart(t *testing.T, reason Reason) error {
	t.Helper()
	before := l.state(t)
	s, err := l.start(nil)
	if s != nil {
		check(t, s.Close())
		t.Fatal("returned a store")
	}
	want(t, err, reason)
	if l.state(t) != before {
		t.Fatal("a refused start changed the witness")
	}
	return err
}

// reopen closes s, which leaves its session at the witness, lets the owner
// release it and starts again with the launch log.
func (l *lfix) reopen(t *testing.T, s *Store) *Store {
	t.Helper()
	check(t, s.Close())
	l.release(t)
	return l.open(t, nil)
}

func (l *lfix) key(project string) a.Key {
	return a.Key{Home: l.slot.Authority, Project: project, Role: "lead"}
}

// draft is the part of a record the caller of BindLaunch fills.
func (l *lfix) draft(project string) launchrec.Record {
	k := l.key(project)
	return launchrec.Record{
		Key:          k,
		Head:         a.Head{BindingID: "bind-1", Generation: 1, Key: k, Phase: a.PhaseConfirmed, Revision: 1, TransferID: "transfer-1"},
		PublicDigest: hexOf("1d2c3b4a", 64),
		Holder:       launchrec.Holder{Authority: testHolderAuth, BindingID: "bind-1", Incarnation: testHolderInc, Store: launchrec.DaemonStore},
		Role:         project + "/lead",
		Decision: &launchrec.Decision{CardID: "cc-20261128-0001", CardSHA256: hexOf("5c1d9e07", 64),
			DecidedAt: "2026-11-28T10:45:01Z", Kind: launchrec.DecisionKindSeatStart},
		ProfileDigest:    hexOf("b0b1b2b3", 64),
		BootID:           testBoot,
		ActivationDigest: hexOf("44556677", 64),
	}
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// replayFile replays a launch log file as the store does.
func (l *lfix) replayFile(t *testing.T, data []byte) *launchrec.Log {
	t.Helper()
	lg, err := launchrec.Replay(data, pub(l.home), l.b.Header, l.state(t).Head)
	check(t, err)
	return lg
}

func (l *lfix) readLog(t *testing.T) (*launchrec.Log, []byte) {
	t.Helper()
	data := contents(t, l.logPath())
	return l.replayFile(t, data), data
}

// sealNext seals the next record of lg by hand, as the store would, for the
// start rules to read. It is not the store's code path.
func (l *lfix) sealNext(t *testing.T, lg *launchrec.Log, d launchrec.Record, req string) []byte {
	t.Helper()
	seq, chain := lg.Head()
	d.Schema, d.Sequence, d.PreviousHash, d.LogID = launchrec.Schema, seq+1, chain, lg.Header().LogID
	at := l.state(t).Head
	d.Ledger = launchrec.LedgerRef{Digest: at.Digest, LedgerID: l.b.Header.LedgerID, Sequence: at.Sequence}
	epoch, err := lg.NextEpoch(d.Key, d.Role)
	check(t, err)
	d.RoleEpoch, d.LaunchIntent = epoch, randomHex(16)
	if prev, ok := lg.Latest(d.Key, d.Role); ok {
		d.Supersedes = &launchrec.Supersedes{LaunchIntent: prev.LaunchIntent, Outcome: "stopped", RoleEpoch: prev.RoleEpoch}
	}
	d.Unit, err = launchrec.DeriveUnit(d)
	check(t, err)
	d.IssuedBoottimeNS = 7_000_000_000_000 + seq
	d.NotAfterBoottimeNS = d.IssuedBoottimeNS + launchrec.StartWindowNS
	sid, err := cp.KeyID(pub(l.session))
	check(t, err)
	d.Session = launchrec.Session{Fence: 1, SessionKeyID: sid, WitnessRevision: 1}
	d.WitnessView = launchrec.WitnessView{FreshReceiptDigest: hexOf("0e1f2a3b", 64), SentBoottimeNS: 1, SentRealtimeNS: 1}
	d.RequestID, d.RequestDigest = req, hexOf("f1e2d3c4", 64)
	line, err := launchrec.Seal(l.home, d)
	check(t, err)
	return line
}

func reqID(n int) string { return fmt.Sprintf("%032x", n) }

// handRecord appends the next record to the log file by hand, and returns it.
func (l *lfix) handRecord(t *testing.T, project string) []byte {
	t.Helper()
	lg, _ := l.readLog(t)
	seq, _ := lg.Head()
	line := l.sealNext(t, lg, l.draft(project), reqID(int(seq)+1))
	f, err := os.OpenFile(l.logPath(), os.O_APPEND|os.O_WRONLY, 0)
	check(t, err)
	_, err = f.Write(line)
	check(t, errors.Join(err, f.Close()))
	return line
}

// headOf is the head the log file holds now.
func (l *lfix) headOf(t *testing.T) cp.LaunchHead {
	t.Helper()
	lg, _ := l.readLog(t)
	return logHead(lg)
}

func (l *lfix) putHead(t *testing.T, h cp.LaunchHead) {
	t.Helper()
	put(t, l.headPath(), formatLaunchHead(h))
}

// prepared is a closed home whose ledger holds one event and whose launch log
// holds n records, sealed by hand, with its head file at n. Its witness session
// has been released, so the next start claims.
func newPrepared(t *testing.T, n int) *lfix {
	t.Helper()
	l := newLfix(t)
	s := l.open(t, nil)
	check(t, appendOnly(l.ctx, s, l.seed(t, s, "project")))
	check(t, s.Close())
	l.release(t)
	for range n {
		l.handRecord(t, "project")
	}
	l.putHead(t, l.headOf(t))
	return l
}

func slotInfo(t *testing.T, f *fixture) cp.SlotInfo {
	t.Helper()
	q := cp.ReadRequest{Slot: f.slot, Challenge: id()}
	v, err := f.w.Administration().(cp.SlotAdministration).SlotStatus(f.ctx, q)
	check(t, err)
	info, err := cp.VerifySlotView(pub(f.witness), cp.OpSlotStatus, q, v)
	check(t, err)
	return info
}

func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(path)
	check(t, err)
	return fi.Mode()
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// frozen is the bytes of the files a refused start must leave alone.
type frozen struct {
	log, head []byte
	torn      map[string][]byte
}

func (l *lfix) freeze(t *testing.T) frozen {
	t.Helper()
	fz := frozen{torn: map[string][]byte{}}
	if b, err := os.ReadFile(l.logPath()); err == nil {
		fz.log = b
	}
	if b, err := os.ReadFile(l.headPath()); err == nil {
		fz.head = b
	}
	names, err := filepath.Glob(filepath.Join(l.root.Path, launchTornPrefix+"*"))
	check(t, err)
	for _, n := range names {
		fz.torn[n] = contents(t, n)
	}
	return fz
}

func (l *lfix) same(t *testing.T, fz frozen) {
	t.Helper()
	now := l.freeze(t)
	if !bytes.Equal(now.log, fz.log) || !bytes.Equal(now.head, fz.head) || len(now.torn) != len(fz.torn) {
		t.Fatal("a refusal changed the launch log, its head file or the torn copies")
	}
	for n, b := range fz.torn {
		if !bytes.Equal(now.torn[n], b) {
			t.Fatal("a refusal changed", n)
		}
	}
}

func init() {
	addLaunchLogCases(
		launchLogCase{"FirstStartCreatesBoth", testFirstStartCreatesBoth},
		launchLogCase{"TornTailMovedAside", testTornTailMovedAside},
		launchLogCase{"TornTailDecodableMovedAside", testTornTailDecodableMovedAside},
		launchLogCase{"TornCopyCollision", testTornCopyCollision},
		launchLogCase{"HeadFileOneBehindRepaired", testHeadFileOneBehindRepaired},
		launchLogCase{"HeadFileTwoBehindRefused", testHeadFileTwoBehindRefused},
		launchLogCase{"HeadFileSameSeqOtherHash", testHeadFileSameSeqOtherHash},
		launchLogCase{"HeadFileMissing", testHeadFileMissing},
		launchLogCase{"LogMissing", testLogMissing},
		launchLogCase{"RestoredLogRefused", testRestoredLogRefused},
		launchLogCase{"HeadFileMalformedRefused", testHeadFileMalformedRefused},
		launchLogCase{"BindingDirInsideRootRefused", testBindingDirInsideRootRefused},
		launchLogCase{"RestartNamesLogHead", testRestartNamesLogHead},
	)
}

func testFirstStartCreatesBoth(t *testing.T) {
	l := newLfix(t)
	if exists(l.logPath()) || exists(l.headPath()) {
		t.Fatal("the fixture is not empty")
	}
	s := l.open(t, nil)
	data := contents(t, l.logPath())
	if m := mode(t, l.logPath()); m != 0600 {
		t.Fatalf("log mode %v", m)
	}
	hdr, err := launchrec.DecodeHeader(data)
	check(t, err)
	h := l.b.Header
	if hdr.Authority != h.Authority || hdr.Store != h.Store || hdr.Incarnation != h.Incarnation || hdr.LedgerID != h.LedgerID ||
		hdr.KeyID != h.KeyID || hdr.Format != launchrec.Format || hdr.Schema != 1 {
		t.Fatalf("header %+v does not name the ledger", hdr)
	}
	if len(hdr.LogID) != 32 || strings.Trim(hdr.LogID, "0123456789abcdef") != "" {
		t.Fatalf("log_id %q", hdr.LogID)
	}
	if string(data) != string(bytes.TrimRight(data, "\x00")) || bytes.Count(data, []byte("\n")) != 1 {
		t.Fatal("the log holds more than its header")
	}
	headLine := hdr.LogID + " 0 " + launchrec.HeaderHash(data) + "\n"
	if got := string(contents(t, l.headPath())); got != headLine {
		t.Fatalf("head file %q, want %q", got, headLine)
	}
	if m := mode(t, l.headPath()); m != 0600 {
		t.Fatalf("head file mode %v", m)
	}
	if exists(l.headPath() + ".tmp") {
		t.Fatal("a temporary head file was left")
	}
	got, err := s.LaunchHead()
	check(t, err)
	if got != (cp.LaunchHead{LogID: hdr.LogID, Sequence: 0, ChainHash: launchrec.HeaderHash(data)}) {
		t.Fatalf("head %+v", got)
	}

	// A restart serves the same log.
	s = l.reopen(t, s)
	again, err := s.LaunchHead()
	check(t, err)
	if again != got || !bytes.Equal(contents(t, l.logPath()), data) {
		t.Fatal("a restart changed the log")
	}

	// A cut between the two writes: the log is published, the head file is not.
	l = newLfix(t)
	s, err = l.start(cut("launch-log.created"))
	if s != nil || !errors.Is(err, errCut) {
		t.Fatal("missed the boundary", err)
	}
	want(t, err, Interrupted)
	data = contents(t, l.logPath())
	if exists(l.headPath()) {
		t.Fatal("the head file exists at the cut")
	}
	if l.state(t).SessionKeyID != "" {
		t.Fatal("the cut start claimed the session")
	}
	s = l.open(t, nil)
	if !bytes.Equal(contents(t, l.logPath()), data) {
		t.Fatal("the completing start changed the log")
	}
	hdr, err = launchrec.DecodeHeader(data)
	check(t, err)
	want2 := hdr.LogID + " 0 " + launchrec.HeaderHash(data) + "\n"
	if string(contents(t, l.headPath())) != want2 {
		t.Fatal("the head file was not completed with the same log_id")
	}
	if got, err := s.LaunchHead(); err != nil || got.LogID != hdr.LogID || got.Sequence != 0 {
		t.Fatal("head after the completed start", got, err)
	}
}

// tailCase makes a log of two records and a torn tail, and returns the fixture,
// the bytes of the two records, and the tail.
func tornFixture(t *testing.T, decodable bool) (*lfix, []byte, []byte) {
	t.Helper()
	l := newPrepared(t, 2)
	lg, data := l.readLog(t)
	var tail []byte
	if decodable {
		line := l.sealNext(t, lg, l.draft("project"), reqID(3))
		tail = bytes.TrimSuffix(line, []byte("\n"))
	} else {
		tail = bytes.Repeat([]byte("{\"schema\":"), 10)[:100]
	}
	f, err := os.OpenFile(l.logPath(), os.O_APPEND|os.O_WRONLY, 0)
	check(t, err)
	_, err = f.Write(tail)
	check(t, errors.Join(err, f.Close()))
	return l, data, tail
}

func checkTornMoved(t *testing.T, l *lfix, s *Store, complete, tail []byte) {
	t.Helper()
	torn := filepath.Join(l.root.Path, launchTornPrefix+"3")
	if !bytes.Equal(contents(t, torn), tail) || mode(t, torn) != 0600 {
		t.Fatal("the torn copy is not the tail, mode 0600")
	}
	if !bytes.Equal(contents(t, l.logPath()), complete) {
		t.Fatal("the log does not end at its last LF")
	}
	head, err := s.LaunchHead()
	check(t, err)
	if head.Sequence != 2 {
		t.Fatalf("head %+v", head)
	}
	if got := string(contents(t, l.headPath())); got != string(formatLaunchHead(head)) {
		t.Fatalf("head file %q", got)
	}
}

func testTornTailMovedAside(t *testing.T) {
	l, complete, tail := tornFixture(t, false)
	s := l.open(t, nil)
	checkTornMoved(t, l, s, complete, tail)
	// The next record is the third.
	l.ready(t, s)
	if v := l.bindOK(t, s, reqID(30), "project"); v.Sequence != 3 {
		t.Fatalf("the next sequence is %d", v.Sequence)
	}
}

func testTornTailDecodableMovedAside(t *testing.T) {
	l, complete, tail := tornFixture(t, true)
	torn, err := launchrec.Decode(append(bytes.Clone(tail), '\n'))
	if err != nil {
		t.Fatal("the tail was meant to be a whole record", err)
	}
	s := l.open(t, nil)
	checkTornMoved(t, l, s, complete, tail)
	// The sequence is reissued, and its launch is another one.
	l.ready(t, s)
	v := l.bindOK(t, s, reqID(3), "project")
	if v.Sequence != 3 || v.LaunchIntent == torn.LaunchIntent {
		t.Fatalf("the reissued record %d has the intent of the moved one", v.Sequence)
	}
}

func testTornCopyCollision(t *testing.T) {
	// A copy with the same bytes is a crash between the copy and the cut.
	l, complete, tail := tornFixture(t, false)
	torn := filepath.Join(l.root.Path, launchTornPrefix+"3")
	put(t, torn, tail)
	s := l.open(t, nil)
	checkTornMoved(t, l, s, complete, tail)

	// A copy with other bytes is the owner's: nothing changes.
	for _, other := range [][]byte{[]byte("other"), append(bytes.Clone(tail), '!'), tail[:len(tail)-1]} {
		l, _, _ := tornFixture(t, false)
		torn := filepath.Join(l.root.Path, launchTornPrefix+"3")
		put(t, torn, other)
		fz := l.freeze(t)
		l.refusedStart(t, LaunchLogCorrupt)
		l.same(t, fz)
	}
}

func testHeadFileOneBehindRepaired(t *testing.T) {
	// The head file is one record behind, as after a crash between the append
	// and the head file.
	l := newPrepared(t, 2)
	lg, _ := l.readLog(t)
	l.putHead(t, cp.LaunchHead{LogID: lg.Header().LogID, Sequence: 1, ChainHash: launchrec.ChainHash(lg.Since(0, 1)[0])})
	s := l.open(t, nil)
	head, err := s.LaunchHead()
	check(t, err)
	if head.Sequence != 2 || string(contents(t, l.headPath())) != string(formatLaunchHead(head)) {
		t.Fatalf("head %+v, head file %q", head, contents(t, l.headPath()))
	}

	// The same state made by a crash between the append and the head file.
	l = newLfix(t)
	fault := &armedCut{point: "launch-append.dir-synced"}
	s = l.readyOpen(t, fault)
	l.bindOK(t, s, reqID(1), "project")
	fault.armed = true
	_, err = l.tryBind(s, reqID(2), "project", nil)
	want(t, err, Interrupted)
	if !errors.Is(err, errCut) || l.records(t) != 2 || l.headFile(t).Sequence != 1 {
		t.Fatal("the cut did not leave the head file one behind")
	}
	s = l.reopen(t, s)
	if head, err := s.LaunchHead(); err != nil || head.Sequence != 2 || l.headFile(t) != head {
		t.Fatal("the head file was not repaired", head, err)
	}
	l.ready(t, s)
	if v := l.bindOK(t, s, reqID(3), "project"); v.Sequence != 3 {
		t.Fatal("the next sequence is", v.Sequence)
	}

	// Record 1's chain hash must be the one the head file names.
	l = newPrepared(t, 2)
	lg, _ = l.readLog(t)
	l.putHead(t, cp.LaunchHead{LogID: lg.Header().LogID, Sequence: 1, ChainHash: hexOf("ee", 64)})
	fz := l.freeze(t)
	l.refusedStart(t, LaunchLogFork)
	l.same(t, fz)

	// With no record behind it, the header hash is.
	l = newPrepared(t, 1)
	lg, data := l.readLog(t)
	l.putHead(t, cp.LaunchHead{LogID: lg.Header().LogID, Sequence: 0, ChainHash: launchrec.HeaderHash(data[:bytes.IndexByte(data, '\n')+1])})
	s = l.open(t, nil)
	if head, err := s.LaunchHead(); err != nil || head.Sequence != 1 || string(contents(t, l.headPath())) != string(formatLaunchHead(head)) {
		t.Fatal("the head file was not repaired from the header hash", head, err)
	}
}

func testHeadFileTwoBehindRefused(t *testing.T) {
	l := newPrepared(t, 3)
	lg, _ := l.readLog(t)
	l.putHead(t, cp.LaunchHead{LogID: lg.Header().LogID, Sequence: 1, ChainHash: launchrec.ChainHash(lg.Since(0, 1)[0])})
	fz := l.freeze(t)
	l.refusedStart(t, LaunchLogAhead)
	l.same(t, fz)
}

func testHeadFileSameSeqOtherHash(t *testing.T) {
	l := newPrepared(t, 2)
	head := l.headOf(t)
	head.ChainHash = hexOf("ee", 64)
	l.putHead(t, head)
	fz := l.freeze(t)
	l.refusedStart(t, LaunchLogFork)
	l.same(t, fz)
}

func testHeadFileMissing(t *testing.T) {
	l := newPrepared(t, 2)
	check(t, os.Remove(l.headPath()))
	fz := l.freeze(t)
	l.refusedStart(t, LaunchHeadMissing)
	l.same(t, fz)
	if exists(l.headPath()) {
		t.Fatal("a refused start wrote the head file")
	}
}

func testLogMissing(t *testing.T) {
	l := newPrepared(t, 1)
	check(t, os.Remove(l.logPath()))
	fz := l.freeze(t)
	l.refusedStart(t, LaunchLogMissing)
	l.same(t, fz)
	if exists(l.logPath()) {
		t.Fatal("a refused start created the log")
	}
}

func testRestoredLogRefused(t *testing.T) {
	// The state root is restored from a backup taken after record 1. The head
	// file lives outside it and still names record 2.
	l := newPrepared(t, 1)
	backup := contents(t, l.logPath())
	l.handRecord(t, "project")
	l.putHead(t, l.headOf(t))
	put(t, l.logPath(), backup)
	fz := l.freeze(t)
	l.refusedStart(t, LaunchLogBehind)
	l.same(t, fz)
}

func testHeadFileMalformedRefused(t *testing.T) {
	good := func() (*lfix, cp.LaunchHead) {
		l := newPrepared(t, 1)
		return l, l.headOf(t)
	}
	for _, tc := range []struct {
		name string
		make func(h cp.LaunchHead) []byte
	}{
		{"another log_id", func(h cp.LaunchHead) []byte { h.LogID = hexOf("ab", 32); return formatLaunchHead(h) }},
		{"leading zero", func(h cp.LaunchHead) []byte {
			return []byte(h.LogID + " 01 " + h.ChainHash + "\n")
		}},
		{"upper-case hex", func(h cp.LaunchHead) []byte { return []byte(strings.ToUpper(string(formatLaunchHead(h)))) }},
		{"CR", func(h cp.LaunchHead) []byte {
			return bytes.Replace(formatLaunchHead(h), []byte("\n"), []byte("\r\n"), 1)
		}},
		{"two lines", func(h cp.LaunchHead) []byte { return append(formatLaunchHead(h), formatLaunchHead(h)...) }},
		{"no LF", func(h cp.LaunchHead) []byte { return bytes.TrimSuffix(formatLaunchHead(h), []byte("\n")) }},
		{"double space", func(h cp.LaunchHead) []byte { return []byte(h.LogID + "  1 " + h.ChainHash + "\n") }},
		{"sign", func(h cp.LaunchHead) []byte { return []byte(h.LogID + " +1 " + h.ChainHash + "\n") }},
		{"empty", func(cp.LaunchHead) []byte { return nil }},
		{"too long", func(h cp.LaunchHead) []byte { return append(formatLaunchHead(h), bytes.Repeat([]byte(" "), 300)...) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l, h := good()
			put(t, l.headPath(), tc.make(h))
			fz := l.freeze(t)
			l.refusedStart(t, LaunchLogFork)
			l.same(t, fz)
		})
	}
	t.Run("symlink", func(t *testing.T) {
		l, h := good()
		target := filepath.Join(l.bind, "elsewhere")
		put(t, target, formatLaunchHead(h))
		check(t, os.Remove(l.headPath()))
		check(t, os.Symlink(target, l.headPath()))
		fz := l.freeze(t)
		l.refusedStart(t, Insecure)
		l.same(t, fz)
	})
	t.Run("group-readable file", func(t *testing.T) {
		l, _ := good()
		check(t, os.Chmod(l.headPath(), 0640))
		l.refusedStart(t, Insecure)
	})
}

func testBindingDirInsideRootRefused(t *testing.T) {
	l := newLfix(t)
	// Hold the root's lock: a refusal on the arguments comes before it is asked.
	held := l.open(t, nil)
	sub := filepath.Join(l.root.Path, "binding")
	check(t, os.Mkdir(sub, 0700))
	loose := t.TempDir()
	check(t, os.Chmod(loose, 0770))
	for name, dir := range map[string]string{
		"equal to the root": l.root.Path, "under the root": sub, "relative": "binding", "unclean": l.bind + "/../" + filepath.Base(l.bind),
		"the root of the host": "/", "group-writable": loose, "empty": "",
	} {
		cfg := l.config()
		cfg.BindingDir = dir
		s, err := l.startWith(nil, nil, cfg)
		if s != nil {
			t.Fatal(name, "returned a store")
		}
		want(t, err, Insecure)
	}
	check(t, held.Close())

	// A home key that is not the binding's pin.
	cfg := l.config()
	cfg.HomeKey = key(t)
	s, err := l.startWith(nil, nil, cfg)
	if s != nil {
		t.Fatal("returned a store")
	}
	want(t, err, IdentityMismatch)
	cfg.HomeKey = nil
	_, err = l.startWith(nil, nil, cfg)
	want(t, err, IdentityMismatch)
}

func testRestartNamesLogHead(t *testing.T) {
	l := newPrepared(t, 2)
	p := newProbe(t, l.fixture)
	head := l.headOf(t)
	snap2, snapHead2 := contents(t, l.logPath()), contents(t, l.headPath())
	restart := func() *Restart {
		return &Restart{BootID: "boot-1", Process: cp.Process{InvocationID: "invocation-1", PID: 4242, Start: 1_800_000_000}}
	}
	startRestart := func(r *Restart) (*Store, error) { return l.startWith(nil, r, l.config()) }

	// A zero Launch means the log's: the claim records it at the witness.
	s, err := startRestart(restart())
	check(t, err)
	info := slotInfo(t, l.fixture)
	if info.LastLaunch == nil || *info.LastLaunch != head {
		t.Fatalf("the claim named %+v, want %+v", info.LastLaunch, head)
	}

	// A zero head yields the store's own.
	yielded, err := s.Shutdown(l.ctx, cp.LaunchHead{})
	check(t, err)
	if !yielded || p.count("yield") != 1 {
		t.Fatal("no yield", yielded, p.seen())
	}
	if info := slotInfo(t, l.fixture); info.LastLaunch == nil || *info.LastLaunch != head {
		t.Fatalf("the yield named %+v", info.LastLaunch)
	}
	_, err = s.Ledger()
	want(t, err, Closed)

	// A Launch that is not the log's is refused before the witness is called.
	calls := len(p.seen())
	r := restart()
	r.Launch = cp.LaunchHead{LogID: head.LogID, Sequence: 1, ChainHash: head.ChainHash}
	s2, err := startRestart(r)
	if s2 != nil {
		t.Fatal("returned a store")
	}
	want(t, err, InvalidRestart)
	if len(p.seen()) != calls {
		t.Fatalf("an invalid restart called the witness: %q", p.seen()[calls:])
	}
	// The log's own head, given out loud, is accepted.
	p.rekey(t, l.fixture)
	r = restart()
	r.Launch = head
	s, err = startRestart(r)
	check(t, err)
	_, err = s.Shutdown(l.ctx, cp.LaunchHead{})
	check(t, err)

	// The log and its head file are restored together to record 1: the
	// witness has seen record 2 and refuses the claim.
	lines := bytes.SplitAfter(snap2, []byte("\n"))
	snap1 := append(bytes.Clone(lines[0]), lines[1]...)
	head1 := cp.LaunchHead{LogID: head.LogID, Sequence: 1, ChainHash: launchrec.ChainHash(lines[1])}
	put(t, l.logPath(), snap1)
	l.putHead(t, head1)
	p.rekey(t, l.fixture)
	before := l.state(t)
	s3, err := startRestart(restart())
	if s3 != nil {
		t.Fatal("returned a store")
	}
	want(t, err, LaunchHeadBehind)
	if l.state(t) != before {
		t.Fatal("the refused claim changed the witness")
	}

	// A Shutdown that names another head does not yield, and still closes.
	put(t, l.logPath(), snap2)
	put(t, l.headPath(), snapHead2)
	p.rekey(t, l.fixture)
	s, err = startRestart(restart())
	check(t, err)
	yields := p.count("yield")
	yielded, err = s.Shutdown(l.ctx, cp.LaunchHead{LogID: head.LogID, Sequence: 1, ChainHash: head.ChainHash})
	want(t, err, InvalidRestart)
	if yielded || p.count("yield") != yields {
		t.Fatal("a shutdown with another head yielded")
	}
	_, err = s.Ledger()
	want(t, err, Closed)
}
