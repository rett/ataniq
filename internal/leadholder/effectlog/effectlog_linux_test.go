package effectlog

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func dig(s string) Digest { return Digest(sha256.Sum256([]byte(s))) }

func newDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "effects")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func mustCreate(t *testing.T, dir string, opts Options) *Log {
	t.Helper()
	l, err := Create(dir, opts)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

func mustOpen(t *testing.T, dir string, opts Options) *Log {
	t.Helper()
	l, err := Open(dir, opts)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

func logBytes(t *testing.T, dir string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, fileName))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func writeLog(t *testing.T, dir string, b []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, fileName), b, 0600); err != nil {
		t.Fatal(err)
	}
}

// pty counts the writes a holder would make.
type pty struct{ pastes, enters int }

// deliver is the holder's sequence around the log: consume, paste, record,
// recheck, Enter, record. A refusal at consume writes nothing.
func deliver(l *Log, p *pty, epoch uint64, id string, d Digest) (Outcome, error) {
	c, err := l.Consume(epoch, id, d)
	if err != nil {
		var ce *ConsumedError
		if errors.As(err, &ce) {
			return ce.Entry.Outcome, err
		}
		return "", err
	}
	p.pastes++
	if err := c.Pasted(); err != nil {
		return "", err
	}
	if err := c.BeforeEnter(); err != nil {
		return OutcomePasted, errors.Join(err, c.Suppressed())
	}
	p.enters++
	return OutcomeDelivered, c.Delivered()
}

func TestDoubleConsumeRefusedWithEarlierOutcome(t *testing.T) {
	l := mustCreate(t, newDir(t), Options{})
	c, err := l.Consume(1, "e-1", dig("a"))
	if err != nil {
		t.Fatal(err)
	}
	// The second consume is refused while the first is still uncertain.
	_, err = l.Consume(1, "e-1", dig("a"))
	var ce *ConsumedError
	if !errors.As(err, &ce) || !errors.Is(err, ErrConsumed) || errors.Is(err, ErrConflict) {
		t.Fatalf("exact duplicate: %v", err)
	}
	if !ce.Same || ce.Entry.Outcome != OutcomeConsumed || ce.Entry.ID != "e-1" || ce.Entry.Epoch != 1 {
		t.Fatalf("earlier entry: %+v", ce)
	}
	if err := c.Pasted(); err != nil {
		t.Fatal(err)
	}
	if err := c.BeforeEnter(); err != nil {
		t.Fatal(err)
	}
	if err := c.Delivered(); err != nil {
		t.Fatal(err)
	}
	_, err = l.Consume(1, "e-1", dig("a"))
	if !errors.As(err, &ce) || ce.Entry.Outcome != OutcomeDelivered {
		t.Fatalf("duplicate after delivery reports %v", err)
	}
	// The same ID with other content conflicts, and still reports the outcome.
	_, err = l.Consume(1, "e-1", dig("b"))
	if !errors.As(err, &ce) || ce.Same || !errors.Is(err, ErrConflict) || !errors.Is(err, ErrConsumed) || ce.Entry.Outcome != OutcomeDelivered {
		t.Fatalf("changed request: %v", err)
	}
	if got := l.Info().Entries; got != 1 {
		t.Fatalf("entries = %d", got)
	}
}

func TestConcurrentConsumeHasOneWinner(t *testing.T) {
	l := mustCreate(t, newDir(t), Options{})
	var wins, refused atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := l.Consume(7, "same", dig("x"))
			switch {
			case err == nil:
				wins.Add(1)
			case errors.Is(err, ErrConsumed):
				refused.Add(1)
			default:
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 || refused.Load() != 31 {
		t.Fatalf("wins %d refused %d", wins.Load(), refused.Load())
	}
}

func TestPasteAndEnterShareOneID(t *testing.T) {
	l := mustCreate(t, newDir(t), Options{})
	c, err := l.Consume(1, "e-1", dig("a"))
	if err != nil {
		t.Fatal(err)
	}
	// Enter before the paste is recorded is refused, and so is a second Enter.
	if err := c.BeforeEnter(); !errors.Is(err, ErrEnterRefused) {
		t.Fatalf("BeforeEnter before paste: %v", err)
	}
	c2, err := l.Consume(1, "e-2", dig("b"))
	if err != nil {
		t.Fatal(err)
	}
	if err := c2.Pasted(); err != nil {
		t.Fatal(err)
	}
	if err := c2.BeforeEnter(); err != nil {
		t.Fatal(err)
	}
	if err := c2.Delivered(); err != nil {
		t.Fatal(err)
	}
	if err := c2.BeforeEnter(); !errors.Is(err, ErrEnterRefused) {
		t.Fatalf("second Enter: %v", err)
	}
	if err := c2.Pasted(); !errors.Is(err, ErrBadTransition) {
		t.Fatalf("Pasted after Delivered: %v", err)
	}
	if err := c2.Suppressed(); !errors.Is(err, ErrBadTransition) {
		t.Fatalf("Suppressed after Delivered: %v", err)
	}
}

func TestEveryTransitionTable(t *testing.T) {
	all := []Outcome{OutcomeConsumed, OutcomePasted, OutcomeDelivered, OutcomeNotWritten, OutcomePartial, OutcomeSuppressed}
	want := map[[2]Outcome]bool{
		{OutcomeConsumed, OutcomePasted}: true, {OutcomeConsumed, OutcomeNotWritten}: true,
		{OutcomeConsumed, OutcomePartial}: true, {OutcomeConsumed, OutcomeDelivered}: true,
		{OutcomePasted, OutcomeDelivered}: true, {OutcomePasted, OutcomeSuppressed}: true, {OutcomePasted, OutcomePartial}: true,
	}
	for _, from := range all {
		for _, to := range all {
			if got := allowed(from, to); got != want[[2]Outcome{from, to}] {
				t.Errorf("allowed(%s, %s) = %v", from, to, got)
			}
		}
		if from.Terminal() && len(transitions[from]) != 0 {
			t.Errorf("%s is terminal and has successors", from)
		}
	}
}

func TestFreezeBetweenPasteAndEnterKeepsPartialOutcome(t *testing.T) {
	dir := newDir(t)
	l := mustCreate(t, dir, Options{})
	var p pty
	c, err := l.Consume(1, "e-1", dig("a"))
	if err != nil {
		t.Fatal(err)
	}
	p.pastes++
	if err := c.Pasted(); err != nil {
		t.Fatal(err)
	}
	l.Freeze()
	err = c.BeforeEnter()
	if !errors.Is(err, ErrEnterRefused) || !errors.Is(err, ErrFrozen) {
		t.Fatalf("BeforeEnter after freeze: %v", err)
	}
	if err := c.Suppressed(); err != nil { // an outcome can still be recorded
		t.Fatal(err)
	}
	if _, err := l.Consume(1, "e-2", dig("b")); !errors.Is(err, ErrFrozen) {
		t.Fatalf("new consume while frozen: %v", err)
	}
	// A duplicate still reads its disposition while frozen.
	var ce *ConsumedError
	if _, err := l.Consume(1, "e-1", dig("a")); !errors.As(err, &ce) || ce.Entry.Outcome != OutcomeSuppressed {
		t.Fatalf("duplicate while frozen: %v", err)
	}
	if p.enters != 0 {
		t.Fatal("enter written")
	}
	if got := l.Unresolved(); len(got) != 0 {
		t.Fatalf("unresolved %v", got)
	}
}

func TestEnterRefusedWhenEpochMovesOn(t *testing.T) {
	l := mustCreate(t, newDir(t), Options{})
	c, _ := l.Consume(1, "e-1", dig("a"))
	if err := c.Pasted(); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Consume(2, "e-2", dig("b")); err != nil {
		t.Fatal(err)
	}
	if err := c.BeforeEnter(); !errors.Is(err, ErrEnterRefused) || !errors.Is(err, ErrStaleEpoch) {
		t.Fatalf("BeforeEnter after epoch advance: %v", err)
	}
	if err := c.Delivered(); !errors.Is(err, ErrStaleEpoch) {
		t.Fatalf("Delivered after epoch advance: %v", err)
	}
}

func TestRestartReplayKeepsEveryOutcome(t *testing.T) {
	dir := newDir(t)
	l := mustCreate(t, dir, Options{})
	id := l.Info().StoreID
	ids := map[string]Outcome{}
	step := func(name string, f func(c *Claim) error, want Outcome) {
		t.Helper()
		c, err := l.Consume(3, name, dig(name))
		if err != nil {
			t.Fatal(err)
		}
		if f != nil {
			if err := f(c); err != nil {
				t.Fatal(err)
			}
		}
		ids[name] = want
	}
	step("uncertain", nil, OutcomeConsumed)
	step("pasted", func(c *Claim) error { return c.Pasted() }, OutcomePasted)
	step("delivered", func(c *Claim) error { return errors.Join(c.Pasted(), c.Delivered()) }, OutcomeDelivered)
	step("suppressed", func(c *Claim) error { return errors.Join(c.Pasted(), c.Suppressed()) }, OutcomeSuppressed)
	step("notwritten", func(c *Claim) error { return c.NotWritten() }, OutcomeNotWritten)
	step("partial", func(c *Claim) error { return c.Partial() }, OutcomePartial)
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	r := mustOpen(t, dir, Options{})
	info := r.Info()
	if info.StoreID != id || info.Epoch != 3 || info.Entries != len(ids) || info.RecoveredBytes != 0 {
		t.Fatalf("info %+v", info)
	}
	for name, want := range ids {
		e, ok := r.Lookup(name)
		if !ok || e.Outcome != want || e.Digest != dig(name) || e.Epoch != 3 {
			t.Errorf("%s: %+v %v, want %s", name, e, ok, want)
		}
		var ce *ConsumedError
		if _, err := r.Consume(3, name, dig(name)); !errors.As(err, &ce) || ce.Entry.Outcome != want {
			t.Errorf("%s: second consume after restart: %v", name, err)
		}
	}
	got := r.Unresolved()
	if len(got) != 2 || got[0].ID != "uncertain" || got[1].ID != "pasted" {
		t.Fatalf("unresolved %+v", got)
	}
	// A restarted log has no Claim and a new ID is still consumed once.
	if _, err := r.Consume(3, "fresh", dig("fresh")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Consume(2, "old", dig("old")); !errors.Is(err, ErrStaleEpoch) {
		t.Fatalf("stale epoch: %v", err)
	}
}

func TestCrashBetweenRecordAndWriteSimulated(t *testing.T) {
	dir := newDir(t)
	var p pty
	// Cut A: the record is durable, the process dies before the PTY write.
	l := mustCreate(t, dir, Options{})
	if _, err := l.Consume(1, "cut-a", dig("a")); err != nil {
		t.Fatal(err)
	}
	// Cut B: the paste happens, the process dies before any outcome record.
	if _, err := l.Consume(1, "cut-b", dig("b")); err != nil {
		t.Fatal(err)
	}
	p.pastes++
	_ = l.Close() // a crash writes nothing more
	r := mustOpen(t, dir, Options{})
	for _, id := range []string{"cut-a", "cut-b"} {
		out, err := deliver(r, &p, 1, id, dig(string(id[len(id)-1])))
		if !errors.Is(err, ErrConsumed) || out != OutcomeConsumed {
			t.Fatalf("%s after restart: %v %v", id, out, err)
		}
	}
	if p.pastes != 1 || p.enters != 0 {
		t.Fatalf("writes after restart: %+v", p)
	}
	// A normal ID goes through once, then never again.
	if out, err := deliver(r, &p, 1, "fresh", dig("f")); err != nil || out != OutcomeDelivered {
		t.Fatal(out, err)
	}
	if _, err := deliver(r, &p, 1, "fresh", dig("f")); !errors.Is(err, ErrConsumed) {
		t.Fatal(err)
	}
	if p.pastes != 2 || p.enters != 1 {
		t.Fatalf("writes: %+v", p)
	}
}

// A fault after the record is written but before it is synced models a crash at
// that cut. The caller gets no Claim, so it writes nothing; the log is broken.
func TestCrashAtEachConsumeCut(t *testing.T) {
	for _, tc := range []struct {
		op        string
		persisted bool // the record is in the file after the "crash"
	}{{"consume.written", true}, {"consume.synced", true}} {
		t.Run(tc.op, func(t *testing.T) {
			dir := newDir(t)
			l, err := open(dir, Options{}, true, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := l.Consume(1, "before", dig("0")); err != nil {
				t.Fatal(err)
			}
			l.fault = func(op string) error {
				if op == tc.op {
					return errors.New("crash")
				}
				return nil
			}
			c, err := l.Consume(1, "cut", dig("a"))
			if c != nil || !errors.Is(err, ErrBroken) {
				t.Fatalf("Consume at %s: %v %v", tc.op, c, err)
			}
			if _, err := l.Consume(1, "after", dig("b")); !errors.Is(err, ErrBroken) {
				t.Fatalf("after failure: %v", err)
			}
			_ = l.Close()
			r := mustOpen(t, dir, Options{})
			if _, ok := r.Lookup("cut"); ok != tc.persisted {
				t.Fatalf("persisted = %v", ok)
			}
			if _, ok := r.Lookup("before"); !ok {
				t.Fatal("earlier entry lost")
			}
		})
	}
}

// A power cut before the record reached the disk leaves the ID absent. The
// caller never held a Claim, so a second consume is correct.
func TestRecordLostBeforeSyncLeavesNoClaim(t *testing.T) {
	dir := newDir(t)
	l := mustCreate(t, dir, Options{})
	if _, err := l.Consume(1, "kept", dig("k")); err != nil {
		t.Fatal(err)
	}
	size := int64(len(logBytes(t, dir)))
	if _, err := l.Consume(1, "lost", dig("l")); err != nil {
		t.Fatal(err)
	}
	_ = l.Close()
	if err := os.Truncate(filepath.Join(dir, fileName), size); err != nil {
		t.Fatal(err)
	}
	r := mustOpen(t, dir, Options{})
	if r.Info().RecoveredBytes != 0 {
		t.Fatal("nothing torn")
	}
	if _, err := r.Consume(1, "lost", dig("l")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Consume(1, "kept", dig("k")); !errors.Is(err, ErrConsumed) {
		t.Fatal(err)
	}
}

func TestTornTailIsTruncatedAtEveryOffset(t *testing.T) {
	dir := newDir(t)
	l := mustCreate(t, dir, Options{})
	c, err := l.Consume(1, "first", dig("f"))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Pasted(); err != nil {
		t.Fatal(err)
	}
	keep := int64(len(logBytes(t, dir)))
	if err := c.Delivered(); err != nil {
		t.Fatal(err)
	}
	_ = l.Close()
	full := logBytes(t, dir)
	tail := int64(len(full)) - keep
	for cut := int64(0); cut < tail; cut++ { // every strict prefix of the last line, newline included
		writeLog(t, dir, full[:keep+cut])
		r, err := Open(dir, Options{})
		if err != nil {
			t.Fatalf("cut %d: %v", cut, err)
		}
		if r.Info().RecoveredBytes != cut {
			t.Fatalf("cut %d: recovered %d", cut, r.Info().RecoveredBytes)
		}
		e, ok := r.Lookup("first")
		if !ok || e.Outcome != OutcomePasted {
			t.Fatalf("cut %d: %+v %v", cut, e, ok)
		}
		if got := int64(len(logBytes(t, dir))); got != keep {
			t.Fatalf("cut %d: file is %d bytes, want %d", cut, got, keep)
		}
		// The recovered log takes new records and replays cleanly.
		if _, err := r.Consume(1, "next", dig("n")); err != nil {
			t.Fatal(err)
		}
		_ = r.Close()
		r2 := mustOpen(t, dir, Options{})
		if r2.Info().RecoveredBytes != 0 || r2.Info().Entries != 2 {
			t.Fatalf("cut %d: reopen %+v", cut, r2.Info())
		}
		_ = r2.Close()
	}
	// The complete file keeps the later outcome.
	writeLog(t, dir, full)
	r := mustOpen(t, dir, Options{})
	if e, _ := r.Lookup("first"); e.Outcome != OutcomeDelivered {
		t.Fatalf("full file: %+v", e)
	}
}

func TestCorruptLogIsRefusedAndLeftAlone(t *testing.T) {
	dir := newDir(t)
	l := mustCreate(t, dir, Options{})
	hdr := l.storeID
	c, _ := l.Consume(1, "one", dig("1"))
	_ = c.Pasted()
	_, _ = l.Consume(1, "two", dig("2"))
	_ = l.Close()
	good := logBytes(t, dir)
	lines := bytes.SplitAfter(good, []byte("\n"))
	lines = lines[:len(lines)-1] // drop the empty remainder
	join := func(ls ...[]byte) []byte { return bytes.Join(ls, nil) }
	flip := func(b []byte, at int) []byte {
		c := bytes.Clone(b)
		c[at] ^= 0x01
		return c
	}
	cases := map[string][]byte{
		"flipped byte in the header":          flip(good, 12),
		"flipped byte in a middle line":       flip(good, len(lines[0])+12),
		"flipped byte in a complete last":     flip(good, len(good)-5),
		"complete last line, bad checksum":    join(lines[0], lines[1], lines[2], []byte("00000000 {\"t\":\"o\"}\n")),
		"garbage line":                        join(good, []byte("not a record\n")),
		"empty line":                          join(good, []byte("\n")),
		"no header":                           join(lines[1], lines[2]),
		"empty file":                          {},
		"torn header only":                    lines[0][:len(lines[0])-3],
		"duplicate ID":                        join(good, lines[1]),
		"outcome for an unknown ID":           join(good, frame(record{T: "o", Epoch: 1, ID: "ghost", Outcome: "pasted"})),
		"illegal transition":                  join(good, frame(record{T: "o", Epoch: 1, ID: "one", Outcome: "partial"}), frame(record{T: "o", Epoch: 1, ID: "one", Outcome: "pasted"})),
		"unknown outcome":                     join(good, frame(record{T: "o", Epoch: 1, ID: "two", Outcome: "gone"})),
		"epoch goes down":                     join(good, frame(record{T: "c", Epoch: 2, ID: "x", Digest: strings.Repeat("ab", 32)}), frame(record{T: "c", Epoch: 1, ID: "y", Digest: strings.Repeat("ab", 32)})),
		"zero epoch":                          join(good, frame(record{T: "c", ID: "x", Digest: strings.Repeat("ab", 32)})),
		"zero digest":                         join(good, frame(record{T: "c", Epoch: 1, ID: "x", Digest: strings.Repeat("00", 32)})),
		"bad ID":                              join(good, frame(record{T: "c", Epoch: 1, ID: "a b", Digest: strings.Repeat("ab", 32)})),
		"second header":                       join(good, encodeHeader(hdr, 0)),
		"unknown record type":                 join(good, frame(record{T: "z", Epoch: 1, ID: "x"})),
		"unknown field":                       join(good, withCRC(`{"t":"c","e":1,"i":"x","d":"`+strings.Repeat("ab", 32)+`","x":1}`)),
		"header with a bad store identity":    join(frame(record{T: "h", V: 1, Store: "zz"}), lines[1]),
		"header of another version":           join(frame(record{T: "h", V: 2, Store: hdr}), lines[1]),
		"over the size bound":                 bytes.Repeat(lines[1], int(maxFileBytes(MinMaxEntries)/int64(len(lines[1])))+2),
		"non-canonical order of the fields":   join(good, withCRC(`{"i":"x","t":"c","e":1,"d":"`+strings.Repeat("ab", 32)+`"}`)),
		"nul byte in the middle of a payload": join(good, withCRC("{\"t\":\"c\"\x00}")),
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			writeLog(t, dir, content)
			_, err := Open(dir, Options{MaxEntries: MinMaxEntries})
			if !errors.Is(err, ErrCorrupt) {
				t.Fatalf("Open: %v", err)
			}
			if got := logBytes(t, dir); !bytes.Equal(got, content) {
				t.Fatal("a refused file was changed")
			}
			// Create refuses to adopt it as well.
			if _, err := Create(dir, Options{}); !errors.Is(err, os.ErrExist) {
				t.Fatalf("Create over it: %v", err)
			}
		})
	}
}

func withCRC(payload string) []byte {
	return fmt.Appendf(nil, "%08x %s\n", crc32.ChecksumIEEE([]byte(payload)), payload)
}

func TestEveryByteFlipIsRefusedOrRecoveredNeverPanics(t *testing.T) {
	dir := newDir(t)
	l := mustCreate(t, dir, Options{})
	for i := 0; i < 3; i++ {
		c, _ := l.Consume(1, fmt.Sprintf("id-%d", i), dig(fmt.Sprint(i)))
		_ = c.Pasted()
		_ = c.Delivered()
	}
	_ = l.Close()
	good := logBytes(t, dir)
	for i := range good {
		bad := bytes.Clone(good)
		bad[i] ^= 0x20
		writeLog(t, dir, bad)
		r, err := Open(dir, Options{})
		if err != nil {
			if !errors.Is(err, ErrCorrupt) {
				t.Fatalf("flip %d: %v", i, err)
			}
			continue
		}
		// Only the final newline can turn into a torn tail; nothing consumed is lost.
		if i != len(good)-1 {
			t.Fatalf("flip %d was accepted", i)
		}
		if e, ok := r.Lookup("id-2"); !ok || e.Outcome != OutcomePasted {
			t.Fatalf("flip %d: %+v", i, e)
		}
		_ = r.Close()
	}
}

func TestMissingFileIsNotReplacedByOpen(t *testing.T) {
	dir := newDir(t)
	if _, err := Open(dir, Options{}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Open of an empty directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, fileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("Open created the file")
	}
	l := mustCreate(t, dir, Options{})
	_ = l.Close()
	if _, err := Create(dir, Options{}); !errors.Is(err, os.ErrExist) {
		t.Fatalf("second Create: %v", err)
	}
}

func TestRetentionNeverForgetsAnIDInsideItsEpoch(t *testing.T) {
	dir := newDir(t)
	opts := Options{MaxEntries: MinMaxEntries}
	l := mustCreate(t, dir, opts)
	bound := maxFileBytes(opts.MaxEntries)
	for i := 0; i < opts.MaxEntries; i++ {
		c, err := l.Consume(5, fmt.Sprintf("id-%d", i), dig(fmt.Sprint(i)))
		if err != nil {
			t.Fatalf("consume %d: %v", i, err)
		}
		if err := errors.Join(c.Pasted(), c.Delivered()); err != nil {
			t.Fatal(err)
		}
	}
	// The table is full: the next ID is refused and nothing is evicted.
	if _, err := l.Consume(5, "overflow", dig("o")); !errors.Is(err, ErrFull) {
		t.Fatalf("overflow: %v", err)
	}
	if _, ok := l.Lookup("overflow"); ok {
		t.Fatal("refused ID recorded")
	}
	check := func(l *Log) {
		t.Helper()
		for i := 0; i < opts.MaxEntries; i++ {
			var ce *ConsumedError
			if _, err := l.Consume(5, fmt.Sprintf("id-%d", i), dig(fmt.Sprint(i))); !errors.As(err, &ce) || ce.Entry.Outcome != OutcomeDelivered {
				t.Fatalf("id-%d forgotten: %v", i, err)
			}
		}
	}
	check(l)
	if got := int64(len(logBytes(t, dir))); got > bound {
		t.Fatalf("file %d over the bound %d", got, bound)
	}
	// After a restart nothing is evicted either.
	_ = l.Close()
	r := mustOpen(t, dir, opts)
	check(r)
	// A higher epoch is the only forgetting: the file shrinks to its header.
	if _, err := r.Consume(6, "id-0", dig("fresh")); err != nil {
		t.Fatal(err)
	}
	if info := r.Info(); info.Epoch != 6 || info.Entries != 1 {
		t.Fatalf("info after advance %+v", info)
	}
	if _, err := r.Consume(5, "id-1", dig("1")); !errors.Is(err, ErrStaleEpoch) {
		t.Fatalf("old epoch after advance: %v", err)
	}
	if got := len(logBytes(t, dir)); got > 1024 {
		t.Fatalf("file did not shrink: %d", got)
	}
	_ = r.Close()
	r2 := mustOpen(t, dir, opts)
	if info := r2.Info(); info.Epoch != 6 || info.Entries != 1 {
		t.Fatalf("info after restart %+v", info)
	}
	if _, err := r2.Consume(5, "id-1", dig("1")); !errors.Is(err, ErrStaleEpoch) {
		t.Fatalf("old epoch after restart: %v", err)
	}
	if _, err := r2.Consume(6, "id-0", dig("fresh")); !errors.Is(err, ErrConsumed) {
		t.Fatal(err)
	}
}

func TestEpochAdvanceCrashCuts(t *testing.T) {
	for _, op := range []string{"compact.created", "compact.written", "compact.file-synced", "compact.renamed", "compact.dir-synced"} {
		t.Run(op, func(t *testing.T) {
			dir := newDir(t)
			l, err := open(dir, Options{}, true, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := l.Consume(1, "old", dig("o")); err != nil {
				t.Fatal(err)
			}
			l.fault = func(got string) error {
				if got == op {
					return errors.New("crash")
				}
				return nil
			}
			if _, err := l.Consume(2, "new", dig("n")); !errors.Is(err, ErrBroken) {
				t.Fatalf("Consume: %v", err)
			}
			if _, err := l.Consume(1, "old", dig("o")); !errors.Is(err, ErrBroken) {
				t.Fatalf("after failure: %v", err)
			}
			_ = l.Close()
			r := mustOpen(t, dir, Options{})
			renamed := op == "compact.renamed" || op == "compact.dir-synced"
			// Either the old epoch is intact or the new one is whole: no mixture.
			if renamed {
				if r.Info().Epoch != 2 || r.Info().Entries != 0 {
					t.Fatalf("after the rename: %+v", r.Info())
				}
				if _, err := r.Consume(1, "old", dig("o")); !errors.Is(err, ErrStaleEpoch) {
					t.Fatal(err)
				}
			} else {
				if r.Info().Epoch != 1 || r.Info().Entries != 1 {
					t.Fatalf("before the rename: %+v", r.Info())
				}
				if _, err := r.Consume(1, "old", dig("o")); !errors.Is(err, ErrConsumed) {
					t.Fatal(err)
				}
			}
			if _, err := r.Consume(2, "new", dig("n")); err != nil {
				t.Fatalf("retry of the advance: %v", err)
			}
			if _, err := os.Lstat(filepath.Join(dir, tempName)); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
		})
	}
}

func TestCreateCrashCutsLeaveNothingAdopted(t *testing.T) {
	for _, op := range []string{"create.created", "create.written", "create.file-synced", "create.linked"} {
		t.Run(op, func(t *testing.T) {
			dir := newDir(t)
			_, err := open(dir, Options{}, true, func(got string) error {
				if got == op {
					return errors.New("crash")
				}
				return nil
			})
			if err == nil {
				t.Fatal("Create survived its fault")
			}
			// The lock was released and either no file exists or a whole one does.
			l, err := Open(dir, Options{})
			switch {
			case errors.Is(err, os.ErrNotExist):
				l = mustCreate(t, dir, Options{})
			case err != nil:
				t.Fatalf("Open after a crash at %s: %v", op, err)
			}
			if l.Info().Entries != 0 || l.Info().StoreID == "" {
				t.Fatalf("info %+v", l.Info())
			}
			_ = l.Close()
		})
	}
}

func TestOneOwnerAtATime(t *testing.T) {
	dir := newDir(t)
	l := mustCreate(t, dir, Options{})
	if _, err := Open(dir, Options{}); !errors.Is(err, ErrOwned) {
		t.Fatalf("second Open: %v", err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal("Close is not idempotent")
	}
	if _, err := l.Consume(1, "x", dig("x")); !errors.Is(err, ErrClosed) {
		t.Fatalf("after Close: %v", err)
	}
	r := mustOpen(t, dir, Options{})
	_ = r
}

func TestUnsafeStorageIsRefused(t *testing.T) {
	root := t.TempDir()
	open0755 := filepath.Join(root, "open")
	if err := os.Mkdir(open0755, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(open0755, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(open0755, Options{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("0755 directory: %v", err)
	}
	real := filepath.Join(root, "real")
	if err := os.Mkdir(real, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(link, Options{}); err == nil {
		t.Fatal("symlinked directory accepted")
	}
	if _, err := Create("relative/dir", Options{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("relative path: %v", err)
	}
	l := mustCreate(t, real, Options{})
	info, err := os.Stat(filepath.Join(real, fileName))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("log mode: %v %v", info, err)
	}
	_ = l.Close()
	if err := os.Chmod(filepath.Join(real, fileName), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(real, Options{}); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("0644 log: %v", err)
	}
	if err := os.Chmod(filepath.Join(real, fileName), 0600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(real, "other")
	if err := os.Link(filepath.Join(real, fileName), other); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(real, Options{}); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("log with two links: %v", err)
	}
}

func TestArgumentsAreChecked(t *testing.T) {
	l := mustCreate(t, newDir(t), Options{})
	for name, f := range map[string]func() error{
		"zero epoch":  func() error { _, e := l.Consume(0, "x", dig("x")); return e },
		"empty ID":    func() error { _, e := l.Consume(1, "", dig("x")); return e },
		"long ID":     func() error { _, e := l.Consume(1, strings.Repeat("a", MaxIDLen+1), dig("x")); return e },
		"bad byte":    func() error { _, e := l.Consume(1, "a/b", dig("x")); return e },
		"newline":     func() error { _, e := l.Consume(1, "a\nb", dig("x")); return e },
		"zero digest": func() error { _, e := l.Consume(1, "x", Digest{}); return e },
	} {
		if err := f(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := l.Consume(1, strings.Repeat("a", MaxIDLen), dig("x")); err != nil {
		t.Fatalf("longest ID: %v", err)
	}
	for _, n := range []int{-1, MinMaxEntries - 1, MaxMaxEntries + 1} {
		if _, err := Create(newDir(t), Options{MaxEntries: n}); !errors.Is(err, ErrInvalid) {
			t.Errorf("MaxEntries %d: %v", n, err)
		}
	}
}

func TestLongestRecordsStayUnderTheLineBound(t *testing.T) {
	l := mustCreate(t, newDir(t), Options{})
	id := strings.Repeat("Z", MaxIDLen)
	c, err := l.Consume(^uint64(0), id, Digest{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff})
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(c.Pasted(), c.Delivered()); err != nil {
		t.Fatal(err)
	}
	if line := encodeOutcome(^uint64(0), id, OutcomeNotWritten); len(line) > maxLine {
		t.Fatalf("outcome line %d", len(line))
	}
}
