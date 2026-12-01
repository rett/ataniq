package launcher

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"ataniq/internal/homegate/frame"
)

// digestN is a made-up activation digest: 64 lower hex digits of the digit c.
func digestN(c byte) string { return hexOf(c, 64) }

// appendRaw appends the record r to the record file as it is, with the next
// sequence number and the chain hash of the head of st, and with no check of the
// rules of its kind: a file that a bug or an attacker wrote.
func appendRaw(t *testing.T, tr *tree, st *consumedState, r record) {
	t.Helper()
	b := r.base()
	b.Seq, b.PrevHash, b.Kind = st.headSeq+1, st.headHash, r.kind()
	line, err := encodeLine(r)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(tr.recordPath(), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Write(line); err != nil {
		t.Fatal(err)
	}
}

func init() {
	addCase("activation", "SeenInConsumedRecord", func(t *testing.T) {
		t.Run("Replay", func(t *testing.T) {
			tr := newTree(t)
			clock := newClock()
			c := tr.storeOf(clock)
			if c.st.seenEpoch != 0 || c.st.seenDigest != "" {
				t.Fatalf("a new record has seen %d %q", c.st.seenEpoch, c.st.seenDigest)
			}
			if err := c.noteActivation(5, digestN('1')); err != nil {
				t.Fatal(err)
			}
			lines := tr.recordLines()
			if len(lines) != 2 {
				t.Fatalf("lines %q", lines)
			}
			// The line is canonical: its members in the order of the wire, the
			// epoch a decimal string.
			want := `{"activation_digest":"` + digestN('1') + `","activation_epoch":"5","kind":"activation","prev_hash":"` + c.st.prevHash + `","seq":1}`
			if lines[1] != want {
				t.Errorf("line %q, want %q", lines[1], want)
			}
			if a := tr.readAnchorFile(); a.Seq != 1 || a.Hash != c.st.headHash {
				t.Errorf("the anchor %+v is not the head", a)
			}
			// The same epoch and digest again appends nothing.
			if err := c.noteActivation(5, digestN('1')); err != nil || len(tr.recordLines()) != 2 {
				t.Errorf("the same record again: %v, %d lines", err, len(tr.recordLines()))
			}
			// A lower epoch, and a reused epoch, are never appended.
			for name, c2 := range map[string]struct {
				epoch  uint64
				digest string
			}{"lower": {4, digestN('2')}, "reused": {5, digestN('2')}, "zero": {0, digestN('2')}} {
				if err := c.noteActivation(c2.epoch, c2.digest); err == nil {
					t.Errorf("%s: appended", name)
				}
			}
			if len(tr.recordLines()) != 2 {
				t.Errorf("a refused epoch changed the record: %q", tr.recordLines())
			}
			if err := c.noteActivation(6, digestN('3')); err != nil {
				t.Fatal(err)
			}
			c.Close()

			// A restart replays the last one.
			c2 := tr.storeOf(clock)
			if c2.degraded {
				t.Fatalf("degraded: %s", c2.why)
			}
			if c2.st.seenEpoch != 6 || c2.st.seenDigest != digestN('3') {
				t.Errorf("seen %d %q", c2.st.seenEpoch, c2.st.seenDigest)
			}
		})

		t.Run("LowerOrEqualIsBroken", func(t *testing.T) {
			for name, last := range map[string]uint64{"lower": 4, "equal": 5} {
				tr := newTree(t)
				clock := newClock()
				c := tr.storeOf(clock)
				if err := c.noteActivation(5, digestN('1')); err != nil {
					t.Fatal(err)
				}
				appendRaw(t, tr, c.st, &activationRec{Digest: digestN('2'), Epoch: frame.Counter(last)})
				c.Close()
				c2 := tr.storeOf(clock)
				if !c2.degraded || !strings.Contains(c2.why, "the chain is broken") {
					t.Errorf("%s: degraded %v (%s)", name, c2.degraded, c2.why)
				}
			}
			// The members are checked too.
			for name, r := range map[string]*activationRec{
				"epoch 0":      {Digest: digestN('1'), Epoch: 0},
				"short digest": {Digest: digestN('1')[:63], Epoch: 1},
				"upper digest": {Digest: strings.ToUpper(digestN('a')), Epoch: 1},
			} {
				tr := newTree(t)
				clock := newClock()
				c := tr.storeOf(clock)
				appendRaw(t, tr, c.st, r)
				c.Close()
				if c2 := tr.storeOf(clock); !c2.degraded {
					t.Errorf("%s: accepted", name)
				}
			}
		})

		t.Run("SettleIgnoresIt", func(t *testing.T) {
			rg := newRig(t)
			rg.seed(func(c *consumedStore) {
				if err := c.noteActivation(3, digestN('1')); err != nil {
					t.Fatal(err)
				}
			})
			l := rg.startLead(1, 'a')
			rg.tree.writeInstance(rg.tree.instanceWith("incarnation", oldIncarnation))
			rg.srv.Close()
			rg.fake.Crash(l.holder)
			before := rg.tree.recordLines()
			asRoot(t, 0)
			var out bytes.Buffer
			if err := Settle(rg.settleCfg(), tInst16, &out); err != nil {
				t.Fatalf("settle: %v", err)
			}
			if out.String() != "fenced "+l.holder+"\n" {
				t.Errorf("settle printed %q", out.String())
			}
			after := rg.tree.recordLines()
			count := func(lines []string) (n int) {
				for _, line := range lines {
					if strings.Contains(line, `"kind":"activation"`) {
						n++
					}
				}
				return n
			}
			if count(before) != 1 || count(after) != 1 || len(after) <= len(before) {
				t.Errorf("activation lines %d before and %d after, lines %d and %d", count(before), count(after), len(before), len(after))
			}
		})
	})
}
