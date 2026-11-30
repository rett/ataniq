package switcher

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// lineIndex is the index of the first line of out that is want, or -1.
func lineIndex(out, want string) int {
	for i, l := range strings.Split(out, "\n") {
		if l == want {
			return i
		}
	}
	return -1
}

// TestStageComparison: a stage that passes its checks prints the
// comparison of its copy with the live release before the summary and its
// digests: MANIFEST, whose id, counter and commit lines name the two
// releases, is expected, and the changed program is unexpected and not
// shown. From an archive with --second-builder-digest of the archive's own
// SHA-256 the changed program is expected, and there is no unexpected
// change.
func TestStageComparison(t *testing.T) {
	e := active(t)
	in := e.incoming(rel3, "2026-11-01")
	archive, data := e.archiveOf(in)
	before := e.outside()
	if code := e.stage(rel3, in); code != ExitOK {
		t.Fatalf("stage from the folder: exit %d", code)
	}
	head := "stage: changes of " + rel3 + " against the live release " + rel2 + ": 1 expected, 1 unexpected"
	order := []string{
		head,
		"  expected    changed MANIFEST: only its id, counter and commit lines differ",
		"  unexpected  changed bin/app: a program: not shown",
		"stage: 1 unexpected changes: read each one before signing",
	}
	last := -1
	for _, want := range order {
		i := lineIndex(e.last, want)
		if i <= last {
			t.Errorf("the line %q is missing or out of order:\n%s", want, e.last)
		}
		last = i
	}
	if i := lineIndex(e.last, "stage: summary of "+rel3+", as copied into "+filepath.Join(e.stageParent(), e.stages()[0])); i <= last {
		t.Errorf("the summary does not follow the comparison:\n%s", e.last)
	}
	if lineIndex(e.last, "  changes:          1 expected, 1 unexpected against the live release "+rel2) <= last {
		t.Errorf("the summary does not count the changes:\n%s", e.last)
	}

	if code := e.stage(rel3, archive, func(c *Config) { c.SecondBuilderDigest = sha256Hex(data) }); code != ExitOK {
		t.Fatalf("stage from the archive with the second builder's digest: exit %d", code)
	}
	for _, want := range []string{
		"stage: the archive's sha256 is the second builder's, as --second-builder-digest gives it",
		"stage: changes of " + rel3 + " against the live release " + rel2 + ": 2 expected, 0 unexpected",
		"  expected    changed bin/app: the archive's sha256 is the second builder's",
		"stage: every change is explained by a matching second build",
		"  changes:          every change is explained by a matching second build (2 changes, none shown as a diff)",
		"  digest:           sha256 " + sha256Hex(data) + " of the archive, " + strconv.Itoa(len(data)) + " bytes, the second builder's, as --second-builder-digest gives it",
	} {
		if lineIndex(e.last, want) < 0 {
			t.Errorf("the output lacks %q:\n%s", want, e.last)
		}
	}
	if e.outside() != before {
		t.Errorf("stage changed something outside its stage folder")
	}
	if len(e.runner.calls) != 0 {
		t.Errorf("commands run: %v", e.runner.calls)
	}
}

// TestStageSecondBuilderNeedsArchive: --second-builder-digest with an
// incoming folder, or a --from that is missing, or a value that is not 64
// lowercase hex digits, is a usage error before anything is made.
func TestStageSecondBuilderNeedsArchive(t *testing.T) {
	e := active(t)
	in := e.incoming(rel3, "2026-11-01")
	archive, data := e.archiveOf(in)
	sum := sha256Hex(data)
	before := e.outside()
	for _, tc := range []struct{ from, digest string }{
		{in, sum},
		{filepath.Join(e.in, "missing.tar"), sum},
		{archive, strings.ToUpper(sum)},
		{archive, sum[:63]},
		{archive, sum + "0"},
		{archive, "sha256:" + sum[7:]},
		{archive, sum[:62] + "\x1b["},
	} {
		code := e.stage(rel3, tc.from, func(c *Config) { c.SecondBuilderDigest = tc.digest })
		if code != ExitUsage {
			t.Errorf("--from %s --second-builder-digest %q: exit %d\n%s", tc.from, tc.digest, code, e.last)
		}
	}
	if e.outside() != before || len(e.stages()) != 0 {
		t.Errorf("a usage error changed the root")
	}
	if _, err := os.Lstat(e.stageParent()); err == nil {
		t.Errorf("a usage error made the stage folder")
	}
}

// TestStageComparisonFails: a comparison that cannot be made whole (the
// live release no longer verifies) or shown whole (a line of it cannot be
// written) fails the stage with compare-failed before the summary: no
// digest is printed, no copy is kept, and nothing outside the stage
// folder changes.
func TestStageComparisonFails(t *testing.T) {
	t.Run("live release does not verify", func(t *testing.T) {
		e := active(t)
		in := e.incoming(rel3, "2026-11-01")
		live := filepath.Join(e.relDir(rel2), ReloadList)
		if err := os.Chmod(live, 0o644); err != nil {
			t.Fatal(err)
		}
		e.write(live, "changed after its sums\n", 0o644)
		before := e.outside()
		if code := e.stage(rel3, in); code != ExitFailed {
			t.Fatalf("exit %d", code)
		}
		if !strings.Contains(e.last, "stage: FAILED: "+CodeCompareFailed+": ") || !strings.Contains(e.last, CodeSumsMismatch) {
			t.Errorf("output:\n%s", e.last)
		}
		for _, never := range []string{"stage: summary of", "digest:", "result: staged"} {
			if strings.Contains(e.last, never) {
				t.Errorf("a failed comparison printed %q:\n%s", never, e.last)
			}
		}
		if got := e.stages(); len(got) != 0 {
			t.Errorf("stages %v", got)
		}
		if e.outside() != before {
			t.Errorf("stage changed something outside its stage folder")
		}
	})
	t.Run("comparison not shown", func(t *testing.T) {
		e := active(t)
		in := e.incoming(rel3, "2026-11-01")
		w := &failingWriter{fail: "  unexpected  changed bin/app"}
		code := e.switcher(func(c *Config) { c.AllowExec, c.From, c.Out = false, in, w }).Stage(rel3)
		if code != ExitFailed {
			t.Fatalf("exit %d\n%s", code, w.String())
		}
		if !strings.Contains(w.String(), "stage: FAILED: "+CodeCompareFailed+": ") || strings.Contains(w.String(), "digest:") {
			t.Errorf("output:\n%s", w.String())
		}
		if got := e.stages(); len(got) != 0 {
			t.Errorf("stages %v", got)
		}
	})
}

// TestStageComparisonCut: a diff that cannot be shown whole (here a shipped
// text file replaced by as many different lines, past the comparison's
// cells) fails the stage with compare-failed, naming the path and the
// bound, before the summary: no digest is printed and no copy is kept. The
// same release from its archive fails the same way without the second
// builder's digest, and with it stages: the file is expected, shown
// without a diff, and the summary says every change is explained.
func TestStageComparisonCut(t *testing.T) {
	e := active(t)
	var live, staged strings.Builder
	for i := 0; i < 1100; i++ {
		live.WriteString("a" + strconv.Itoa(i) + "\n")
		staged.WriteString("b" + strconv.Itoa(i) + "\n")
	}
	e.release("0004-ddddddd", "2026-11-01")
	e.write(filepath.Join(e.relDir("0004-ddddddd"), "share/ah-fetch"), live.String(), 0o644)
	e.sums(e.relDir("0004-ddddddd"))
	if code := e.switchTo("0004-ddddddd"); code != ExitOK {
		t.Fatalf("switch: exit %d\n%s", code, e.last)
	}
	in := e.incoming("0005-eeeeeee", "2026-11-01")
	e.write(filepath.Join(in, "share/ah-fetch"), staged.String(), 0o644)
	e.sums(in)
	before := e.outside()
	if code := e.stage("0005-eeeeeee", in); code != ExitFailed {
		t.Fatalf("exit %d", code)
	}
	want := "stage: FAILED: " + CodeCompareFailed + ": the comparison with the live release cannot be shown whole, so nothing may be signed: the diff of share/ah-fetch is not made: the lines that differ need more than " + strconv.Itoa(maxDiffCells) + " cells to compare"
	if !strings.Contains(e.last, want) {
		t.Errorf("the output lacks %q:\n%s", want, e.last)
	}
	for _, never := range []string{"stage: summary of", "digest:", "result: staged", "too large to show"} {
		if strings.Contains(e.last, never) {
			t.Errorf("a cut comparison printed %q:\n%s", never, e.last)
		}
	}
	if got := e.stages(); len(got) != 0 {
		t.Errorf("stages %v", got)
	}
	if e.outside() != before {
		t.Errorf("stage changed something outside its stage folder")
	}

	archive, data := e.archiveOf(in)
	if code := e.stage("0005-eeeeeee", archive); code != ExitFailed || !strings.Contains(e.last, "stage: FAILED: "+CodeCompareFailed+": ") {
		t.Fatalf("the archive without a second build: exit %d\n%s", code, e.last)
	}
	if code := e.stage("0005-eeeeeee", archive, func(c *Config) { c.SecondBuilderDigest = sha256Hex(data) }); code != ExitOK {
		t.Fatalf("the archive with the second builder's digest: exit %d\n%s", code, e.last)
	}
	for _, want := range []string{
		"  expected    changed share/ah-fetch: the archive's sha256 is the second builder's",
		"stage: every change is explained by a matching second build",
		"  changes:          every change is explained by a matching second build (",
	} {
		if !strings.Contains(e.last, want) {
			t.Errorf("the output lacks %q:\n%s", want, e.last)
		}
	}
	if strings.Contains(e.last, "--- live/share/ah-fetch") || strings.Contains(e.last, "a0\n") || strings.Contains(e.last, "unexpected  ") {
		t.Errorf("an explained change was shown as a diff or unexpected:\n%s", e.last)
	}
	if got := e.stages(); len(got) != 1 {
		t.Errorf("stages %v", got)
	}
}

// TestStageSecondBuilderDigestMismatch: a --second-builder-digest that is
// not the archive's SHA-256 fails the stage with builder-digest-mismatch,
// naming both, as soon as the archive is read: no comparison, no summary,
// no copy kept, and a changed program is never taken as expected.
func TestStageSecondBuilderDigestMismatch(t *testing.T) {
	e := active(t)
	in := e.incoming(rel3, "2026-11-01")
	archive, data := e.archiveOf(in)
	other := sha256Hex(append([]byte("another build "), data...))
	before := e.outside()
	if code := e.stage(rel3, archive, func(c *Config) { c.SecondBuilderDigest = other }); code != ExitFailed {
		t.Fatalf("exit %d", code)
	}
	want := "stage: FAILED: " + CodeBuilderDigestMismatch + ": the archive's sha256 " + sha256Hex(data) + " is not the second builder's " + other
	if !strings.Contains(e.last, want) {
		t.Errorf("the output lacks %q:\n%s", want, e.last)
	}
	for _, never := range []string{"stage: changes of", "expected    changed bin/app", "stage: summary of", "digest:", "result: staged"} {
		if strings.Contains(e.last, never) {
			t.Errorf("a stage with another builder's digest printed %q:\n%s", never, e.last)
		}
	}
	if got := e.stages(); len(got) != 0 {
		t.Errorf("stages %v", got)
	}
	if e.outside() != before {
		t.Errorf("stage changed something outside its stage folder")
	}
}

// TestStageCommandListNotText: a changed command list with carriage
// returns parses as a list (each line is trimmed), but cannot be shown as
// text: the stage fails with compare-failed naming it, before the summary,
// and keeps no copy. From its archive with the second builder's matching
// digest it stages, the change expected.
func TestStageCommandListNotText(t *testing.T) {
	e := active(t)
	in := e.incoming(rel3, "2026-11-01")
	e.write(filepath.Join(in, ReloadList), "reload-units\r\nreload-more\r\n", 0o644)
	e.sums(in)
	before := e.outside()
	if code := e.stage(rel3, in); code != ExitFailed {
		t.Fatalf("exit %d", code)
	}
	want := "stage: FAILED: " + CodeCompareFailed + ": the comparison with the live release cannot be shown whole, so nothing may be signed: the diff of " + ReloadList + " cannot be made: the file cannot be shown as text, its new copy holds the byte 0x0d on line 1"
	if !strings.Contains(e.last, want) {
		t.Errorf("the output lacks %q:\n%s", want, e.last)
	}
	for _, never := range []string{"stage: summary of", "digest:", "result: staged", "reload-more"} {
		if strings.Contains(e.last, never) {
			t.Errorf("a failed comparison printed %q:\n%s", never, e.last)
		}
	}
	if got := e.stages(); len(got) != 0 || e.outside() != before {
		t.Errorf("stages %v, or the root changed", got)
	}
	archive, data := e.archiveOf(in)
	if code := e.stage(rel3, archive, func(c *Config) { c.SecondBuilderDigest = sha256Hex(data) }); code != ExitOK {
		t.Fatalf("with the second builder's digest: exit %d\n%s", code, e.last)
	}
	if !strings.Contains(e.last, "  expected    changed "+ReloadList+": the archive's sha256 is the second builder's") {
		t.Errorf("output:\n%s", e.last)
	}
}
