package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/approval/record"
	"ataniq/internal/seatapp"
)

// fakeClock is the journal's and the hooks' clock: each reading is one second
// after the last.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{t: time.Date(2026, 11, 28, 10, 45, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(time.Second)
	return c.t
}

// goldenCard is a golden card of package controlcard: its canonical bytes as
// that package checks them in, the card and its digest.
type goldenCard struct {
	kind  string
	bytes []byte
	card  controlcard.Card
	sha   string
}

func golden(t testing.TB, kind string) goldenCard {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "internal", "approval", "controlcard", "testdata", kind+".json"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := controlcard.Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	return goldenCard{kind: kind, bytes: b, card: c, sha: record.Digest(b)}
}

// The gate of the golden cards.
func goldenGate(t testing.TB) string { return golden(t, controlcard.KindWindow).card.Home.Gate }

// credential is a credential id of the length a passkey has.
var testCredential = bytes.Repeat([]byte{0xc1, 0xd2, 0xe3, 0xf4}, 8)

const (
	testKeyID       = "0123456789abcdef"
	testChallengeID = "fedcba9876543210"
)

// decisionEntry is the decision record of a golden card, for a write that is
// made by hand.
func decisionEntry(g goldenCard, decision string) *jDecision {
	return &jDecision{Kind: jkDecision, Gate: g.card.Home.Gate, CardID: g.card.ID, CardKind: g.card.Kind, CardSHA256: g.sha,
		Card: append([]byte{}, g.bytes...), Decision: decision, KeyID: testKeyID,
		CredentialID: base64.RawURLEncoding.EncodeToString(testCredential), ChallengeID: testChallengeID}
}

func outcomeEntry(ref int) *jOutcome {
	return &jOutcome{Kind: jkOutcome, Ref: ref, Result: jrReported, State: "approved"}
}

func actEntry(act string, epoch int) *jAct {
	return &jAct{Kind: jkAct, Gate: strings.Repeat("e", 64), Act: act, Principal: "desk:owner", Epoch: epoch, Result: jrReported}
}

// journalDir is a folder for a journal, not made yet.
func journalDir(t testing.TB) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "journal")
}

func journalPath(dir string) string { return filepath.Join(dir, journalFileName) }

func mustOpen(t testing.TB, dir string, o journalOptions) *seatJournal {
	t.Helper()
	if o.now == nil {
		o.now = newFakeClock().Now
	}
	j, err := openSeatJournal(dir, o)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { j.Close() })
	return j
}

func mustAppend(t testing.TB, j *seatJournal, e entry) int {
	t.Helper()
	seq, err := j.append(e)
	if err != nil {
		t.Fatalf("append: %v", err)
	}
	return seq
}

func readJournal(t testing.TB, dir string) []byte {
	t.Helper()
	b, err := os.ReadFile(journalPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// lines splits the file's bytes into its lines, each with its newline.
func lines(b []byte) [][]byte {
	var out [][]byte
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			out = append(out, b)
			break
		}
		out = append(out, b[:i+1])
		b = b[i+1:]
	}
	return out
}

// members reads a line's members.
func members(t testing.TB, line []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(line, &m); err != nil {
		t.Fatalf("a line is not JSON: %v", err)
	}
	return m
}

// goodFile makes a journal with a header, a decision of the golden window
// card, its outcome and a close act, and returns its folder.
func goodFile(t testing.TB) string {
	t.Helper()
	dir := journalDir(t)
	j := mustOpen(t, dir, journalOptions{})
	d := mustAppend(t, j, decisionEntry(golden(t, controlcard.KindWindow), "approve"))
	mustAppend(t, j, outcomeEntry(d))
	mustAppend(t, j, actEntry("close", 3))
	j.Close()
	return dir
}

// openRefused opens dir and requires a refusal, which is not a nil journal's.
func openRefused(t testing.TB, dir string, o journalOptions) error {
	t.Helper()
	if o.now == nil {
		o.now = newFakeClock().Now
	}
	j, err := openSeatJournal(dir, o)
	if err == nil {
		j.Close()
		t.Fatal("the open was not refused")
	}
	if j != nil {
		t.Fatal("a refused open returned a journal")
	}
	return err
}

// chainOf builds a file of the lines the makers write: each is given its seq
// and the prev its line must carry, and returns the line's bytes without the
// newline.
func chainOf(t testing.TB, makers ...func(seq int, prev string) []byte) []byte {
	t.Helper()
	var out []byte
	prev := zeroPrev
	for i, mk := range makers {
		line := mk(i+1, prev)
		prev = record.Digest(line)
		out = append(append(out, line...), '\n')
	}
	return out
}

// mk writes an entry as the journal does, at a fixed time.
func mk(t testing.TB, e entry) func(int, string) []byte {
	return func(seq int, prev string) []byte {
		e.chain(seq, prev, "2026-11-28T10:45:01Z")
		b, err := record.Marshal(e, "record")
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
}

func headerEntry() *jHeader { return &jHeader{Kind: jkHeader, Format: journalFormat} }

// writeFile replaces the journal's file, in a folder made 0700, with data.
func writeFile(t testing.TB, data []byte) string {
	t.Helper()
	dir := journalDir(t)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(journalPath(dir), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// fileSeam is a journalIO that records the calls made through it, in order,
// into the shared log, and fails the ones a test asks it to.
type fileSeam struct {
	inner journalIO
	log   *seamLog
	// failWriteAt, shortWriteAt and failSyncAt count the calls from 1 (0 is
	// never); they fail the nth write, cut the nth write short and fail the
	// nth sync.
	failWriteAt, shortWriteAt, failSyncAt int
	writes, syncs                         int
}

// seamLog is the order of the calls of a test, shared by the seam and the
// fake ports.
type seamLog struct {
	mu    sync.Mutex
	calls []string
}

func (l *seamLog) add(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, s)
}

func (l *seamLog) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.calls...)
}

var errSeam = errors.New("the seam failed the call")

func (s *fileSeam) Write(p []byte) (int, error) {
	s.writes++
	s.log.add("write")
	if s.writes == s.failWriteAt {
		return 0, errSeam
	}
	if s.writes == s.shortWriteAt {
		n, _ := s.inner.Write(p[:len(p)/2])
		return n, nil
	}
	return s.inner.Write(p)
}

func (s *fileSeam) Sync() error {
	s.syncs++
	s.log.add("sync")
	if s.syncs == s.failSyncAt {
		return errSeam
	}
	return s.inner.Sync()
}

func (s *fileSeam) Truncate(n int64) error {
	s.log.add("truncate")
	return s.inner.Truncate(n)
}

func (s *fileSeam) Close() error { return s.inner.Close() }

// seamOptions are the options that put a seam over the file.
func seamOptions(seam *fileSeam) journalOptions {
	return journalOptions{wrap: func(f journalIO) journalIO { seam.inner = f; return seam }}
}

func init() {
	n4("JournalAppendOnly", testJournalAppendOnly)
	n4("TornTailCut", testTornTailCut)
	n4("DamageRefusesOpen", testDamageRefusesOpen)
	n4("PermissionsAndLinksRefused", testPermissionsAndLinksRefused)
	n4("SecondWriterRefused", testSecondWriterRefused)
}

func testJournalAppendOnly(t *testing.T) {
	dir := journalDir(t)
	g := golden(t, controlcard.KindWindow)
	j := mustOpen(t, dir, journalOptions{})
	// The file is opened for appending, and only for writing.
	fd := int(j.file.Fd())
	info, err := os.ReadFile(fmt.Sprintf("/proc/self/fdinfo/%d", fd))
	if err != nil {
		t.Skip("no /proc fdinfo")
	}
	var flags int
	for _, l := range strings.Split(string(info), "\n") {
		fmt.Sscanf(l, "flags:\t%o", &flags)
	}
	if flags&syscall.O_APPEND == 0 || flags&syscall.O_ACCMODE != syscall.O_WRONLY {
		t.Errorf("the journal's file flags are %o, want write-only and append", flags)
	}
	for i := 0; i < 3; i++ {
		mustAppend(t, j, outcomeEntryFor(t, j, g))
	}
	j.Close()
	first := readJournal(t, dir)
	j = mustOpen(t, dir, journalOptions{})
	mustAppend(t, j, actEntry("lock", 0))
	mustAppend(t, j, actEntry("brake-off", 0))
	j.Close()
	second := readJournal(t, dir)
	if !bytes.HasPrefix(second, first) || len(second) <= len(first) {
		t.Fatal("an earlier byte changed, or nothing was appended")
	}
	// A reopen of a file that has no torn tail appends nothing by itself.
	j = mustOpen(t, dir, journalOptions{})
	j.Close()
	if !bytes.Equal(readJournal(t, dir), second) {
		t.Error("an open of a good file changed it")
	}
	// Seqs are 1, 2, ... with no gap, and each prev is the digest of the
	// line before.
	prev := zeroPrev
	for i, l := range lines(second) {
		m := members(t, l)
		if int(m["seq"].(float64)) != i+1 || m["prev"] != prev {
			t.Errorf("line %d: seq %v prev %v", i+1, m["seq"], m["prev"])
		}
		prev = record.Digest(l[:len(l)-1])
	}
	// Flipping any byte of an earlier line, deleting a middle line and
	// reordering two refuse the open and leave the file as it is.
	all := lines(second)
	last := len(all) - 1
	for li := 0; li < last; li++ {
		// Every fifth byte, and the first and the last (the newline) of the line.
		for bi := 0; bi < len(all[li]); bi++ {
			if bi%5 != 0 && bi != len(all[li])-1 {
				continue
			}
			data := append([]byte{}, second...)
			off := 0
			for _, l := range all[:li] {
				off += len(l)
			}
			data[off+bi] ^= 0x01
			d := writeFile(t, data)
			openRefused(t, d, journalOptions{})
			if !bytes.Equal(readJournal(t, d), data) {
				t.Fatalf("a refused open changed the file (line %d, byte %d)", li+1, bi)
			}
		}
	}
	join := func(ls ...[]byte) []byte { return bytes.Join(ls, nil) }
	deleted := join(append(append([][]byte{}, all[:2]...), all[3:]...)...)
	swapped := join(append(append([][]byte{}, all[:1]...), all[2], all[1], all[3])...)
	for name, data := range map[string][]byte{"a deleted middle line": deleted, "two lines swapped": swapped} {
		d := writeFile(t, data)
		openRefused(t, d, journalOptions{})
		if !bytes.Equal(readJournal(t, d), data) {
			t.Errorf("%s: a refused open changed the file", name)
		}
	}
	// The command's files hold no way to rewrite, truncate or delete the
	// journal other than the torn tail's cut.
	forbidden := []string{"os.Remove(", "os.RemoveAll(", "os.Rename(", "os.WriteFile(", "os.Create(", "os.Truncate(", "syscall.Unlink(", "syscall.Rename(", "O_TRUNC"}
	for _, name := range []string{"seatjournal.go", "controljournal.go", "journalcheck.go"} {
		src, err := os.ReadFile(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range forbidden {
			if bytes.Contains(src, []byte(f)) {
				t.Errorf("%s holds %s", name, f)
			}
		}
	}
}

// outcomeEntryFor appends a decision and returns an outcome of it, so that an
// append of the outcome follows.
func outcomeEntryFor(t testing.TB, j *seatJournal, g goldenCard) entry {
	d := mustAppend(t, j, decisionEntry(g, "deny"))
	return outcomeEntry(d)
}

func testTornTailCut(t *testing.T) {
	dir := goodFile(t)
	before := readJournal(t, dir)
	partial := []byte(`{"at":"2026-11-28T10:46:0`)
	f, err := os.OpenFile(journalPath(dir), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.Write(partial)
	f.Close()
	j := mustOpen(t, dir, journalOptions{})
	j.Close()
	after := readJournal(t, dir)
	if !bytes.HasPrefix(after, before) {
		t.Fatal("the cut did not go back to the last newline")
	}
	tail := lines(after[len(before):])
	if len(tail) != 1 {
		t.Fatalf("%d lines follow the cut, want the one torn-tail record", len(tail))
	}
	m := members(t, tail[0])
	if m["kind"] != "torn-tail" || int(m["cut"].(float64)) != len(partial) || int(m["seq"].(float64)) != len(lines(before))+1 {
		t.Errorf("the torn-tail record is %v", m)
	}
	if bytes.Contains(after, partial) {
		t.Error("the torn bytes are still in the file")
	}
	// The chain verifies on the next reopen, and the file is as it was.
	j = mustOpen(t, dir, journalOptions{})
	j.Close()
	if !bytes.Equal(readJournal(t, dir), after) {
		t.Error("a reopen after the cut changed the file")
	}
	// A file that holds only a torn first line gets its header and then the
	// record of the cut.
	d := writeFile(t, []byte(`{"at":"2026`))
	j = mustOpen(t, d, journalOptions{})
	j.Close()
	got := lines(readJournal(t, d))
	if len(got) != 2 || members(t, got[0])["kind"] != "header" || members(t, got[1])["kind"] != "torn-tail" ||
		int(members(t, got[1])["cut"].(float64)) != len(`{"at":"2026`) {
		t.Errorf("a file of one torn line became %d lines", len(got))
	}
	// The cut is synced before the record of it is written.
	d = writeFile(t, append(bytes.Clone(before), partial...))
	seam := &fileSeam{log: &seamLog{}}
	j = mustOpen(t, d, seamOptions(seam))
	j.Close()
	if got := strings.Join(seam.log.all(), ","); got != "truncate,sync,write,sync" {
		t.Errorf("the calls of a cut were %s", got)
	}
}

func testDamageRefusesOpen(t *testing.T) {
	g := golden(t, controlcard.KindWindow)
	other := golden(t, controlcard.KindUnlock)
	hdr, dec, out := mk(t, headerEntry()), mk(t, decisionEntry(g, "approve")), mk(t, outcomeEntry(2))
	// withLine edits what a maker writes.
	edit := func(f func([]byte) []byte, mkr func(int, string) []byte) func(int, string) []byte {
		return func(seq int, prev string) []byte { return f(mkr(seq, prev)) }
	}
	swap := func(old, new string) func([]byte) []byte {
		return func(b []byte) []byte {
			if !bytes.Contains(b, []byte(old)) {
				t.Fatalf("no %q in %s", old, b)
			}
			return bytes.Replace(b, []byte(old), []byte(new), 1)
		}
	}
	mkDec := func(f func(*jDecision)) func(int, string) []byte {
		e := decisionEntry(g, "approve")
		f(e)
		return mk(t, e)
	}
	cases := map[string][]byte{
		"a bad line in the middle":     chainOf(t, hdr, func(int, string) []byte { return []byte("not json") }, dec),
		"an empty line":                chainOf(t, hdr, func(int, string) []byte { return nil }, dec),
		"a broken chain":               chainOf(t, hdr, dec, func(seq int, _ string) []byte { return out(seq, zeroPrev) }),
		"a seq gap":                    chainOf(t, hdr, edit(swap(`"seq":2`, `"seq":3`), dec)),
		"a duplicate seq":              chainOf(t, hdr, dec, edit(swap(`"seq":3`, `"seq":2`), out)),
		"a non-canonical spelling":     chainOf(t, hdr, edit(func(b []byte) []byte { return bytes.Replace(b, []byte(`","`), []byte(`", "`), 1) }, dec)),
		"keys out of order":            chainOf(t, hdr, edit(func(b []byte) []byte { return append([]byte(`{"zz":1,`), b[1:]...) }, dec)),
		"an unknown kind":              chainOf(t, hdr, edit(swap(`"kind":"decision"`, `"kind":"roster"`), dec)),
		"an unknown member":            chainOf(t, hdr, edit(swap(`{"at"`, `{"extra":1,"at"`), dec)),
		"an unknown format":            chainOf(t, edit(swap(journalFormat, "ataniq.seat-journal/2"), hdr)),
		"no header first":              chainOf(t, dec),
		"a second header":              chainOf(t, hdr, hdr),
		"a second outcome":             chainOf(t, hdr, dec, out, mk(t, outcomeEntry(2))),
		"an outcome of an unknown seq": chainOf(t, hdr, dec, mk(t, outcomeEntry(9))),
		"an outcome of itself":         chainOf(t, hdr, mk(t, outcomeEntry(2))),
		"a misspelled refusal": chainOf(t, hdr, dec,
			mk(t, &jOutcome{Kind: jkOutcome, Ref: 2, Result: jrRefused, Code: "key-probations"})),
		"a refusal as an unknown outcome": chainOf(t, hdr, dec,
			mk(t, &jOutcome{Kind: jkOutcome, Ref: 2, Result: jrUnknown, Code: "clock-back"})),
		"a refused outcome without a code": chainOf(t, hdr, dec,
			mk(t, &jOutcome{Kind: jkOutcome, Ref: 2, Result: jrRefused})),
		"a reported outcome with a code": chainOf(t, hdr, dec,
			mk(t, &jOutcome{Kind: jkOutcome, Ref: 2, Result: jrReported, State: "approved", Code: "busy"})),
		"a state with a capital": chainOf(t, hdr, dec,
			mk(t, &jOutcome{Kind: jkOutcome, Ref: 2, Result: jrReported, State: "Approved"})),
		"a card of another digest":     chainOf(t, hdr, mkDec(func(e *jDecision) { e.CardSHA256 = other.sha })),
		"a card of another id":         chainOf(t, hdr, mkDec(func(e *jDecision) { e.CardID = other.card.ID })),
		"a card of another kind":       chainOf(t, hdr, mkDec(func(e *jDecision) { e.CardKind = controlcard.KindStart })),
		"a card of another gate":       chainOf(t, hdr, mkDec(func(e *jDecision) { e.Gate = strings.Repeat("a", 64) })),
		"a card that is not canonical": chainOf(t, hdr, mkDec(func(e *jDecision) { e.Card = append([]byte(" "), e.Card...); e.CardSHA256 = record.Digest(e.Card) })),
		"a bad decision word":          chainOf(t, hdr, mkDec(func(e *jDecision) { e.Decision = "maybe" })),
		"a short credential id":        chainOf(t, hdr, mkDec(func(e *jDecision) { e.CredentialID = base64.RawURLEncoding.EncodeToString(testCredential[:15]) })),
		"a padded credential id":       chainOf(t, hdr, mkDec(func(e *jDecision) { e.CredentialID = base64.URLEncoding.EncodeToString(testCredential[:17]) })),
		"a bad key id":                 chainOf(t, hdr, mkDec(func(e *jDecision) { e.KeyID = "0123" })),
		"a bad challenge id":           chainOf(t, hdr, mkDec(func(e *jDecision) { e.ChallengeID = strings.ToUpper(testChallengeID) })),
		"an act with a bad word":       chainOf(t, hdr, mk(t, actEntry("open", 0))),
		"a close without an epoch":     chainOf(t, hdr, mk(t, actEntry("close", 0))),
		"a lock with an epoch":         chainOf(t, hdr, mk(t, actEntry("lock", 2))),
		"a torn-tail record of no cut": chainOf(t, hdr, mk(t, &jTorn{Kind: jkTorn})),
		"a time with an offset":        chainOf(t, hdr, edit(swap("10:45:01Z", "10:45:01+00:00"), dec)),
		"a line over the cap": chainOf(t, hdr, func(int, string) []byte {
			return bytes.Repeat([]byte{'x'}, journalMaxLine)
		}),
	}
	for name, data := range cases {
		dir := writeFile(t, data)
		err := openRefused(t, dir, journalOptions{})
		var d *damageError
		if !errors.As(err, &d) {
			t.Errorf("%s: refused for another reason: %v", name, err)
		}
		if !bytes.Equal(readJournal(t, dir), data) {
			t.Errorf("%s: a refused open changed the file", name)
		}
		if strings.Contains(err.Error(), dir) {
			t.Errorf("%s: the error holds the path", name)
		}
	}
	// A file over the cap.
	good := chainOf(t, hdr, dec, out)
	dir := writeFile(t, good)
	if err := openRefused(t, dir, journalOptions{max: int64(len(good)) - 1}); !errors.As(err, new(*damageError)) {
		t.Errorf("a file over the cap: %v", err)
	}
	// Control: the chain the cases are made of is a good file.
	dir = writeFile(t, good)
	mustOpen(t, dir, journalOptions{}).Close()
	if !bytes.Equal(readJournal(t, dir), good) {
		t.Error("a good file was changed by the open")
	}
	// A refused open makes control decisions refuse with seat-journal-unusable,
	// and Qargi decisions still relay.
	for name, data := range cases {
		dir := writeFile(t, data)
		var logged []string
		j, closeJ := openRunJournal(dir, journalOptions{}, func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) })
		if j.status() != codeJournalUnusable || len(logged) != 1 || !strings.Contains(logged[0], codeJournalUnusable) {
			t.Errorf("%s: status %q, logged %q", name, j.status(), logged)
		}
		if strings.Contains(logged[0], dir) {
			t.Errorf("%s: the log line holds the path", name)
		}
		r := newRig(t)
		r.attach(j, r.gate)
		g := golden(t, controlcard.KindWindow)
		r.show(g)
		if o := r.g.Offer(g.card.ID, g.sha, seatapp.Reading{}, r.cur); !o.Inhibited {
			t.Errorf("%s: a control card is offered a decision", name)
		}
		_, err := r.g.DecideChallenge(context.Background(), r.tapReq(g, true))
		wantInhibited(t, name+": the challenge", err, codeJournalUnusable)
		if _, err := r.g.DecideChallenge(context.Background(), seatapp.DecideChallengeRequest{ID: "ap-20261128-0001"}); err != nil {
			t.Errorf("%s: a Qargi decision was refused: %v", name, err)
		}
		if c, _, _ := r.inner.counts(); c != 1 {
			t.Errorf("%s: %d challenges relayed, want the Qargi one", name, c)
		}
		closeJ()
		if !bytes.Equal(readJournal(t, dir), data) {
			t.Errorf("%s: the file changed", name)
		}
	}
	// A damaged byte that is only in a torn tail is not damage, but one before
	// the last newline is.
	dir = writeFile(t, append(bytes.Clone(good), "garbage"...))
	mustOpen(t, dir, journalOptions{}).Close()
}

func testPermissionsAndLinksRefused(t *testing.T) {
	mkdirMode := func(mode os.FileMode) string {
		dir := journalDir(t)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	refusedWith := func(name string, dir string, want error) {
		t.Helper()
		if err := openRefused(t, dir, journalOptions{}); err != want {
			t.Errorf("%s: refused with %v, want %v", name, err, want)
		}
	}
	for name, mode := range map[string]os.FileMode{"a folder writable by group": 0o770, "a folder writable by others": 0o707} {
		refusedWith(name, mkdirMode(mode), errOpenFolder)
	}
	// A folder that is a link to a good one.
	real := goodFile(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	refusedWith("a folder that is a link", link, errOpenFolder)
	// A path that is a file, and one that is missing under a missing parent.
	notDir := filepath.Join(t.TempDir(), "file")
	os.WriteFile(notDir, nil, 0o600)
	refusedWith("a file for a folder", notDir, errOpenFolder)
	refusedWith("a missing parent", filepath.Join(t.TempDir(), "no", "journal"), errOpenFolder)
	refusedWith("a relative path", "journal", errOpenFolder)
	refusedWith("a path with dots", real+"/../"+filepath.Base(real), errOpenFolder)
	// The file.
	dir := mkdirMode(0o700)
	target := filepath.Join(t.TempDir(), "target")
	os.WriteFile(target, nil, 0o600)
	os.Symlink(target, journalPath(dir))
	refusedWith("a file that is a link", dir, errOpenFile)
	if fi, _ := os.Stat(target); fi.Size() != 0 {
		t.Error("a link was written through")
	}
	dir = mkdirMode(0o700)
	os.WriteFile(journalPath(dir), nil, 0o644)
	os.Chmod(journalPath(dir), 0o644)
	refusedWith("a file of mode 0644", dir, errOpenFile)
	dir = mkdirMode(0o700)
	os.WriteFile(journalPath(dir), nil, 0o700)
	os.Chmod(journalPath(dir), 0o700)
	refusedWith("an executable file", dir, errOpenFile)
	dir = mkdirMode(0o700)
	if err := syscall.Mkfifo(journalPath(dir), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		refusedWith("a FIFO", dir, errOpenFile)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the open of a FIFO blocked")
	}
	dir = mkdirMode(0o700)
	os.Mkdir(journalPath(dir), 0o700)
	refusedWith("a folder for the file", dir, errOpenFile)
	// What the command makes is private. The folder is made 0700 and the file
	// 0600, with no umask to narrow them.
	old := syscall.Umask(0)
	defer syscall.Umask(old)
	fresh := journalDir(t)
	mustOpen(t, fresh, journalOptions{}).Close()
	for path, want := range map[string]os.FileMode{fresh: 0o700, journalPath(fresh): 0o600} {
		fi, err := os.Stat(path)
		if err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: mode %v, want %v (%v)", filepath.Base(path), fi.Mode().Perm(), want, err)
		}
	}
}

func testSecondWriterRefused(t *testing.T) {
	dir := journalDir(t)
	first := mustOpen(t, dir, journalOptions{})
	if err := openRefused(t, dir, journalOptions{}); err != errOpenLocked {
		t.Errorf("a second writer: %v, want the lock's refusal", err)
	}
	mustAppend(t, first, actEntry("lock", 0))
	first.Close()
	// The lock goes with the file.
	mustOpen(t, dir, journalOptions{}).Close()
}
