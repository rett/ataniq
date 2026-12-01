package launcher

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/leadunit"
)

// Nothing happened: no start, no record appended, no go-file, no launch folder.
type snapshot struct {
	starts, records int
}

func (rg *rig) snap() snapshot { return snapshot{rg.starts(), rg.records()} }

// goFiles lists the go-files on disk.
func (rg *rig) goFiles() []string {
	rg.t.Helper()
	ents, err := os.ReadDir(rg.tree.abs(filepath.Join(rg.tree.lay.LauncherRun, goFolderName)))
	if err != nil {
		rg.t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

func (rg *rig) launchFolderExists(r launchrec.Record) bool {
	l, _ := rg.folders(r)
	_, err := os.Lstat(l)
	return err == nil
}

// nothingHappened asserts that a refused start changed nothing.
func (rg *rig) nothingHappened(before snapshot, r launchrec.Record) {
	rg.t.Helper()
	if got := rg.snap(); got != before {
		rg.t.Errorf("starts and records %+v, were %+v", got, before)
	}
	if g := rg.goFiles(); len(g) != 0 {
		rg.t.Errorf("go-files %v", g)
	}
	if rg.launchFolderExists(r) {
		rg.t.Error("a launch folder exists")
	}
	if len(rg.ptys) != 0 {
		rg.t.Error("a pseudo-terminal was opened")
	}
}

func flipHex(line, member string) string {
	i := strings.Index(line, `"`+member+`":"`)
	if i < 0 {
		panic("no member " + member)
	}
	j := i + len(member) + 4
	c := byte('0')
	if line[j] == '0' {
		c = '1'
	}
	return line[:j] + string(c) + line[j+1:]
}

func init() {
	addCase("bound", "StartVerifies", func(t *testing.T) {
		type tc struct {
			name string
			code string
			line func(rg *rig) (string, launchrec.Record)
			pre  func(rg *rig)
		}
		plain := func(o recOpts) func(rg *rig) (string, launchrec.Record) {
			return func(rg *rig) (string, launchrec.Record) { return testRecord(t, o) }
		}
		cases := []tc{
			{"past not_after", brokerwire.CodeExpired, plain(recOpts{}), func(rg *rig) {
				rg.clock.set(bootA, 1_000_000_000_000+launchrec.StartWindowNS+1)
			}},
			{"before it was issued", brokerwire.CodeExpired, plain(recOpts{}), func(rg *rig) { rg.clock.set(bootA, 999_000_000_000) }},
			{"another boot", brokerwire.CodeOtherBoot, plain(recOpts{boot: bootB}), nil},
			{"a flipped byte", brokerwire.CodeBadSignature, func(rg *rig) (string, launchrec.Record) {
				l, r := testRecord(t, recOpts{})
				return flipHex(l, "public_digest"), r
			}, nil},
			{"another key", brokerwire.CodeBadSignature, plain(recOpts{key: otherTestKey()}), nil},
			{"a foreign log id", brokerwire.CodeForeignLog, plain(recOpts{logID: hexOf('c', 32)}), nil},
			{"another incarnation", brokerwire.CodeForeignInstance, plain(recOpts{}), func(rg *rig) {
				rg.tree.writeInstance(rg.tree.instanceWith("incarnation", hexOf('c', 32)))
			}},
			{"the workload's name", brokerwire.CodeNameMismatch, func(rg *rig) (string, launchrec.Record) {
				return testRecord(t, recOpts{raw: true, mutate: func(r *launchrec.Record) {
					w, err := r.WorkloadName()
					if err != nil {
						t.Fatal(err)
					}
					r.Unit.Name = w
				}})
			}, nil},
			{"a lead without a decision", brokerwire.CodeDecisionMissing, plain(recOpts{noDecide: true}), nil},
			{"not a record", brokerwire.CodeMalformed, func(rg *rig) (string, launchrec.Record) {
				_, r := testRecord(t, recOpts{})
				return `{"role":"p/lead"}`, r
			}, nil},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				rg := newRig(t)
				if c.pre != nil {
					c.pre(rg)
				}
				line, rec := c.line(rg)
				before := rg.snap()
				ok, ref := rg.startHolder(line)
				rg.mustRefuse(ok, ref, c.code)
				rg.nothingHappened(before, rec)
			})
		}
		// The good record starts.
		rg := newRig(t)
		rg.startLead(1, 'a')
		if rg.starts() != 1 {
			t.Errorf("starts %d", rg.starts())
		}
	})

	addCase("bound", "StartConsumesName", func(t *testing.T) {
		rg := newRig(t)
		var seenGoFile bool
		rg.units.onStart = func(spec leadunit.Spec) {
			seenGoFile = rg.fake.GoFilePresent(spec.GoFile)
		}
		l := rg.startLead(1, 'a')
		if !seenGoFile {
			t.Error("the holder's go-file was not there when the start was sent")
		}
		want := []string{
			"activation 1",
			"consumed",
			"send " + l.holder,
			"result " + l.holder + " ok",
			"observed " + l.holder,
		}
		if got := rg.recordKinds(); strings.Join(got, "|") != strings.Join(want, "|") {
			t.Fatalf("records %q, want %q", got, want)
		}
		ls := rg.tree.recordLines()
		cons, err := decodeRecord([]byte(ls[2]))
		if err != nil {
			t.Fatal(err)
		}
		c := cons.(*consumedRec)
		if len(c.Names) != 2 || c.Names[0] != l.holder || c.Names[1] != l.workload {
			t.Errorf("names %v", c.Names)
		}
		if c.RecordDigest != sum([]byte(l.line)) || c.TupleDigest != l.rec.Unit.TupleDigest || c.Role != "p/lead" || c.Inst16 != tInst16 ||
			c.Incarnation != tIncarnation || c.LogID != tLogID || c.Parent != nil || c.BootID != bootA {
			t.Errorf("consumed record %+v", c)
		}
		specs := rg.fake.StartedSpecs()
		if len(specs) != 1 || specs[0].Unit != l.holder {
			t.Fatalf("started specs %+v", specs)
		}
		if rg.fake.GoFilePresent(specs[0].GoFile) {
			t.Error("the holder's go-file is still in the fake")
		}
		if g := rg.goFiles(); len(g) != 0 {
			t.Errorf("go-files on disk %v", g)
		}
		if a := rg.tree.readAnchorFile(); a.Seq != 5 {
			t.Errorf("anchor %+v", a)
		}
	})

	addCase("bound", "SecondUseRefused", func(t *testing.T) {
		rg := newRig(t)
		l := rg.startLead(1, 'a')
		before := rg.snap()
		ok, ref := rg.startHolder(l.line)
		rg.mustRefuse(ok, ref, brokerwire.CodeNameUsed)
		other, _ := testRecord(t, recOpts{mutate: func(r *launchrec.Record) { r.RequestID = hexOf('7', 32) }})
		if other == l.line {
			t.Fatal("the second record is the first")
		}
		ok, ref = rg.startHolder(other)
		rg.mustRefuse(ok, ref, brokerwire.CodeNameUsed)
		if got := rg.snap(); got != before {
			t.Errorf("a second use changed %+v to %+v", before, got)
		}
	})

	addCase("bound", "NoActivationZeroUnits", func(t *testing.T) {
		rg := newRig(t, noActivation())
		line, rec := testRecord(t, recOpts{})
		before := rg.snap()
		ok, ref := rg.startHolder(line)
		rg.mustRefuse(ok, ref, brokerwire.CodeActivationOff)
		if ref.Detail != "no activation reader" {
			t.Errorf("detail %q", ref.Detail)
		}
		rg.nothingHappened(before, rec)
		ok, ref = rg.startWorkload(line)
		rg.mustRefuse(ok, ref, brokerwire.CodeActivationOff)
		rg.nothingHappened(before, rec)
		// A query still answers.
		ok, ref = rg.consumed(rec.Unit.Name)
		if a := rg.mustOK(ok, ref); a.Consumed == nil || *a.Consumed != (brokerwire.ConsumedBody{}) {
			t.Errorf("consumed %+v", a.Consumed)
		}

		// A launch that is running: the stops are served with no activation
		// check, and a new launch of the role is still refused.
		rg2 := newRig(t)
		l := rg2.startLead(1, 'a')
		rg2.cfg.Activation = nil
		rg2.start()
		before = rg2.snap()
		ok, ref = rg2.inspect(l.line, l.holder)
		if a := rg2.mustOK(ok, ref); a.State == nil || !a.State.Loaded {
			t.Errorf("inspect: %+v", a.State)
		}
		ok, ref = rg2.fence(l.line, l.holder)
		if a := rg2.mustOK(ok, ref); a.State == nil || !a.State.Loaded {
			t.Errorf("fence: %+v", a.State)
		}
		ok, ref = rg2.consumed(l.holder)
		if a := rg2.mustOK(ok, ref); a.Consumed == nil || !a.Consumed.Consumed {
			t.Errorf("consumed: %+v", a.Consumed)
		}
		next, _ := testRecord(t, recOpts{epoch: 2, intent: 'b'})
		ok, ref = rg2.startHolder(next)
		rg2.mustRefuse(ok, ref, brokerwire.CodeActivationOff)
		if got := rg2.snap(); got != before {
			t.Errorf("%+v, was %+v", got, before)
		}
	})
}
