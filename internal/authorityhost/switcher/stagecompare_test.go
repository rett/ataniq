package switcher

import (
	"bytes"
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

// sameApp makes the program of the incoming release in the live release
// live's own bytes, so that the two differ only by the fixed rules.
func (e *env) sameApp(in, live string) {
	e.t.Helper()
	e.write(filepath.Join(in, "bin/app"), "app of "+live+"\n", 0o755)
	e.sums(in)
}

// TestStageComparison: a stage prints the comparison of its copy with the
// live release, each change with its class, and never the content of a
// file. A changed program is unexpected: the stage from the folder fails
// with compare-failed naming it, after the list, before the summary, and
// keeps no copy. The same release from its archive with
// --second-builder-digest of the archive's own SHA-256 stages: every change
// is expected. With the live program's bytes the folder stages without a
// second build: MANIFEST is expected by the fixed rules.
func TestStageComparison(t *testing.T) {
	e := active(t)
	in := e.incoming(rel3, "2026-11-01")
	archive, data := e.archiveOf(in)
	before := e.outside()
	if code := e.stage(rel3, in); code != ExitFailed {
		t.Fatalf("stage from the folder: exit %d", code)
	}
	order := []string{
		"stage: changes of " + rel3 + " against the live release " + rel2 + ": 1 expected, 1 unexpected",
		"  expected    changed MANIFEST: only its id, counter and commit lines differ",
		"  unexpected  changed bin/app",
		"stage: changed bin/app is not explained by the fixed rules: it needs a matching second build",
		"stage: FAILED: " + CodeCompareFailed + ": changed bin/app is not one of the fixed changes (the id, counter and commit lines of MANIFEST, a plain service unit etc/systemd/system/NAME.service that differs only by the release id), so nothing may be signed without a matching second build: stage the release archive with --second-builder-digest HEX, the SHA-256 an independent rebuild of the tag printed for it",
		"result: not staged; nothing is kept, and nothing was run, signed or switched",
	}
	last := -1
	for _, want := range order {
		i := lineIndex(e.last, want)
		if i <= last {
			t.Errorf("the line %q is missing or out of order:\n%s", want, e.last)
		}
		last = i
	}
	for _, never := range []string{"stage: summary of", "digest:", "result: staged", "app of"} {
		if strings.Contains(e.last, never) {
			t.Errorf("a failed comparison printed %q:\n%s", never, e.last)
		}
	}
	if got := e.stages(); len(got) != 0 {
		t.Errorf("stages %v", got)
	}

	if code := e.stage(rel3, archive, func(c *Config) { c.SecondBuilderDigest = sha256Hex(data) }); code != ExitOK {
		t.Fatalf("stage from the archive with the second builder's digest: exit %d", code)
	}
	for _, want := range []string{
		"stage: the archive's sha256 is the second builder's, as --second-builder-digest gives it",
		"stage: changes of " + rel3 + " against the live release " + rel2 + ": 2 expected, 0 unexpected",
		"  expected    changed bin/app: the archive's sha256 is the second builder's",
		"stage: every change is explained by a matching second build",
		"  changes:          every change is explained by a matching second build (2 changes)",
		"  digest:           sha256 " + sha256Hex(data) + " of the archive, " + strconv.Itoa(len(data)) + " bytes, the second builder's, as --second-builder-digest gives it",
	} {
		if lineIndex(e.last, want) < 0 {
			t.Errorf("the output lacks %q:\n%s", want, e.last)
		}
	}

	e.sameApp(in, rel2)
	if code := e.stage(rel3, in); code != ExitOK {
		t.Fatalf("stage of the fixed changes alone: exit %d\n%s", code, e.last)
	}
	order = []string{
		"stage: changes of " + rel3 + " against the live release " + rel2 + ": 1 expected, 0 unexpected",
		"  expected    changed MANIFEST: only its id, counter and commit lines differ",
		"stage: every change is explained by the fixed rules",
		"  changes:          every change is explained by the fixed rules (1 changes against the live release " + rel2 + ")",
	}
	last = -1
	for _, want := range order {
		i := lineIndex(e.last, want)
		if i <= last {
			t.Errorf("the line %q is missing or out of order:\n%s", want, e.last)
		}
		last = i
	}
	if !strings.Contains(e.last, "\nresult: staged in "+e.stageParent()+"/"+rel3+".") {
		t.Errorf("not staged:\n%s", e.last)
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

// swapWriter keeps what is written, and calls swap once, before the first
// line that begins with before.
type swapWriter struct {
	bytes.Buffer
	before string
	swap   func()
}

func (w *swapWriter) Write(p []byte) (int, error) {
	if w.swap != nil && strings.HasPrefix(string(p), w.before) {
		w.swap()
		w.swap = nil
	}
	return w.Buffer.Write(p)
}

// TestStageSecondBuilderFolderSwappedIn: a --from that was an archive when
// the stage began and is a folder when it is opened fails a stage that was
// given a second builder's digest, with file-changed: the digest cannot be
// compared, so the folder is never staged in the archive's place. The folder
// holds a release the stage would take without a digest (sameApp).
func TestStageSecondBuilderFolderSwappedIn(t *testing.T) {
	e := active(t)
	in := e.incoming(rel3, "2026-11-01")
	e.sameApp(in, rel2)
	archive, data := e.archiveOf(in)
	before := e.outside()
	w := &swapWriter{before: "ah-switch: stage", swap: func() {
		if err := os.Remove(archive); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(in, archive); err != nil {
			t.Fatal(err)
		}
	}}
	code := e.stage(rel3, archive, func(c *Config) { c.SecondBuilderDigest, c.Out = sha256Hex(data), w })
	out := w.String()
	if w.swap != nil {
		t.Fatalf("the archive was not swapped:\n%s", out)
	}
	if code != ExitFailed {
		t.Errorf("exit %d\n%s", code, out)
	}
	if !strings.Contains(out, "stage: FAILED: "+CodeFileChanged+": --from "+archive+" is no longer the regular file") {
		t.Errorf("output:\n%s", out)
	}
	if got := e.stages(); len(got) != 0 {
		t.Errorf("stages %v", got)
	}
	if e.outside() != before {
		t.Errorf("stage changed something outside its stage folder")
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
		// The release differs only by the fixed rules, so the stage would
		// pass if it ignored the line it could not write: its failure is
		// the write's.
		e := active(t)
		in := e.incoming(rel3, "2026-11-01")
		e.sameApp(in, rel2)
		w := &failingWriter{fail: "  expected    changed MANIFEST"}
		code := e.switcher(func(c *Config) { c.AllowExec, c.From, c.Out = false, in, w }).Stage(rel3)
		if code != ExitFailed {
			t.Fatalf("exit %d\n%s", code, w.String())
		}
		want := "stage: FAILED: " + CodeCompareFailed + ": the comparison with the live release is incomplete, so nothing may be signed: " + CodeIOError + ": a line of the comparison could not be written: \"the terminal is gone\""
		if lineIndex(w.String(), want) < 0 || strings.Contains(w.String(), "digest:") || strings.Contains(w.String(), "not one of the fixed changes") {
			t.Errorf("the output lacks %q:\n%s", want, w.String())
		}
		if got := e.stages(); len(got) != 0 {
			t.Errorf("stages %v", got)
		}
	})
}

// TestStageUnexpectedChange: an added, changed or removed file in bin/,
// share/, etc/, etc/systemd/ (a unit that differs beyond the release id;
// the manager's configuration or a drop-in, even when it differs only by
// the release id) or another top folder, which no fixed rule explains, fails a stage
// from the release archive without a second builder's digest with
// compare-failed naming it, after the list and before the summary: no
// digest is printed and no copy is kept. With the archive's own digest the
// same archive stages, every change expected.
func TestStageUnexpectedChange(t *testing.T) {
	// content is the text of path in the release id, old in the live
	// release: the manager's configuration and the drop-in differ only by
	// the release id.
	const dropIn = "etc/systemd/system/roll+pin@.target.d/10-release.conf"
	content := func(path, id string, old bool) string {
		switch {
		case path == "etc/systemd/system.conf.d/50-release.conf":
			return "[Manager]\nDefaultEnvironment=PINNED=bytes-xyz-" + id + "\n"
		case path == dropIn:
			return "[Unit]\nDescription=bytes-xyz-" + id + "\n"
		case old:
			return "old-bytes-xyz\n"
		}
		return "new-bytes-xyz\n"
	}
	for _, path := range []string{"bin/tool", "share/notes.txt", "etc/app.conf", "etc/systemd/system/extra.service", "etc/systemd/system.conf.d/50-release.conf", dropIn, "lib/hook.sh"} {
		for _, kind := range []string{changeAdded, changeChanged, changeRemoved} {
			t.Run(kind+" "+path, func(t *testing.T) {
				perm := os.FileMode(0o644)
				if strings.HasPrefix(path, "bin/") {
					perm = 0o755
				}
				e := newEnv(t)
				live := e.release(rel1, "2026-11-01")
				if kind != changeAdded {
					e.write(filepath.Join(live, path), content(path, rel1, true), perm)
					e.sums(live)
				}
				if code := e.switchTo(rel1); code != ExitOK {
					t.Fatalf("switch: exit %d\n%s", code, e.last)
				}
				in := e.incoming(rel2, "2026-11-01")
				if kind != changeRemoved {
					e.write(filepath.Join(in, path), content(path, rel2, false), perm)
				}
				e.sameApp(in, rel1)
				archive, data := e.archiveOf(in)
				before := e.outside()
				if code := e.stage(rel2, archive); code != ExitFailed {
					t.Fatalf("exit %d\n%s", code, e.last)
				}
				if !strings.Contains(e.last, "\n  unexpected  "+kind+" "+path) {
					t.Errorf("the change is not listed as unexpected:\n%s", e.last)
				}
				what := kind + " " + path
				if kind != changeChanged {
					// A folder that comes and goes with it comes first.
					switch path {
					case "lib/hook.sh":
						what = kind + " folder lib"
					case "etc/systemd/system/extra.service", dropIn:
						what = kind + " folder etc/systemd/system"
					case "etc/systemd/system.conf.d/50-release.conf":
						what = kind + " folder etc/systemd/system.conf.d"
					}
				}
				if !strings.Contains(e.last, "stage: FAILED: "+CodeCompareFailed+": "+what+" is not one of the fixed changes") || !strings.Contains(e.last, "without a matching second build") {
					t.Errorf("output:\n%s", e.last)
				}
				for _, never := range []string{"stage: summary of", "digest:", "result: staged", "bytes-xyz"} {
					if strings.Contains(e.last, never) {
						t.Errorf("a failed comparison printed %q:\n%s", never, e.last)
					}
				}
				if got := e.stages(); len(got) != 0 || e.outside() != before {
					t.Errorf("stages %v, or the root changed", got)
				}

				if code := e.stage(rel2, archive, func(c *Config) { c.SecondBuilderDigest = sha256Hex(data) }); code != ExitOK {
					t.Fatalf("with the second builder's digest: exit %d\n%s", code, e.last)
				}
				if !strings.Contains(e.last, "\n  expected    "+kind+" "+path+": ") || lineIndex(e.last, "stage: every change is explained by a matching second build") < 0 {
					t.Errorf("output:\n%s", e.last)
				}
			})
		}
	}
}

// TestStageSumsNotCanonical: a release whose changes are fixed ones alone,
// but whose SHA256SUMS is not byte for byte the canonical form of its lines
// (an extra blank line, a line out of order, ...), fails a stage from the
// folder and from the archive with no second builder's digest with
// compare-failed naming SHA256SUMS, before the summary, and keeps no copy;
// from its archive with the archive's own digest it stages.
func TestStageSumsNotCanonical(t *testing.T) {
	for name, mod := range sumsVariants {
		t.Run(name, func(t *testing.T) {
			e := active(t)
			in := e.incoming(rel3, "2026-11-01")
			e.sameApp(in, rel2)
			p := filepath.Join(in, SumsFile)
			data, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			e.write(p, mod(string(data)), 0o644)
			archive, adata := e.archiveOf(in)
			before := e.outside()
			want := "stage: FAILED: " + CodeCompareFailed + ": " + SumsFile + " is not byte for byte the form the release builder writes"
			for _, from := range []string{in, archive} {
				if code := e.stage(rel3, from); code != ExitFailed {
					t.Fatalf("--from %s: exit %d\n%s", from, code, e.last)
				}
				if !strings.Contains(e.last, want) || !strings.Contains(e.last, "without a matching second build") {
					t.Errorf("--from %s: the output lacks %q:\n%s", from, want, e.last)
				}
				for _, never := range []string{"stage: summary of", "digest:", "result: staged"} {
					if strings.Contains(e.last, never) {
						t.Errorf("--from %s: a failed stage printed %q:\n%s", from, never, e.last)
					}
				}
			}
			if got := e.stages(); len(got) != 0 || e.outside() != before {
				t.Errorf("stages %v, or the root changed", got)
			}
			if code := e.stage(rel3, archive, func(c *Config) { c.SecondBuilderDigest = sha256Hex(adata) }); code != ExitOK {
				t.Fatalf("with the second builder's digest: exit %d\n%s", code, e.last)
			}
			if lineIndex(e.last, "stage: every change is explained by a matching second build") < 0 {
				t.Errorf("output:\n%s", e.last)
			}
		})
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
// returns parses as a list (each line is trimmed), and is an unexpected
// change like any other: the stage fails with compare-failed naming it,
// before the summary, shows none of its bytes and keeps no copy. From its
// archive with the second builder's matching digest it stages, the change
// expected.
func TestStageCommandListNotText(t *testing.T) {
	e := active(t)
	in := e.incoming(rel3, "2026-11-01")
	e.write(filepath.Join(in, ReloadList), "reload-units\r\nreload-more\r\n", 0o644)
	e.sameApp(in, rel2)
	before := e.outside()
	if code := e.stage(rel3, in); code != ExitFailed {
		t.Fatalf("exit %d", code)
	}
	want := "stage: FAILED: " + CodeCompareFailed + ": changed " + ReloadList + " is not one of the fixed changes"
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
