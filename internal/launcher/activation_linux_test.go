package launcher

import (
	"bytes"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"ataniq/internal/activation"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/buildtags/buildtagstest"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/peercred"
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

// offState is the reader's answer when no record is installed.
func offState() activation.State {
	return activation.State{Status: activation.Off, Reason: &activation.Error{Reason: activation.ReasonAbsent, Detail: "no managed activation record is installed"}}
}

// countPeerExe counts the calls of the rig's PeerExe seam.
func countPeerExe(n *atomic.Int32) rigOption {
	return func(rg *rig) {
		old := rg.cfg.PeerExe
		rg.cfg.PeerExe = func(p peercred.Peer) (*os.File, error) {
			n.Add(1)
			return old(p)
		}
	}
}

// refusedAt asserts a refusal with the code whose detail starts with detail.
func (rg *rig) refusedAt(ok *brokerwire.OK, ref *brokerwire.Refused, code, detail string) {
	rg.t.Helper()
	rg.mustRefuse(ok, ref, code)
	if !strings.HasPrefix(ref.Detail, detail) {
		rg.t.Errorf("%s: detail %q, want it to start with %q", code, ref.Detail, detail)
	}
}

// unchanged asserts that a refused start sent no start, appended no record and
// left no go-file.
func (rg *rig) unchanged(before snapshot) {
	rg.t.Helper()
	if got := rg.snap(); got != before {
		rg.t.Errorf("starts and records %+v, were %+v", got, before)
	}
	if g := rg.goFiles(); len(g) != 0 {
		rg.t.Errorf("go-files %v", g)
	}
}

// refusedHolder starts the holder of line and asserts a refusal that changed
// nothing: no start, no append, no go-file and no folder of the launch.
func (rg *rig) refusedHolder(line string, rec launchrec.Record, code, detail string) {
	rg.t.Helper()
	before := rg.snap()
	ok, ref := rg.startHolder(line)
	rg.refusedAt(ok, ref, code, detail)
	rg.unchanged(before)
	if rg.launchFolderExists(rec) {
		rg.t.Error("a launch folder exists")
	}
}

// refusedWorkload is refusedHolder for the workload of a launch that runs.
func (rg *rig) refusedWorkload(l started, code, detail string) {
	rg.t.Helper()
	before := rg.snap()
	ok, ref := rg.startWorkload(l.line)
	rg.refusedAt(ok, ref, code, detail)
	rg.unchanged(before)
}

// closeLead fences both names of a running launch, so that the role can start
// again.
func (rg *rig) closeLead(l started) {
	rg.t.Helper()
	rg.fence(l.line, l.holder)
	rg.fake.Crash(l.holder)
	for _, n := range []string{l.holder, l.workload} {
		ok, ref := rg.fence(l.line, n)
		rg.mustOK(ok, ref)
	}
}

// activationLines returns the epochs of the activation lines of the record.
func (rg *rig) activationLines() []string {
	var out []string
	for _, k := range rg.recordKinds() {
		if strings.HasPrefix(k, "activation ") {
			out = append(out, k)
		}
	}
	return out
}

// ownTag is the build the daemon's peer file is replaced with when a test needs
// an executable that passes the build rule and is not the fixture's.
func untaggedBuild(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(buildtagstest.Fixtures(t)[buildtagstest.Untagged])
	if err != nil {
		t.Fatal(err)
	}
	return b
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

		t.Run("StartAppendsOnce", func(t *testing.T) {
			rg := newRig(t)
			var syncs []int // the number of lines of the record at each sync of it
			old := syncFile
			syncFile = func(f *os.File) error {
				if f.Name() == consumedFileName {
					syncs = append(syncs, len(rg.tree.recordLines()))
				}
				return old(f)
			}
			t.Cleanup(func() { syncFile = old })
			l := rg.startLead(1, 'a')
			kinds := rg.recordKinds()
			if len(kinds) < 2 || kinds[0] != "activation 1" || kinds[1] != "consumed" {
				t.Fatalf("the first start wrote %q", kinds)
			}
			// The record was synced with the activation line as its last line
			// (line 2) before the consumed line (line 3) was written and synced.
			at := map[int]int{}
			for i, n := range syncs {
				if _, ok := at[n]; !ok {
					at[n] = i
				}
			}
			if _, ok := at[2]; !ok || at[3] <= at[2] {
				t.Errorf("syncs at line counts %v", syncs)
			}
			// A second start under the same record appends none.
			rg.closeLead(l)
			rg.startLead(2, 'b')
			if got := strings.Join(rg.activationLines(), "|"); got != "activation 1" {
				t.Errorf("activation records %q", got)
			}
		})

		t.Run("LaterLowerLineIsRecordRollback", func(t *testing.T) {
			rg := newRig(t)
			l := rg.startLead(1, 'a')
			rg.closeLead(l)
			rg.srv.Close()
			st, err := replay([]byte(readFile(t, rg.tree.recordPath())))
			if err != nil {
				t.Fatal(err)
			}
			appendRaw(t, rg.tree, st, &activationRec{Digest: digestN('2'), Epoch: 1})
			rg.start()
			if deg, _ := rg.srv.Degraded(); !deg {
				t.Fatal("the record is not degraded")
			}
			next, rec := testRecord(t, recOpts{epoch: 2, intent: 'b'})
			rg.refusedHolder(next, rec, brokerwire.CodeRecordRollback, "")
		})

		t.Run("SettleIgnoresIt", func(t *testing.T) {
			rg := newRig(t)
			rg.seed(func(c *consumedStore) {
				if err := c.noteActivation(1, makeActivation(t, actSpec{}).digest); err != nil {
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

// atomicCount is a counter a test seam may bump from the server's goroutine.
type atomicCount struct{ n atomic.Int32 }

func (c *atomicCount) get() int  { return int(c.n.Load()) }
func (c *atomicCount) set(v int) { c.n.Store(int32(v)) }
