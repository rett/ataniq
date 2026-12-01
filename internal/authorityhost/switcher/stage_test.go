package switcher

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
)

// stage runs ah-switch stage id --from in and returns its exit code; its
// output is in last.
func (e *env) stage(id, in string, mod ...func(*Config)) int {
	e.t.Helper()
	mods := append([]func(*Config){func(c *Config) { c.AllowExec, c.From = false, in }}, mod...)
	code := e.switcher(mods...).Stage(id)
	e.t.Logf("stage %s: exit %d\n%s", id, code, e.out.String())
	e.last = e.out.String()
	e.out.Reset()
	return code
}

func (e *env) stageParent() string { return filepath.Join(e.root, StateDir, StageDir) }

// stages lists the folders of the stage folder.
func (e *env) stages() []string {
	e.t.Helper()
	ents, err := os.ReadDir(e.stageParent())
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		e.t.Fatal(err)
	}
	var names []string
	for _, ent := range ents {
		names = append(names, ent.Name())
	}
	return names
}

// outside is a digest of everything below the root but the stage folder:
// releases/, the links, the state folder and its files (deploy.json,
// highest-counter, counters.log, the journal, the import records), the
// policy.
func (e *env) outside() string {
	e.t.Helper()
	parent := e.stageParent()
	saved, err := os.MkdirTemp(filepath.Dir(e.root), "stage-aside-")
	if err != nil {
		e.t.Fatal(err)
	}
	aside := filepath.Join(saved, "stage")
	moved := os.Rename(parent, aside) == nil
	defer func() {
		if moved {
			if err := os.Rename(aside, parent); err != nil {
				e.t.Fatal(err)
			}
		}
		os.Remove(saved)
	}()
	return digest(e.t, e.root)
}

func sha256Hex(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

var stageName = regexp.MustCompile(`^` + regexp.QuoteMeta(rel3) + `\.[0-9a-f]{16}$`)

// TestStage: stage copies the incoming folder into a new folder of the
// stage folder as new, read-only inodes, checks the copy, prints the
// summary and the SHA-256 of SHA256SUMS, and writes nothing else: no state
// file, journal or import record, nothing in releases/, and no program run.
func TestStage(t *testing.T) {
	e := active(t)
	in := e.incoming(rel3, "2026-11-01")
	e.sameApp(in, rel2)
	// Modes the copy must not carry over.
	os.Chmod(filepath.Join(in, "bin/app"), 0o4710)
	os.Chmod(filepath.Join(in, "etc"), 0o777)
	inBefore := digest(t, in)
	before := e.outside()
	if code := e.stage(rel3, in); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	if e.outside() != before {
		t.Errorf("stage changed something outside its stage folder")
	}
	if digest(t, in) != inBefore {
		t.Errorf("stage changed its input")
	}
	if len(e.runner.calls) != 0 {
		t.Errorf("commands run: %v", e.runner.calls)
	}
	for _, name := range []string{JournalFile, filepath.Join(ImportedDir, rel3)} {
		if _, err := os.Lstat(filepath.Join(e.root, StateDir, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := os.Lstat(e.relDir(rel3)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("releases/%s: %v", rel3, err)
	}
	if got := mode(t, e.stageParent()); got != 0o700 {
		t.Errorf("stage folder mode %v", got)
	}
	names := e.stages()
	if len(names) != 1 || !stageName.MatchString(names[0]) {
		t.Fatalf("stages %v", names)
	}
	dir := filepath.Join(e.stageParent(), names[0])
	for path, want := range map[string]fs.FileMode{
		".":              0o555,
		"etc":            0o555,
		"bin/app":        0o555,
		ManifestFile:     0o444,
		SumsFile:         0o444,
		NoAICheckProgram: 0o555,
	} {
		if got := mode(t, filepath.Join(dir, path)); got != want {
			t.Errorf("%s: mode %v, want %v", path, got, want)
		}
	}
	a, _ := os.Stat(filepath.Join(in, "bin/app"))
	b, _ := os.Stat(filepath.Join(dir, "bin/app"))
	if os.SameFile(a, b) {
		t.Errorf("bin/app is the incoming inode")
	}
	sums, err := os.ReadFile(filepath.Join(dir, SumsFile))
	if err != nil {
		t.Fatal(err)
	}
	inSums, _ := os.ReadFile(filepath.Join(in, SumsFile))
	if !bytes.Equal(sums, inSums) {
		t.Errorf("the copy's %s is not the input's", SumsFile)
	}
	for _, want := range []string{
		"ah-switch: stage " + rel3 + " from ",
		"stage: counter 3 is above the highest ever attempted, 2",
		"stage: 9 files match SHA256SUMS",
		"stage: summary of " + rel3 + ", as copied into " + dir + "\n",
		"  id:               " + rel3 + "\n",
		"  counter:          3, above the highest ever attempted, 2\n",
		"  commit:           ccccccc0123456789\n",
		"  built on:         dev\n",
		"  go version:       fixture-go\n",
		"  package snapshot: 2026-11-01\n",
		"  components:       decision services\n",
		"  files:            9, each listed in SHA256SUMS",
		"  services:         app.service\n",
		"  commands:         2 validators, 1 reloads, 1 health checks, 1 stops\n",
		"  digest:           sha256 " + sha256Hex(sums) + " of SHA256SUMS",
		"result: staged in " + dir + "; nothing was run, signed or switched",
	} {
		if !strings.Contains(e.last, want) {
			t.Errorf("the output lacks %q", want)
		}
	}
	if strings.Contains(e.last, "step ") {
		t.Errorf("a stage prints steps of a switch:\n%s", e.last)
	}
	if n := strings.Count(e.last, "\n"); n > 24 {
		t.Errorf("the output is %d lines, more than one screen", n)
	}

	// The staged copy is what a later switch imports and verifies.
	if code := e.switchTo(rel3, from(dir)); code != ExitOK {
		t.Fatalf("switch from the stage: exit %d", code)
	}
	if e.link("current") != "releases/"+rel3 {
		t.Errorf("current -> %q", e.link("current"))
	}
	// A second stage is a new folder, and the first is not touched.
	in4 := e.incoming("0004-ddddddd", "2026-11-01")
	e.sameApp(in4, rel2)
	if code := e.stage("0004-ddddddd", in4); code != ExitOK {
		t.Fatalf("second stage: exit %d", code)
	}
	if got := e.stages(); len(got) != 2 || got[0] != names[0] {
		t.Errorf("stages %v", got)
	}
}

// TestStageRefusals: what the incoming folder may not hold, what the typed
// id and the counter must be, and where the input may not lie. Each stops
// with ExitFailed before a summary, keeps no copy, changes nothing outside
// the stage folder and runs nothing; no raw control byte reaches the output.
func TestStageRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, id, code string
		// setup changes the env or the input in; it returns the folder
		// to stage from (in when "").
		setup func(e *env, in string) string
	}{
		{"symbolic link", rel3, CodeBadEntry, func(e *env, in string) string {
			os.Symlink("/etc/hostname", filepath.Join(in, "etc/link"))
			return ""
		}},
		{"link named with control bytes", rel3, CodeBadEntry, func(e *env, in string) string {
			os.Symlink("x", filepath.Join(in, "etc/a\x1b[2Jb"))
			return ""
		}},
		{"fifo", rel3, CodeBadEntry, func(e *env, in string) string {
			if err := syscall.Mkfifo(filepath.Join(in, "etc/fifo"), 0o644); err != nil {
				e.t.Skip(err)
			}
			return ""
		}},
		{"hard link", rel3, CodeBadEntry, func(e *env, in string) string {
			if err := os.Link(filepath.Join(in, "bin/app"), filepath.Join(in, "bin/app2")); err != nil {
				e.t.Skip(err)
			}
			e.sums(in)
			return ""
		}},
		{"extra file", rel3, CodeFileNotListed, func(e *env, in string) string {
			e.write(filepath.Join(in, "etc/extra"), "x\n", 0o644)
			return ""
		}},
		{"missing file", rel3, CodeFileMissing, func(e *env, in string) string {
			os.Remove(filepath.Join(in, "bin/app"))
			return ""
		}},
		{"bad sum", rel3, CodeSumsMismatch, func(e *env, in string) string {
			os.WriteFile(filepath.Join(in, "bin/app"), []byte("changed\n"), 0o755)
			return ""
		}},
		{"signature from the AI host", rel3, CodeSignatureBrought, func(e *env, in string) string {
			e.write(filepath.Join(in, SignatureFile), "SIGNATURE\n", 0o644)
			return ""
		}},
		{"escape in MANIFEST", rel3, CodeNotPrintable, func(e *env, in string) string {
			m, _ := os.ReadFile(filepath.Join(in, ManifestFile))
			e.write(filepath.Join(in, ManifestFile), strings.Replace(string(m), "fixture-go", "fixture-go\x1b[2J\x1b[Hnothing changed", 1), 0o644)
			e.sums(in)
			return ""
		}},
		{"carriage return in MANIFEST", rel3, CodeNotPrintable, func(e *env, in string) string {
			m, _ := os.ReadFile(filepath.Join(in, ManifestFile))
			e.write(filepath.Join(in, ManifestFile), strings.Replace(string(m), "\n", "\r\n", 1), 0o644)
			e.sums(in)
			return ""
		}},
		{"a byte above ASCII in MANIFEST", rel3, CodeNotPrintable, func(e *env, in string) string {
			m, _ := os.ReadFile(filepath.Join(in, ManifestFile))
			e.write(filepath.Join(in, ManifestFile), strings.Replace(string(m), "built_on: dev", "built_on: d\x9bev", 1), 0o644)
			e.sums(in)
			return ""
		}},
		{"escape in SHA256SUMS", rel3, CodeNotPrintable, func(e *env, in string) string {
			e.write(filepath.Join(in, "etc/a\x1b[2Jb"), "x\n", 0o644)
			e.sums(in)
			return ""
		}},
		{"unit environment not checked whole", rel3, CodeUnitEnv, func(e *env, in string) string {
			e.write(filepath.Join(in, "etc/systemd/app.service"), unresolvedEnvUnit, 0o644)
			e.sums(in)
			return ""
		}},
		{"typed id not the MANIFEST's", rel3, CodeManifestMismatch, func(e *env, in string) string {
			return e.releaseIn(filepath.Join(e.in, "other"), "0003-ddddddd", "2026-11-01")
		}},
		{"MANIFEST counter not the id's", rel3, CodeManifestMismatch, func(e *env, in string) string {
			m, _ := os.ReadFile(filepath.Join(in, ManifestFile))
			e.write(filepath.Join(in, ManifestFile), strings.Replace(string(m), "counter: 3", "counter: 4", 1), 0o644)
			e.sums(in)
			return ""
		}},
		{"counter not above the highest", "0002-fffffff", CodeCounterNotAbove, func(e *env, in string) string {
			return e.incoming("0002-fffffff", "2026-11-01")
		}},
		{"counter not above a release folder", rel3, CodeCounterNotAbove, func(e *env, in string) string {
			e.release("0005-eeeeeee", "2026-11-01")
			return ""
		}},
		{"counter jump", "0011-abcdef0", CodeCounterJump, func(e *env, in string) string {
			return e.incoming("0011-abcdef0", "2026-11-01")
		}},
		{"highest-counter missing with a current", rel3, CodeCounterMissing, func(e *env, in string) string {
			os.Remove(filepath.Join(e.root, StateDir, HighestFile))
			return ""
		}},
		{"highest-counter unreadable", rel3, CodeCounterInvalid, func(e *env, in string) string {
			e.write(filepath.Join(e.root, StateDir, HighestFile), "seven\n", 0o644)
			return ""
		}},
		{"already a release", rel3, CodeReleaseExists, func(e *env, in string) string {
			e.release(rel3, "2026-11-01")
			return ""
		}},
		{"input a link", rel3, CodeReleaseNotFolder, func(e *env, in string) string {
			os.Rename(in, in+".real")
			os.Symlink(in+".real", in)
			return ""
		}},
		{"input is releases/", rel3, CodeIncomingOverlaps, func(e *env, in string) string {
			return filepath.Join(e.root, BaseDir, "releases")
		}},
		{"input in releases/", rel3, CodeIncomingOverlaps, func(e *env, in string) string {
			return e.relDir(rel2)
		}},
		{"input holds the stage folder", rel3, CodeIncomingOverlaps, func(e *env, in string) string {
			return filepath.Join(e.root, StateDir)
		}},
		{"input in the stage folder", rel3, CodeIncomingOverlaps, func(e *env, in string) string {
			if err := os.Mkdir(e.stageParent(), 0o700); err != nil {
				e.t.Fatal(err)
			}
			return e.releaseIn(filepath.Join(e.stageParent(), "planted"), rel3, "2026-11-01")
		}},
		{"stage folder open to others", rel3, CodeUntrusted, func(e *env, in string) string {
			if err := os.Mkdir(e.stageParent(), 0o700); err != nil {
				e.t.Fatal(err)
			}
			os.Chmod(e.stageParent(), 0o777)
			return ""
		}},
		{"stage folder a link", rel3, CodeUntrusted, func(e *env, in string) string {
			os.Symlink(e.t.TempDir(), e.stageParent())
			return ""
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := active(t)
			in := e.incoming(rel3, "2026-11-01")
			if dir := tc.setup(e, in); dir != "" {
				in = dir
			}
			planted := e.stages()
			before := e.outside()
			if code := e.stage(tc.id, in); code != ExitFailed {
				t.Fatalf("exit %d", code)
			}
			if !strings.Contains(e.last, "stage: FAILED: "+tc.code+":") {
				t.Errorf("the output does not fail with %s:\n%s", tc.code, e.last)
			}
			if strings.Contains(e.last, "summary") || !strings.Contains(e.last, "result: not staged; nothing is kept") {
				t.Errorf("output:\n%s", e.last)
			}
			if strings.ContainsAny(e.last, "\x1b\r\x07") || strings.IndexByte(e.last, 0x9b) >= 0 {
				t.Errorf("a raw control byte reached the output: %q", e.last)
			}
			if got := e.stages(); strings.Join(got, " ") != strings.Join(planted, " ") {
				t.Errorf("stages %v, before %v", got, planted)
			}
			if e.outside() != before {
				t.Errorf("a refused stage changed something outside its stage folder")
			}
			if len(e.runner.calls) != 0 {
				t.Errorf("commands run: %v", e.runner.calls)
			}
		})
	}
}

// unresolvedEnvUnit is a unit whose environment file the switch cannot
// resolve (the %h specifier), so the variable its command takes is not
// checked: one note of the unit environment check and no problem.
const unresolvedEnvUnit = "[Service]\nEnvironmentFile=%h/app.env\nExecStart=/bin/app $A\n"

// TestStageUnitEnvNotCheckedWhole: a unit environment check that could not
// be finished (a note, no problem) fails the stage with unit-env-missing,
// naming the file it could not resolve, with no summary and no copy kept;
// a switch to the same release prints the note and goes on, as before.
func TestStageUnitEnvNotCheckedWhole(t *testing.T) {
	e := active(t)
	in := e.incoming(rel3, "2026-11-01")
	e.write(filepath.Join(in, "etc/systemd/app.service"), unresolvedEnvUnit, 0o644)
	e.sums(in)
	before := e.outside()
	if code := e.stage(rel3, in); code != ExitFailed {
		t.Fatalf("exit %d", code)
	}
	for _, want := range []string{
		"stage: FAILED: " + CodeUnitEnv + ": the unit environment could not be checked whole: ",
		"unit app.service: EnvironmentFile= %h/app.env uses a specifier the switch does not resolve",
		"result: not staged; nothing is kept",
	} {
		if !strings.Contains(e.last, want) {
			t.Errorf("the output lacks %q:\n%s", want, e.last)
		}
	}
	for _, never := range []string{"stage: summary of", "digest:", "result: staged"} {
		if strings.Contains(e.last, never) {
			t.Errorf("an incomplete unit environment check printed %q:\n%s", never, e.last)
		}
	}
	if got := e.stages(); len(got) != 0 {
		t.Errorf("stages %v", got)
	}
	if e.outside() != before {
		t.Errorf("stage changed something outside its stage folder")
	}

	// The switch's own behaviour is unchanged: the note, and on.
	if code := e.switchTo(rel3, func(c *Config) { c.From = in }); code != ExitOK {
		t.Fatalf("switch: exit %d\n%s", code, e.last)
	}
	if !strings.Contains(e.last, "unit environment: unit app.service: EnvironmentFile= %h/app.env uses a specifier") {
		t.Errorf("the switch did not print the note:\n%s", e.last)
	}
}

// TestStageCounterJump: a stage more than MaxCounterStep above the highest
// passes only when --counter-jump names its counter; one that names
// another counter is a usage error, with nothing made.
func TestStageCounterJump(t *testing.T) {
	const jump = "0011-abcdef0"
	e := active(t)
	in := e.incoming(jump, "2026-11-01")
	e.sameApp(in, rel2)
	if code := e.stage(jump, in); code != ExitFailed || !strings.Contains(e.last, "run again with --counter-jump 11") {
		t.Fatalf("exit %d\n%s", code, e.last)
	}
	if code := e.stage(jump, in, func(c *Config) { c.CounterJump = 12 }); code != ExitUsage || !strings.Contains(e.last, "--counter-jump 12 does not name the counter 11") {
		t.Fatalf("--counter-jump 12: exit %d\n%s", code, e.last)
	}
	if got := e.stages(); len(got) != 0 {
		t.Errorf("stages %v", got)
	}
	if code := e.stage(jump, in, func(c *Config) { c.CounterJump = 11 }); code != ExitOK {
		t.Fatalf("--counter-jump 11: exit %d", code)
	}
	if !strings.Contains(e.last, "  counter:          11, above the highest ever attempted, 2; a jump of more than 8, named by --counter-jump 11\n") {
		t.Errorf("output:\n%s", e.last)
	}
}

// TestStageFirstRelease: on a host that never switched (the state folder
// is there, as the bootstrap makes it, but no highest-counter and no
// current) there is no live release to show a change against, so a first
// release is staged only from an archive with the second builder's
// matching digest: without one the stage fails with
// first-release-needs-builder before it copies anything, from a folder or
// an archive. With one, the highest counter is 0: a first release of a
// small counter is staged, every path explained by the matching build, and
// a jump is refused. Without the state folder a stage is refused, and the
// state folder is not made.
func TestStageFirstRelease(t *testing.T) {
	e := newEnv(t)
	in := e.incoming("0005-eeeeeee", "2026-11-01")
	archive, data := e.archiveOf(in)
	if code := e.stage("0005-eeeeeee", in); code != ExitFailed || !strings.Contains(e.last, "stage: FAILED: "+CodeStateInvalid+": the state folder") {
		t.Fatalf("no state folder: exit %d\n%s", code, e.last)
	}
	if _, err := os.Lstat(filepath.Join(e.root, StateDir)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the state folder was made: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(e.root, StateDir), 0o755); err != nil {
		t.Fatal(err)
	}
	before := e.outside()
	for _, from := range []string{in, archive} {
		code := e.stage("0005-eeeeeee", from)
		want := "stage: FAILED: " + CodeFirstReleaseNeedsBuilder + ": there is no live release (no current) to compare 0005-eeeeeee with, so no change of it is explained by the fixed rules: a first release is only checked by a matching second build; give --second-builder-digest HEX"
		if code != ExitFailed || !strings.Contains(e.last, want) {
			t.Errorf("a first release from %s without a digest: exit %d\n%s", from, code, e.last)
		}
		if strings.Contains(e.last, "extracted") || strings.Contains(e.last, "copied") || strings.Contains(e.last, "digest:") {
			t.Errorf("a first release without a digest was copied:\n%s", e.last)
		}
		if len(e.stages()) != 0 || e.outside() != before {
			t.Errorf("a refused first release changed the root")
		}
	}
	if code := e.stage("0005-eeeeeee", archive, func(c *Config) { c.SecondBuilderDigest = strings.Repeat("0", 64) }); code != ExitFailed || !strings.Contains(e.last, "stage: FAILED: "+CodeBuilderDigestMismatch+": ") {
		t.Errorf("a first release with another digest: exit %d\n%s", code, e.last)
	}
	if code := e.stage("0005-eeeeeee", archive, func(c *Config) { c.SecondBuilderDigest = sha256Hex(data) }); code != ExitOK {
		t.Fatalf("first release: exit %d", code)
	}
	for _, want := range []string{
		"  counter:          5, above the highest ever attempted, 0\n",
		"stage: no live release (there is no current): every path of 0005-eeeeeee is new, and explained by a matching second build\n",
		"stage: every change is explained by a matching second build\n",
	} {
		if !strings.Contains(e.last, want) {
			t.Errorf("the output lacks %q:\n%s", want, e.last)
		}
	}
	if e.outside() != before {
		t.Errorf("stage changed something outside its stage folder")
	}
	for _, name := range []string{HighestFile, LockFile, DeployFile, CountersLog, JournalFile, ImportedDir} {
		if _, err := os.Lstat(filepath.Join(e.root, StateDir, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s was made: %v", name, err)
		}
	}
	in9 := e.incoming("0009-fffffff", "2026-11-01")
	archive9, data9 := e.archiveOf(in9)
	if code := e.stage("0009-fffffff", archive9, func(c *Config) { c.SecondBuilderDigest = sha256Hex(data9) }); code != ExitFailed || !strings.Contains(e.last, "counter 9 jumps from 0") {
		t.Errorf("a first release of 9: exit %d\n%s", code, e.last)
	}
}

// TestStageLocked: a switch that holds the lock keeps a stage from
// starting; nothing is made.
func TestStageLocked(t *testing.T) {
	e := active(t)
	in := e.incoming(rel3, "2026-11-01")
	f, err := os.OpenFile(filepath.Join(e.root, StateDir, LockFile), os.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if code := e.stage(rel3, in); code != ExitLocked {
		t.Fatalf("exit %d\n%s", code, e.last)
	}
	if got := e.stages(); len(got) != 0 {
		t.Errorf("stages %v", got)
	}
}

// failingWriter fails every write of a line that holds fail.
type failingWriter struct {
	bytes.Buffer
	fail string
}

func (w *failingWriter) Write(p []byte) (int, error) {
	if strings.Contains(string(p), w.fail) {
		return 0, errors.New("the terminal is gone")
	}
	return w.Buffer.Write(p)
}

// TestStageSummaryNotShown: a summary that cannot be written whole is an
// incomplete stage: it exits ExitFailed and keeps no copy.
func TestStageSummaryNotShown(t *testing.T) {
	e := active(t)
	in := e.incoming(rel3, "2026-11-01")
	e.sameApp(in, rel2)
	w := &failingWriter{fail: "  digest:"}
	code := e.switcher(func(c *Config) { c.AllowExec, c.From, c.Out = false, in, w }).Stage(rel3)
	if code != ExitFailed {
		t.Fatalf("exit %d\n%s", code, w.String())
	}
	if !strings.Contains(w.String(), "the summary could not be shown") {
		t.Errorf("output:\n%s", w.String())
	}
	if got := e.stages(); len(got) != 0 {
		t.Errorf("stages %v", got)
	}
}

// TestStageUsage: the arguments a stage refuses before it does anything.
func TestStageUsage(t *testing.T) {
	e := active(t)
	in := e.incoming(rel3, "2026-11-01")
	before := e.outside()
	for _, tc := range []struct {
		name string
		id   string
		mod  func(*Config)
	}{
		{"no --from", rel3, func(c *Config) { c.From = "" }},
		{"relative --from", rel3, func(c *Config) { c.From = "incoming" }},
		{"relative --root", rel3, func(c *Config) { c.Root = "root" }},
		{"bad id", "3-ccccccc", func(*Config) {}},
		{"--dry", rel3, func(c *Config) { c.Dry = true }},
		{"--allow-exec", rel3, func(c *Config) { c.AllowExec = true }},
		{"--mode", rel3, func(c *Config) { c.Mode = ModeSigned }},
		{"--noaicheck", rel3, func(c *Config) { c.NoAICheck = "/usr/bin/true" }},
		{"--counter-jump of another counter", rel3, func(c *Config) { c.CounterJump = 4 }},
	} {
		if code := e.stage(tc.id, in, tc.mod); code != ExitUsage {
			t.Errorf("%s: exit %d\n%s", tc.name, code, e.last)
		}
	}
	if e.outside() != before || len(e.stages()) != 0 {
		t.Errorf("a usage error changed the root")
	}
	if _, err := os.Lstat(e.stageParent()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a usage error made the stage folder: %v", err)
	}
}
