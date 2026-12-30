package sessionpane_test

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"sync"
	"testing"

	"ataniq/internal/terminalconsole/sessionpane"
	"ataniq/internal/terminalconsole/sessionreplay"
)

// The property of this file: a still picture is the whole screen, whatever is
// half received when it is taken. The parser calls into the emulator only for
// a printed character, an executed control or a finished sequence, so an open
// sequence has not changed anything yet.

// stillStats counts what a run of the property did.
type stillStats struct{ pictures, followed, compared int }

// restoreJunk restores snap into a pane that held something else before.
func restoreJunk(t testing.TB, rng *rand.Rand, snap []byte) *sessionpane.Pane {
	t.Helper()
	cols, rows, data := junk(rng)
	p := sessionpane.New(cols, rows, sessionpane.Options{})
	p.Write(data)
	if err := p.Restore(snap); err != nil {
		p.Close()
		t.Fatalf("restore: %v", err)
	}
	return p
}

// stills runs a pane through ops. At a boundary between two operations where
// the pane is not quiescent and pick says so, a viewer that held something else
// is restored from a still picture of it and compared. The viewer is not fed
// what follows. At the next quiet boundary it is restored from a snapshot, and
// then it follows the output for a while. At most max pictures are taken.
func stills(t testing.TB, cols, rows int, ops []propOp, rng *rand.Rand, max int, pick func() bool) (st stillStats) {
	t.Helper()
	const followOps = 12
	a := sessionpane.New(cols, rows, sessionpane.Options{})
	defer a.Close()
	var viewer *sessionpane.Pane
	defer func() {
		if viewer != nil {
			viewer.Close()
		}
	}()
	waits, left := false, 0 // for a quiet point, and operations still to follow
	for i, op := range ops {
		op.apply(a)
		if left > 0 {
			op.apply(viewer)
			if d := sameState(a, viewer); d != "" {
				t.Fatalf("after a still picture and a snapshot the viewer differs after operation %d: %s", i, d)
			}
			left--
			st.compared++
		}
		if a.Quiescent() {
			if waits {
				if err := viewer.Restore(snapshotOf(t, a)); err != nil {
					t.Fatalf("restore of the snapshot after operation %d: %v", i, err)
				}
				if d := sameState(a, viewer); d != "" {
					t.Fatalf("the viewer restored from the snapshot after operation %d differs at once: %s", i, d)
				}
				waits, left = false, followOps
				st.followed++
			}
			continue
		}
		if waits || left > 0 || st.pictures == max || !pick() {
			continue
		}
		still, err := a.AppendStill(nil)
		if err != nil {
			t.Fatalf("still picture after operation %d: %v", i, err)
		}
		if viewer != nil {
			viewer.Close()
		}
		viewer = restoreJunk(t, rng, still)
		if d := sameState(a, viewer); d != "" {
			t.Fatalf("the still picture after operation %d, which ends in %q, differs: %s", i, op.data, d)
		}
		if !viewer.Quiescent() {
			t.Fatalf("the pane restored from the still picture after operation %d is not quiescent", i)
		}
		if !bytes.Equal(snapshotOf(t, viewer), still) {
			t.Fatalf("the snapshot of the pane restored from the still picture after operation %d has other bytes", i)
		}
		waits = true
		st.pictures++
	}
	return st
}

// openTails leave the parser in each of its states but ground, with nothing
// that takes effect before the end.
var openTails = []string{
	"\x1b", "\x1b(", "\x1b[", "\x1b[1;", "\x1b[1 ", "\x1b]0;t",
	"\x1bP", "\x1bP1", "\x1bP1$", "\x1bP1$rab", "\x1b_ab", "\x1b^ab", "\x1bXab",
	"\xc3", "\xe4\xb8", "\xf0\x9f\x91",
	"\x9b1", "\x9d0;t", "\x90q",
}

func TestStillIsWhole(t *testing.T) {
	seeds, tokens, repeats, want := 28, 450, 2, 100
	if raceEnabled {
		// As in TestSnapshotFollowsTheSource.
		seeds, tokens, repeats, want = 6, 300, 1, 25
	}
	var mu sync.Mutex
	var total stillStats
	record := func(s stillStats) {
		mu.Lock()
		defer mu.Unlock()
		total.pictures += s.pictures
		total.followed += s.followed
		total.compared += s.compared
	}
	t.Run("streams", func(t *testing.T) {
		for _, name := range sessionreplay.FixtureNames() {
			for k := uint64(1); k <= uint64(repeats); k++ {
				t.Run(fmt.Sprintf("%s/%d", name, k), func(t *testing.T) {
					t.Parallel()
					rng := rand.New(rand.NewPCG(k, 11))
					cols, rows, ops := fixtureOps(t, name, rng)
					record(stills(t, cols, rows, ops, rng, 8, func() bool { return rng.IntN(3) == 0 }))
				})
			}
		}
		for seed := uint64(1); seed <= uint64(seeds); seed++ {
			t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) {
				t.Parallel()
				rng := rand.New(rand.NewPCG(seed, 5))
				cols, rows, ops := genStream(rng, tokens)
				record(stills(t, cols, rows, ops, rng, 8, func() bool { return rng.IntN(8) == 0 }))
			})
		}
	})
	t.Logf("%d still pictures, %d viewers that went on from a snapshot, %d comparisons", total.pictures, total.followed, total.compared)
	if total.pictures < want {
		t.Errorf("only %d still pictures were taken, want %d", total.pictures, want)
	}
	if total.followed < want/2 {
		t.Errorf("only %d viewers went on from a snapshot, want %d", total.followed, want/2)
	}

	t.Run("an open sequence has changed nothing", func(t *testing.T) {
		check := func(what string, cols, rows int, before []propOp) (quiet bool) {
			for _, tail := range openTails {
				p := newPane(t, cols, rows, sessionpane.Options{})
				for _, op := range before {
					op.apply(p)
				}
				if !p.Quiescent() {
					return false
				}
				snap := snapshotOf(t, p)
				p.Write([]byte(tail))
				if p.Quiescent() {
					t.Fatalf("%s: quiescent after %q", what, tail)
				}
				if still, err := p.AppendStill(nil); err != nil || !bytes.Equal(still, snap) {
					t.Errorf("%s: the still picture after %q is not the snapshot before it (%v)", what, tail, err)
				}
			}
			return true
		}
		if !check("the rich stream", 30, 8, []propOp{{data: []byte(richStream)}}) {
			t.Fatal("the rich stream ends in a sequence")
		}
		const streams = 5
		done := 0
		for seed := uint64(1); seed <= 100 && done < streams; seed++ {
			cols, rows, ops := genStream(rand.New(rand.NewPCG(seed, 7)), 120)
			if check(fmt.Sprintf("stream %d", seed), cols, rows, ops) {
				done++
			}
		}
		if done < streams {
			t.Errorf("only %d streams end quiet, want %d", done, streams)
		}
	})

	t.Run("a control inside a sequence", func(t *testing.T) {
		p := newPane(t, 20, 4, sessionpane.Options{})
		p.Write([]byte("ab\x1b[3\n"))
		if p.Quiescent() {
			t.Fatal("the control ended the sequence")
		}
		still, err := p.AppendStill(nil)
		if err != nil {
			t.Fatal(err)
		}
		q := restoreJunk(t, rand.New(rand.NewPCG(1, 2)), still)
		defer q.Close()
		if d := sameState(p, q); d != "" {
			t.Fatalf("the still picture differs: %s", d)
		}
		if y := sessionpane.EmulatorState(q).Screens[0].Cursor.Y; y != 1 {
			t.Errorf("the cursor of the picture is on line %d, want 1", y)
		}
	})
}

// At ground the two are the same, and both append to dst.
func TestStillOfAQuietPane(t *testing.T) {
	p := richPane(t)
	want := append([]byte("head"), snapshotOf(t, p)...)
	if got, err := p.AppendStill([]byte("head")); err != nil || !bytes.Equal(got, want) {
		t.Errorf("AppendStill at ground: %v, equal to AppendSnapshot %v", err, bytes.Equal(got, want))
	}
}
