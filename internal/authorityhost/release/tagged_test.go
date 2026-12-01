package release

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"ataniq/internal/buildtags"
	"ataniq/internal/buildtags/buildtagstest"
)

// copyExe writes the bytes of the file src to dst as an executable.
func copyExe(t *testing.T, src, dst string) {
	t.Helper()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, dst, string(data), 0o755)
}

// fixtureOptions are the options of a static release whose bin/fixture is the
// fixture variant.
func fixtureOptions(t *testing.T, variant string) Options {
	t.Helper()
	o := testOptions(t, staticSrc(t))
	bin := filepath.Join(t.TempDir(), "fixture")
	copyExe(t, buildtagstest.Fixtures(t)[variant], bin)
	o.Bins = append(o.Bins, bin)
	return o
}

// detailOf is the detail a variant is refused with, "" for none.
func detailOf(variant string) string {
	switch variant {
	case buildtagstest.MarkOnly:
		return buildtags.DetailMark
	case buildtagstest.Unreadable:
		return buildtags.DetailUnreadable
	case buildtagstest.Untagged:
		return ""
	}
	return variant
}

func TestTaggedBinary(t *testing.T) {
	t.Run("BuildRefuses", func(t *testing.T) {
		for _, variant := range buildtagstest.Variants() {
			t.Run(variant, func(t *testing.T) {
				o := fixtureOptions(t, variant)
				b, err := BuildRelease(o)
				want := detailOf(variant)
				if want == "" {
					if err != nil {
						t.Fatal(err)
					}
					if f := Check(filepath.Join(o.Out, b.ID), noRun); len(f) != 0 {
						t.Errorf("the built release does not pass: %s", lines(f))
					}
					return
				}
				var r *Refusal
				if !errors.As(err, &r) {
					t.Fatalf("got %v, want a refusal", err)
				}
				wantFinding := Finding{Code: CodeTaggedBinary, Name: "bin/fixture", Detail: want}
				if r.Usage || r.Finding != wantFinding {
					t.Errorf("refusal %+v (usage %v), want %+v", r.Finding, r.Usage, wantFinding)
				}
				if ents, err := os.ReadDir(o.Out); err != nil || len(ents) != 0 {
					t.Errorf("the output folder holds %d entries, %v", len(ents), err)
				}
				if line := r.Error(); !strings.HasPrefix(line, "FAIL: tagged-binary ") || !strings.HasSuffix(line, ": bin/fixture ("+want+")") {
					t.Errorf("line %q", line)
				}
			})
		}
	})
	t.Run("CheckRefuses", func(t *testing.T) {
		for _, variant := range buildtagstest.Variants() {
			t.Run(variant, func(t *testing.T) {
				o := fixtureOptions(t, buildtagstest.Untagged)
				dir := built(t, o)
				dst := filepath.Join(dir, "bin", "fixture")
				if err := os.Remove(dst); err != nil {
					t.Fatal(err)
				}
				copyExe(t, buildtagstest.Fixtures(t)[variant], dst)
				resum(t, dir)
				var want []Finding
				if d := detailOf(variant); d != "" {
					want = []Finding{{Code: CodeTaggedBinary, Name: "bin/fixture", Detail: d}}
				}
				if got := Check(dir, noRun); !reflect.DeepEqual(got, want) {
					t.Errorf("findings\n%swant %v", lines(got), want)
				}
			})
		}
	})
	t.Run("CheckStopsTheShippedCheck", func(t *testing.T) {
		// A tagged binary keeps the shipped no-AI check from running.
		record := filepath.Join(t.TempDir(), "record")
		o := testOptions(t, staticSrc(t))
		noai := filepath.Join(t.TempDir(), "ah-noaicheck")
		writeTestFile(t, noai, "#!/bin/sh\necho ran > "+record+"\nexit 0\n", 0o755)
		o.Bins = []string{noai, o.Bins[1]}
		dir := built(t, o)
		dst := filepath.Join(dir, "bin", "ah-switch")
		copyExe(t, buildtagstest.Fixtures(t)[buildtagstest.Canary], dst)
		resum(t, dir)
		privateTemp(t)
		want := []Finding{{Code: CodeTaggedBinary, Name: "bin/ah-switch", Detail: buildtags.TagCanary}}
		if got := Check(dir, CheckOptions{}); !reflect.DeepEqual(got, want) {
			t.Errorf("findings\n%s", lines(got))
		}
		if _, err := os.Stat(record); err == nil {
			t.Error("the no-AI check ran")
		}
	})
	t.Run("OnlyBin", func(t *testing.T) {
		// A file outside bin/ is not inspected: the mark in a list is no binary.
		src := staticSrc(t)
		writeTestFile(t, filepath.Join(src, "share/ai-names.list"), "# names\n# "+buildtags.Mark()+"\n", 0o644)
		o := testOptions(t, src)
		if f := Check(built(t, o), noRun); len(f) != 0 {
			t.Errorf("findings\n%s", lines(f))
		}
	})
	t.Run("ScriptWithTheMark", func(t *testing.T) {
		o := testOptions(t, staticSrc(t))
		bin := filepath.Join(t.TempDir(), "extra")
		writeTestFile(t, bin, "#!/bin/sh\n# "+buildtags.Mark()+"\n", 0o755)
		o.Bins = append(o.Bins, bin)
		_, err := BuildRelease(o)
		var r *Refusal
		if !errors.As(err, &r) || r.Finding != (Finding{Code: CodeTaggedBinary, Name: "bin/extra", Detail: buildtags.DetailMark}) {
			t.Errorf("got %v", err)
		}
	})
	t.Run("FirstBinIsNamed", func(t *testing.T) {
		o := testOptions(t, staticSrc(t))
		dir := t.TempDir()
		copyExe(t, buildtagstest.Fixtures(t)[buildtagstest.Owner], filepath.Join(dir, "b-second"))
		copyExe(t, buildtagstest.Fixtures(t)[buildtagstest.Canary], filepath.Join(dir, "a-first"))
		o.Bins = append(o.Bins, filepath.Join(dir, "b-second"), filepath.Join(dir, "a-first"))
		_, err := BuildRelease(o)
		var r *Refusal
		if !errors.As(err, &r) || r.Finding != (Finding{Code: CodeTaggedBinary, Name: "bin/b-second", Detail: buildtags.TagOwnerChannel}) {
			t.Errorf("got %v", err)
		}
	})
	t.Run("ReasonIsFixed", func(t *testing.T) {
		if got := reasons[CodeTaggedBinary]; got != "a binary was built with a test or development build tag, carries the dev build's mark, or is an executable whose Go build information cannot be read" {
			t.Errorf("reason %q", got)
		}
	})
}
