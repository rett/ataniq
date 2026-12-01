package noaicheck

import (
	"os"
	"reflect"
	"testing"
	"time"

	"ataniq/internal/buildtags"
	"ataniq/internal/buildtags/buildtagstest"
)

// plantBin writes the fixture variant, or the text, at rel as an executable.
func plantBin(f *fixture, rel, text string) {
	f.t.Helper()
	f.file(rel, text)
	if err := os.Chmod(f.abs(rel), 0o755); err != nil {
		f.t.Fatal(err)
	}
}

func plantVariant(f *fixture, rel, variant string) {
	f.t.Helper()
	data, err := os.ReadFile(buildtagstest.Fixtures(f.t)[variant])
	if err != nil {
		f.t.Fatal(err)
	}
	plantBin(f, rel, string(data))
}

// checkRelease runs CheckRelease on the release folder of the fixture.
func checkRelease(t *testing.T, f *fixture) *Checker {
	t.Helper()
	c := f.checker(testLists())
	within(t, func() {
		if err := c.CheckRelease(f.abs(releaseDir)); err != nil {
			t.Fatal(err)
		}
	})
	return c
}

func TestTaggedBinary(t *testing.T) {
	disp := "/" + releaseDir
	t.Run("NoaicheckHit", func(t *testing.T) {
		for _, variant := range buildtagstest.Variants() {
			t.Run(variant, func(t *testing.T) {
				f := newFixture(t)
				plantVariant(f, releaseDir+"/bin/fixture", variant)
				var want []Hit
				switch variant {
				case buildtagstest.MarkOnly:
					want = []Hit{{KindTaggedBinary, disp + "/bin/fixture", buildtags.DetailMark}}
				case buildtagstest.Unreadable:
					want = []Hit{{KindTaggedBinary, disp + "/bin/fixture", buildtags.DetailUnreadable}}
				case buildtagstest.Untagged:
				default:
					want = []Hit{{KindTaggedBinary, disp + "/bin/fixture", variant}}
				}
				r := checkRelease(t, f).Report()
				if len(r.Hits) == 0 && len(want) == 0 {
					return
				}
				if !reflect.DeepEqual(r.Hits, want) {
					t.Errorf("hits\n got %v\nwant %v", r.Hits, want)
				}
				for _, h := range r.Hits {
					if !h.AIFinding() || h.Class() != ClassFinding {
						t.Errorf("%v is not a finding", h)
					}
				}
			})
		}
	})
	t.Run("ScriptsAndDataStayClean", func(t *testing.T) {
		f := newFixture(t)
		plantBin(f, releaseDir+"/bin/script", "#!binary\n")
		plantBin(f, releaseDir+"/bin/app", "app of 0008-cd34ef5\n")
		plantBin(f, releaseDir+"/bin/empty", "")
		if r := checkRelease(t, f).Report(); len(r.Hits) != 0 {
			t.Errorf("hits %v", r.Hits)
		}
	})
	t.Run("MarkInAScriptOrData", func(t *testing.T) {
		f := newFixture(t)
		plantBin(f, releaseDir+"/bin/script", "#!/bin/sh\n# "+buildtags.Mark()+"\n")
		plantBin(f, releaseDir+"/bin/data", "x "+buildtags.Mark())
		want := []Hit{
			{KindTaggedBinary, disp + "/bin/script", buildtags.DetailMark},
			{KindTaggedBinary, disp + "/bin/data", buildtags.DetailMark},
		}
		got := checkRelease(t, f).Report().Hits
		if len(got) != 2 || !(reflect.DeepEqual(got, want) || reflect.DeepEqual(got, []Hit{want[1], want[0]})) {
			t.Errorf("hits %v", got)
		}
	})
	t.Run("EveryEntryUnderBin", func(t *testing.T) {
		f := newFixture(t)
		plantVariant(f, releaseDir+"/bin/sub/deeper/tool", buildtagstest.Canary)
		want := []Hit{{KindTaggedBinary, disp + "/bin/sub/deeper/tool", buildtags.TagCanary}}
		if got := checkRelease(t, f).Report().Hits; !reflect.DeepEqual(got, want) {
			t.Errorf("hits %v", got)
		}
	})
	t.Run("OnlyBin", func(t *testing.T) {
		f := newFixture(t)
		plantVariant(f, releaseDir+"/share/tool", buildtagstest.Canary)
		f.file(releaseDir+"/share/list", "# "+buildtags.Mark()+"\n")
		if got := checkRelease(t, f).Report().Hits; len(got) != 0 {
			t.Errorf("hits %v", got)
		}
	})
	t.Run("LinksKeepTheirHit", func(t *testing.T) {
		f := newFixture(t)
		plantVariant(f, "elsewhere/tool", buildtagstest.Canary)
		f.link(releaseDir+"/bin/tool", f.abs("elsewhere/tool"))
		f.link(releaseDir+"/bin/inside", "tool")
		want := []Hit{
			{KindIncomplete, disp + "/bin/inside", "release-symlink"},
			{KindIncomplete, disp + "/bin/tool", "release-symlink"},
		}
		if got := checkRelease(t, f).Report().Hits; !reflect.DeepEqual(got, want) {
			t.Errorf("hits %v", got)
		}
	})
	t.Run("BudgetSpent", func(t *testing.T) {
		// A binary the byte budget cannot cover is never a pass: the report
		// holds the budget's hit, and not a clean result.
		f := newFixture(t)
		plantBin(f, releaseDir+"/bin/big", "#!/bin/sh\n"+string(make([]byte, 200000)))
		c := f.checker(testLists())
		c.t.b = newBudget(limits{entries: 1 << 40, bytes: 1000, time: time.Hour, memory: 1 << 40})
		within(t, func() {
			if err := c.CheckRelease(f.abs(releaseDir)); err != nil {
				t.Fatal(err)
			}
		})
		r := c.Report()
		want := []Hit{{KindIncomplete, PathBudget, budgetBytes}}
		if !reflect.DeepEqual(r.Hits, want) || r.Complete {
			t.Errorf("hits %v complete %v", r.Hits, r.Complete)
		}
		if c.t.b.bytes > 1000+buildtags.ChunkSize {
			t.Errorf("read %d bytes past a budget of 1000", c.t.b.bytes)
		}
	})
	t.Run("BytesAreCharged", func(t *testing.T) {
		f := newFixture(t)
		text := "#!/bin/sh\n" + string(make([]byte, 100000))
		plantBin(f, releaseDir+"/bin/big", text)
		c := f.checker(testLists())
		within(t, func() {
			if err := c.CheckRelease(f.abs(releaseDir)); err != nil {
				t.Fatal(err)
			}
		})
		if got := c.t.b.bytes; got < int64(len(text)) {
			t.Errorf("charged %d bytes for a file of %d", got, len(text))
		}
	})
	t.Run("UnreadableFile", func(t *testing.T) {
		skipIfRoot(t)
		f := newFixture(t)
		plantBin(f, releaseDir+"/bin/locked", "#!/bin/sh\n")
		if err := os.Chmod(f.abs(releaseDir+"/bin/locked"), 0); err != nil {
			t.Fatal(err)
		}
		want := []Hit{{KindUnreadable, disp + "/bin/locked", "permission denied"}}
		if got := checkRelease(t, f).Report().Hits; !reflect.DeepEqual(got, want) {
			t.Errorf("hits %v", got)
		}
	})
	t.Run("SwappedFileIsNotRead", func(t *testing.T) {
		f := newFixture(t)
		plantBin(f, releaseDir+"/bin/app", "#!/bin/sh\n")
		plantBin(f, releaseDir+"/stash", "#!/bin/sh\n"+buildtags.Mark())
		testHookBeforeOpen = func(p string) {
			if p == "bin/app" {
				if err := os.Rename(f.abs(releaseDir+"/stash"), f.abs(releaseDir+"/bin/app")); err != nil {
					t.Error(err)
				}
			}
		}
		defer func() { testHookBeforeOpen = nil }()
		want := []Hit{{KindUnreadable, disp + "/bin/app", "changed while opened"}}
		if got := checkRelease(t, f).Report().Hits; !reflect.DeepEqual(got, want) {
			t.Errorf("hits %v", got)
		}
	})
}
