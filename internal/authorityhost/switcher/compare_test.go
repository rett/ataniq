package switcher

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// compareFixture is a live release rel1 in releases/, which current points
// at, and a stage of rel2 in a folder outside the root, both written as
// releaseIn writes them. The stage's MANIFEST is the live one with its id
// and counter lines changed, the service unit of both names its own
// release, and bin/app is the live one, so that the two have no change that
// is not expected; changeApp changes the stage's program.
type compareFixture struct {
	e     *env
	live  string
	stage string
}

const liveManifest = "id: " + rel1 + "\ncounter: 1\ncommit: aaaaaaa0123456789\nbuilt_on: dev\ngo_version: fixture-go\npackage_snapshot: snap\n"

func stageManifest() string {
	return strings.NewReplacer("id: "+rel1, "id: "+rel2, "counter: 1", "counter: 2").Replace(liveManifest)
}

func unitOf(id string) string {
	return "[Service]\nExecStart=/opt/authority-host/releases/" + id + "/bin/app --release " + id + "\n"
}

func newCompareFixture(t *testing.T) *compareFixture {
	t.Helper()
	e := newEnv(t)
	f := &compareFixture{e: e, live: e.release(rel1, "snap"), stage: e.incoming(rel2, "snap")}
	f.setLive(ManifestFile, liveManifest, 0o644)
	f.setLive("etc/systemd/system/app.service", unitOf(rel1), 0o644)
	f.setStage(ManifestFile, stageManifest(), 0o644)
	f.setStage("etc/systemd/system/app.service", unitOf(rel2), 0o644)
	f.setStage("bin/app", "app of "+rel1+"\n", 0o755)
	if err := os.Symlink("releases/"+rel1, filepath.Join(e.root, BaseDir, "current")); err != nil {
		t.Fatal(err)
	}
	return f
}

// changeApp makes the stage's bin/app its own program, a changed file of
// bin/.
func (f *compareFixture) changeApp() {
	f.e.t.Helper()
	f.setStage("bin/app", "app of "+rel2+"\n", 0o755)
}

func (f *compareFixture) setLive(p, content string, perm os.FileMode) {
	f.e.t.Helper()
	f.set(f.live, p, content, perm)
}

func (f *compareFixture) setStage(p, content string, perm os.FileMode) {
	f.e.t.Helper()
	f.set(f.stage, p, content, perm)
}

// set writes the file p of the release dir with perm (also when it exists)
// and writes the release's sums again.
func (f *compareFixture) set(dir, p, content string, perm os.FileMode) {
	f.e.t.Helper()
	full := filepath.Join(dir, p)
	f.e.write(full, content, perm)
	if err := os.Chmod(full, perm); err != nil {
		f.e.t.Fatal(err)
	}
	f.e.sums(dir)
}

// remove removes the path p of the release dir and writes its sums again.
func (f *compareFixture) remove(dir, p string) {
	f.e.t.Helper()
	if err := os.RemoveAll(filepath.Join(dir, p)); err != nil {
		f.e.t.Fatal(err)
	}
	f.e.sums(dir)
}

// openStage opens and verifies the stage as Stage holds it after its
// checks; the test closes it.
func (f *compareFixture) openStage() *release {
	f.e.t.Helper()
	parent, err := os.OpenRoot(filepath.Dir(f.stage))
	if err != nil {
		f.e.t.Fatal(err)
	}
	defer parent.Close()
	id, _ := ParseID(rel2)
	rel, err := openRelease(id, parent, rel2, f.stage, nil, nil)
	if err != nil {
		f.e.t.Fatal(err)
	}
	f.e.t.Cleanup(func() { rel.Close() })
	return rel
}

// compare compares the stage with current as the switch would, with
// releases/ open; mod changes the switcher first.
func (f *compareFixture) compare(secondBuilder bool, mod ...func(*Switcher)) (*comparison, error) {
	f.e.t.Helper()
	staged := f.openStage()
	s := f.e.switcher()
	for _, m := range mod {
		m(s)
	}
	if err := s.openReleases(); err != nil {
		f.e.t.Fatal(err)
	}
	defer s.closeRoots()
	c, err := s.compareWithCurrent(staged, secondBuilder)
	if c != nil {
		f.e.t.Logf("comparison:\n%s", strings.Join(c.lines(), "\n"))
	}
	return c, err
}

func (f *compareFixture) mustCompare(secondBuilder bool) *comparison {
	f.e.t.Helper()
	c, err := f.compare(secondBuilder)
	if err != nil {
		f.e.t.Fatalf("compare: %v", err)
	}
	return c
}

// find is the change of p (of a folder when folder), or nil.
func (c *comparison) find(p string, folder bool) *change {
	for i := range c.changes {
		if c.changes[i].path == p && c.changes[i].folder == folder {
			return &c.changes[i]
		}
	}
	return nil
}

// wantChanges fails the test unless c holds exactly the changes listed, by
// "kind path" and class.
func wantChanges(t *testing.T, c *comparison, want map[string]bool) {
	t.Helper()
	got := map[string]bool{}
	for _, ch := range c.changes {
		key := ch.kind + " " + ch.path
		if ch.folder {
			key = ch.kind + " folder " + ch.path
		}
		if _, dup := got[key]; dup {
			t.Errorf("%s listed twice", key)
		}
		got[key] = ch.expected
	}
	for k, exp := range want {
		g, ok := got[k]
		switch {
		case !ok:
			t.Errorf("missing change %q", k)
		case g != exp:
			t.Errorf("%q: expected=%v, want %v", k, g, exp)
		}
	}
	for k := range got {
		if _, ok := want[k]; !ok {
			t.Errorf("unwanted change %q", k)
		}
	}
}

// noRawBytes fails the test when a line of the comparison holds a byte that
// is not printable ASCII.
func noRawBytes(t *testing.T, c *comparison) {
	t.Helper()
	for _, l := range c.lines() {
		for i := 0; i < len(l); i++ {
			if l[i] < ' ' || l[i] > '~' {
				t.Fatalf("line %q holds the raw byte 0x%02x", l, l[i])
			}
		}
	}
}

func wantCompareFailed(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil {
		t.Fatal("the comparison passed")
	}
	got, detail := codeOf(err)
	if got != CodeCompareFailed {
		t.Fatalf("code %s, want %s: %v", got, CodeCompareFailed, err)
	}
	if !strings.Contains(detail, code) {
		t.Fatalf("detail %q does not name %s", detail, code)
	}
}

// wantNeedsBuilder fails the test unless err is the compare-failed of an
// unexpected change, naming what (the kind and the path, whole) and saying a
// matching second build is needed.
func wantNeedsBuilder(t *testing.T, err error, what string) {
	t.Helper()
	if err == nil {
		t.Fatal("the comparison passed")
	}
	code, detail := codeOf(err)
	if code != CodeCompareFailed {
		t.Fatalf("code %s, want %s: %v", code, CodeCompareFailed, err)
	}
	for _, want := range []string{
		what + " is not one of the fixed changes",
		"so nothing may be signed without a matching second build",
		"--second-builder-digest HEX",
	} {
		if !strings.Contains(detail, want) {
			t.Errorf("detail %q lacks %q", detail, want)
		}
	}
	if strings.Count(err.Error(), CodeCompareFailed) != 1 {
		t.Errorf("the code is repeated: %v", err)
	}
}

// lastLine is the last line of the comparison.
func lastLine(c *comparison) string {
	l := c.lines()
	return l[len(l)-1]
}

// TestCompareFixedRulesAlone: a stage whose only changes are MANIFEST's id,
// counter and commit lines and a unit that differs only by the release id
// passes without a second build: every change is expected, the last line
// says the fixed rules explain them, and the verdict is nil.
func TestCompareFixedRulesAlone(t *testing.T) {
	f := newCompareFixture(t)
	f.setStage(ManifestFile, strings.Replace(stageManifest(), "commit: aaaaaaa0123456789", "commit: bbbbbbb0123456789", 1), 0o644)
	f.setLive("etc/systemd/system/other.service", "[Unit]\nDescription=other of "+rel1+"\n", 0o644)
	f.setStage("etc/systemd/system/other.service", "[Unit]\nDescription=other of "+rel2+"\n", 0o644)
	c := f.mustCompare(false)
	wantChanges(t, c, map[string]bool{
		"changed " + ManifestFile:                  true,
		"changed etc/systemd/system/app.service":   true,
		"changed etc/systemd/system/other.service": true,
	})
	if err := c.verdict(); err != nil {
		t.Errorf("verdict: %v", err)
	}
	if got := lastLine(c); got != "stage: every change is explained by the fixed rules" {
		t.Errorf("last line %q", got)
	}
	if got := c.counts(); got != "every change is explained by the fixed rules (3 changes against the live release "+rel1+")" {
		t.Errorf("counts %q", got)
	}
}

// TestCompareExpectedClasses: MANIFEST with only its id and counter lines
// changed and a unit that differs only by the release id are expected; a
// changed program is listed as changed and unexpected, and the comparison's
// last line and its verdict say it needs a matching second build.
func TestCompareExpectedClasses(t *testing.T) {
	f := newCompareFixture(t)
	f.changeApp()
	c := f.mustCompare(false)
	if c.liveID != rel1 || c.newID != rel2 {
		t.Fatalf("ids %q %q", c.liveID, c.newID)
	}
	wantChanges(t, c, map[string]bool{
		"changed " + ManifestFile:                true,
		"changed etc/systemd/system/app.service": true,
		"changed bin/app":                        false,
	})
	if ch := c.find(ManifestFile, false); ch.why != "only its id, counter and commit lines differ" {
		t.Errorf("MANIFEST: %+v", ch)
	}
	if ch := c.find("etc/systemd/system/app.service", false); ch.why != "only the release id differs" {
		t.Errorf("unit: %+v", ch)
	}
	if ch := c.find("bin/app", false); ch.why != "" {
		t.Errorf("bin/app: %+v", ch)
	}
	if c.unexpected() != 1 {
		t.Errorf("%d unexpected", c.unexpected())
	}
	want := []string{
		"stage: changes of " + rel2 + " against the live release " + rel1 + ": 2 expected, 1 unexpected",
		"  expected    changed MANIFEST: only its id, counter and commit lines differ",
		"  expected    changed etc/systemd/system/app.service: only the release id differs",
		"  unexpected  changed bin/app",
		"stage: changed bin/app is not explained by the fixed rules: it needs a matching second build",
	}
	if got := c.lines(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("lines\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	wantNeedsBuilder(t, c.verdict(), "changed bin/app")
}

// TestCompareUnexpectedEverywhere: an added, changed or removed file in
// bin/, share/, etc/, etc/systemd/ (a unit that differs beyond the release
// id, or is added or removed; the manager's configuration) or another top
// folder is unexpected without a matching second build, and the verdict
// fails naming it; with one every change is expected and the verdict is
// nil.
func TestCompareUnexpectedEverywhere(t *testing.T) {
	for _, path := range []string{"bin/tool", "share/notes.txt", "etc/app.conf", "etc/systemd/system/extra.service", "etc/systemd/system.conf.d/50-release.conf", "lib/hook.sh"} {
		for _, kind := range []string{changeAdded, changeChanged, changeRemoved} {
			t.Run(kind+" "+path, func(t *testing.T) {
				f := newCompareFixture(t)
				perm := os.FileMode(0o644)
				if strings.HasPrefix(path, "bin/") {
					perm = 0o755
				}
				switch kind {
				case changeAdded:
					f.setStage(path, "new of "+rel2+"\n", perm)
				case changeChanged:
					f.setLive(path, "old of "+rel1+"\n", perm)
					f.setStage(path, "new of "+rel2+"\n", perm)
				case changeRemoved:
					f.setLive(path, "old of "+rel1+"\n", perm)
				}
				c := f.mustCompare(false)
				ch := c.find(path, false)
				if ch == nil || ch.expected || ch.kind != kind {
					t.Fatalf("%s: %+v", path, ch)
				}
				noRawBytes(t, c)
				wantNeedsBuilder(t, c.verdict(), c.firstUnexpected().what())
				if !strings.Contains(c.verdict().Error(), "not one of the fixed changes") {
					t.Errorf("verdict %v", c.verdict())
				}
				if got := lastLine(c); !strings.HasSuffix(got, "it needs a matching second build") && !strings.HasSuffix(got, "they need a matching second build") {
					t.Errorf("last line %q", got)
				}
				for _, l := range c.lines() {
					if strings.Contains(l, "new of") || strings.Contains(l, "old of") {
						t.Errorf("a line shows the content of a file: %q", l)
					}
				}

				c = f.mustCompare(true)
				if ch := c.find(path, false); ch == nil || !ch.expected || !strings.HasSuffix(ch.why, explainedWhy) {
					t.Errorf("with a matching second build: %+v", ch)
				}
				if err := c.verdict(); err != nil {
					t.Errorf("verdict with a matching second build: %v", err)
				}
				if got := lastLine(c); got != "stage: every change is explained by a matching second build" {
					t.Errorf("last line %q", got)
				}
			})
		}
	}
}

// TestCompareBinWithSecondBuilder: with the archive's digest the second
// builder's, every change is expected: a changed, added or removed program,
// a changed, added or removed file of etc/ or share/, a change of mode
// alone, a MANIFEST and a unit that differ beyond their ids, and a folder
// that became a file. The comparison says that every change is explained by
// a matching second build. Without it the same changes are unexpected.
func TestCompareBinWithSecondBuilder(t *testing.T) {
	f := newCompareFixture(t)
	f.changeApp()
	c := f.mustCompare(true)
	wantChanges(t, c, map[string]bool{
		"changed " + ManifestFile:                true,
		"changed etc/systemd/system/app.service": true,
		"changed bin/app":                        true,
	})
	if ch := c.find("bin/app", false); ch.why != "the archive's sha256 is the second builder's" {
		t.Errorf("bin/app: %+v", ch)
	}
	if lastLine(c) != "stage: every change is explained by a matching second build" {
		t.Errorf("last line %q", lastLine(c))
	}

	f.setStage("bin/new-tool", "new\n", 0o755)
	f.remove(f.stage, PackageStepProgram)
	f.setStage("etc/added.conf", "a = 1\n", 0o644)
	f.remove(f.stage, StopList)
	f.setLive("share/notes.txt", "old\n", 0o644)
	f.setStage("share/notes.txt", "new\n", 0o644)
	f.setStage(HealthCmd, "health-probe http://127.0.0.1/healthz\n", 0o755)
	f.setStage(ManifestFile, strings.Replace(stageManifest(), "package_snapshot: snap", "package_snapshot: other", 1), 0o644)
	f.setStage("etc/systemd/system/app.service", unitOf(rel2)+"User=root\n", 0o644)
	f.setLive("share/thing/inner", "in\n", 0o644)
	f.setStage("share/thing", "now a file\n", 0o644)
	all := map[string]bool{
		"changed " + ManifestFile:                true,
		"changed etc/systemd/system/app.service": true,
		"changed bin/app":                        true,
		"added bin/new-tool":                     true,
		"removed " + PackageStepProgram:          true,
		"added etc/added.conf":                   true,
		"removed " + StopList:                    true,
		"changed share/notes.txt":                true,
		"mode changed " + HealthCmd:              true,
		"removed folder share/thing":             true,
		"removed share/thing/inner":              true,
		"added share/thing":                      true,
	}
	c = f.mustCompare(true)
	wantChanges(t, c, all)
	for _, ch := range c.changes {
		if !strings.Contains(ch.why, "the archive's sha256 is the second builder's") && ch.path != ManifestFile {
			t.Errorf("%s: %+v", ch.path, ch)
		}
	}
	if ch := c.find("bin/new-tool", false); ch.why != "executable; the archive's sha256 is the second builder's" {
		t.Errorf("bin/new-tool: %+v", ch)
	}
	if c.unexpected() != 0 || !c.explained || c.verdict() != nil {
		t.Errorf("%d unexpected, explained %v, verdict %v", c.unexpected(), c.explained, c.verdict())
	}
	if got := c.counts(); got != "every change is explained by a matching second build (12 changes)" {
		t.Errorf("counts %q", got)
	}

	c = f.mustCompare(false)
	for k := range all {
		all[k] = false
	}
	wantChanges(t, c, all)
	if c.explained || c.unexpected() != len(all) {
		t.Errorf("without the second build: %d unexpected, explained %v", c.unexpected(), c.explained)
	}
	want := "stage: 12 changes are not explained by the fixed rules, the first changed MANIFEST: they need a matching second build"
	if lastLine(c) != want {
		t.Errorf("last line %q, want %q", lastLine(c), want)
	}
	wantNeedsBuilder(t, c.verdict(), "changed MANIFEST")
	if !strings.Contains(c.verdict().Error(), "(12 unexpected changes in all, each listed above)") {
		t.Errorf("verdict %v", c.verdict())
	}
}

// TestCompareLargeFileNotRead: a changed file outside MANIFEST and
// etc/systemd/ is classed from its verified sums alone, never read, so its
// size bounds nothing: a large one is unexpected without a matching second
// build and expected with one.
func TestCompareLargeFileNotRead(t *testing.T) {
	f := newCompareFixture(t)
	f.setLive("share/huge.txt", "small\n", 0o644)
	f.setStage("share/huge.txt", strings.Repeat("x\n", 1<<20), 0o644)
	c := f.mustCompare(false)
	if ch := c.find("share/huge.txt", false); ch == nil || ch.expected || ch.why != "" {
		t.Errorf("without a second build: %+v", ch)
	}
	wantNeedsBuilder(t, c.verdict(), "changed share/huge.txt")
	c = f.mustCompare(true)
	if ch := c.find("share/huge.txt", false); ch == nil || !ch.expected || ch.why != explainedWhy {
		t.Errorf("with a second build: %+v", ch)
	}
}

// TestCompareModeOnly: a file whose bytes are the same and whose execute
// bits are not is an unexpected change, also of a unit; with its bytes
// changed too it is still one change, unexpected, its mode noted.
func TestCompareModeOnly(t *testing.T) {
	f := newCompareFixture(t)
	f.setStage(HealthCmd, "health-probe http://127.0.0.1/healthz\n", 0o755)
	f.setStage("etc/systemd/system/app.service", unitOf(rel2), 0o755)
	f.setStage(NoAICheckProgram, "#!/bin/sh\nexit 0\n", 0o644)
	f.setStage(ReloadList, "reload-units\nreload-more\n", 0o755)
	c := f.mustCompare(false)
	wantChanges(t, c, map[string]bool{
		"changed " + ManifestFile:                true,
		"mode changed " + HealthCmd:              false,
		"mode changed " + NoAICheckProgram:       false,
		"changed etc/systemd/system/app.service": false,
		"changed " + ReloadList:                  false,
	})
	if ch := c.find(HealthCmd, false); ch.mode != "not executable -> executable" || ch.describe() != "mode changed "+HealthCmd+": not executable -> executable" {
		t.Errorf("health: %+v", ch)
	}
	if ch := c.find(NoAICheckProgram, false); ch.mode != "executable -> not executable" {
		t.Errorf("noaicheck: %+v", ch)
	}
	if ch := c.find("etc/systemd/system/app.service", false); ch.mode == "" || ch.why != "" {
		t.Errorf("unit: %+v", ch)
	}
	if ch := c.find(ReloadList, false); ch.describe() != "changed share/reload.list: and its mode, not executable -> executable" {
		t.Errorf("reload list: %q", ch.describe())
	}
	wantNeedsBuilder(t, c.verdict(), "mode changed "+NoAICheckProgram)
}

// TestCompareAddedAndRemoved: every added and removed file and folder is an
// unexpected change.
func TestCompareAddedAndRemoved(t *testing.T) {
	f := newCompareFixture(t)
	f.setStage("etc/added.conf", "a = 1\n", 0o644)
	f.setStage("lib/extra", "x\n", 0o644)
	if err := os.MkdirAll(filepath.Join(f.stage, "share/empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.remove(f.stage, StopList)
	f.setLive("share/old/notes.txt", "old\n", 0o644)
	c := f.mustCompare(false)
	wantChanges(t, c, map[string]bool{
		"changed " + ManifestFile:                true,
		"changed etc/systemd/system/app.service": true,
		"added etc/added.conf":                   false,
		"added folder lib":                       false,
		"added lib/extra":                        false,
		"added folder share/empty":               false,
		"removed " + StopList:                    false,
		"removed folder share/old":               false,
		"removed share/old/notes.txt":            false,
	})
	wantNeedsBuilder(t, c.verdict(), "added etc/added.conf")
}

// TestCompareFolderBecomesFile: a path that is a folder in one release and
// a file in the other is both a removed and an added change.
func TestCompareFolderBecomesFile(t *testing.T) {
	f := newCompareFixture(t)
	f.setLive("share/thing/inner", "in\n", 0o644)
	f.setStage("share/thing", "now a file\n", 0o644)
	c := f.mustCompare(false)
	wantChanges(t, c, map[string]bool{
		"changed " + ManifestFile:                true,
		"changed etc/systemd/system/app.service": true,
		"removed folder share/thing":             false,
		"added share/thing":                      false,
		"removed share/thing/inner":              false,
	})
	wantNeedsBuilder(t, c.verdict(), "removed folder share/thing")
}

// TestCompareUnitDiffersBeyondID: a unit that differs in more than the
// release id is unexpected; so is one whose live copy does not name the
// live release where the new one names the stage's.
func TestCompareUnitDiffersBeyondID(t *testing.T) {
	f := newCompareFixture(t)
	f.setStage("etc/systemd/system/app.service", unitOf(rel2)+"User=root\n", 0o644)
	f.setStage("etc/systemd/system/other.service", "[Service]\nExecStart=/opt/authority-host/releases/"+rel2+"/bin/app\n", 0o644)
	f.setLive("etc/systemd/system/other.service", "[Service]\nExecStart=/opt/authority-host/releases/0000-0000000/bin/app\n", 0o644)
	c := f.mustCompare(false)
	wantChanges(t, c, map[string]bool{
		"changed " + ManifestFile:                  true,
		"changed etc/systemd/system/app.service":   false,
		"changed etc/systemd/system/other.service": false,
	})
	wantNeedsBuilder(t, c.verdict(), "changed etc/systemd/system/app.service")
}

// TestCompareManagerConfigNeedsBuilder: the systemd manager's own
// configuration is no unit, so the unit rule never classes it: a drop-in of
// etc/systemd/system.conf.d/ that pins the live release id, changed by an
// exact substitution of the id, needs a matching second build.
func TestCompareManagerConfigNeedsBuilder(t *testing.T) {
	f := newCompareFixture(t)
	const path = "etc/systemd/system.conf.d/50-release.conf"
	const setting = "[Manager]\nDefaultEnvironment=PINNED_RELEASE="
	f.setLive(path, setting+rel1+"\n", 0o644)
	f.setStage(path, setting+rel2+"\n", 0o644)
	wantNeedsBuilder(t, f.mustCompare(false).verdict(), "changed "+path)
}

// TestCompareUnitRulePaths: the unit rule classes only a plain service unit
// etc/systemd/system/NAME.service, NAME a valid plain systemd unit name.
// Each of those, changed only by the release id, is expected without a
// second build. Every other path under etc/systemd/ (any drop-in: a unit's,
// a template's, a prefix drop-in, a type-wide one; a template or an
// instance; a name systemd refuses; every other unit type; the manager's
// configuration; a unit outside system/; a link folder), changed by the
// same exact substitution, is unexpected without a matching second build
// and expected with one.
func TestCompareUnitRulePaths(t *testing.T) {
	text := func(id string) string {
		return "[Service]\nEnvironment=RELEASE=/opt/authority-host/releases/" + id + "\n"
	}
	for _, path := range []string{
		"etc/systemd/system/app.service",
		"etc/systemd/system/srv-data.service",
		"etc/systemd/system/app_2.x.service",
		"etc/systemd/system/a-.service",
	} {
		t.Run("unit "+path, func(t *testing.T) {
			f := newCompareFixture(t)
			f.setLive(path, text(rel1), 0o644)
			f.setStage(path, text(rel2), 0o644)
			c := f.mustCompare(false)
			if ch := c.find(path, false); ch == nil || !ch.expected || ch.why != "only the release id differs" {
				t.Fatalf("%s: %+v", path, ch)
			}
			if err := c.verdict(); err != nil {
				t.Errorf("verdict: %v", err)
			}
		})
	}
	for _, path := range []string{
		// Drop-ins, of every kind.
		"etc/systemd/system/app.service.d/10-release.conf",
		"etc/systemd/system/a-.service.d/x.conf",
		"etc/systemd/system/user@.service.d/x.conf",
		"etc/systemd/system/app@.service.d/10-release.conf",
		"etc/systemd/system/roll+pin@.target.d/10-release.conf",
		"etc/systemd/system/app.scope.d/10-release.conf",
		"etc/systemd/system/service.d/10-release.conf",
		"etc/systemd/system/app.service.d/sub/10-release.conf",
		"etc/systemd/system/app.service.d/10-release.txt",
		// Templates, instances and names systemd refuses.
		"etc/systemd/system/app@.service",
		"etc/systemd/system/app@one.service",
		"etc/systemd/system/roll+pin.service",
		"etc/systemd/system/.app.service",
		"etc/systemd/system/-app.service",
		// Every other unit type.
		"etc/systemd/system/app.socket",
		"etc/systemd/system/app.timer",
		"etc/systemd/system/app.path",
		"etc/systemd/system/srv-data.mount",
		"etc/systemd/system/srv-data.automount",
		"etc/systemd/system/swapfile.swap",
		"etc/systemd/system/app.target",
		"etc/systemd/system/app.slice",
		"etc/systemd/system/app.scope",
		"etc/systemd/system/dev-sda.device",
		// Not units at all.
		"etc/systemd/system.conf",
		"etc/systemd/system.conf.d/50-release.conf",
		"etc/systemd/user.conf.d/50-release.conf",
		"etc/systemd/journald.conf.d/50-release.conf",
		"etc/systemd/app.service",
		"etc/systemd/system/multi-user.target.wants/app.service",
		"etc/systemd/system/app.unknown",
		"etc/systemd/system/app",
		"etc/systemd/network/10-release.network",
	} {
		t.Run("not a plain service "+path, func(t *testing.T) {
			f := newCompareFixture(t)
			f.setLive(path, text(rel1), 0o644)
			f.setStage(path, text(rel2), 0o644)
			c := f.mustCompare(false)
			if ch := c.find(path, false); ch == nil || ch.expected || ch.why != "" {
				t.Fatalf("%s: %+v", path, ch)
			}
			wantNeedsBuilder(t, c.verdict(), "changed "+path)
			c = f.mustCompare(true)
			if ch := c.find(path, false); ch == nil || !ch.expected || ch.why != explainedWhy {
				t.Errorf("with a matching second build: %+v", ch)
			}
			if err := c.verdict(); err != nil {
				t.Errorf("verdict with a matching second build: %v", err)
			}
		})
	}
}

// TestUnitRulePath: the unit rule's paths, by name alone, including the
// bytes and lengths no release path can hold: a colon is a unit name's, and
// NAME.service may be 255 bytes, never 256.
func TestUnitRulePath(t *testing.T) {
	stem := func(n int) string { return strings.Repeat("a", n-len(".service")) }
	for p, want := range map[string]bool{
		unitDir + "app.service":                    true,
		unitDir + "a:b.service":                    true,
		unitDir + "_x.service":                     true,
		unitDir + "9.service":                      true,
		unitDir + stem(maxUnitName) + ".service":   true,
		unitDir + stem(maxUnitName+1) + ".service": false,
		unitDir + ".service":                       false,
		unitDir + ".x.service":                     false,
		unitDir + "-x.service":                     false,
		unitDir + "a@.service":                     false,
		unitDir + "a@b.service":                    false,
		unitDir + "a+b.service":                    false,
		unitDir + "a b.service":                    false,
		unitDir + "a\\x2d.service":                 false,
		unitDir + "a.service.d/x.conf":             false,
		unitDir + "a/b.service":                    false,
		unitDir + "a.Service":                      false,
		unitDir + "a.service.":                     false,
		unitDir + "a.target":                       false,
		"etc/systemd/user/a.service":               false,
		"x/" + unitDir + "a.service":               false,
		"a.service":                                false,
	} {
		if got := unitRulePath(p); got != want {
			t.Errorf("unitRulePath(%q) = %v, want %v", p, got, want)
		}
	}
}

// TestCompareUnitTooLarge: a unit over maxSmallFile is not read, so it is
// never expected by the fixed rules, and says so.
func TestCompareUnitTooLarge(t *testing.T) {
	f := newCompareFixture(t)
	pad := "# " + strings.Repeat("x", maxSmallFile) + "\n"
	f.setLive("etc/systemd/system/app.service", unitOf(rel1)+pad, 0o644)
	f.setStage("etc/systemd/system/app.service", unitOf(rel2)+pad, 0o644)
	c := f.mustCompare(false)
	if ch := c.find("etc/systemd/system/app.service", false); ch == nil || ch.expected || ch.why != "larger than "+strconv.Itoa(maxSmallFile)+" bytes: not compared" {
		t.Errorf("unit: %+v", ch)
	}
	wantNeedsBuilder(t, c.verdict(), "changed etc/systemd/system/app.service")
}

// TestCompareManifestBeyondIDCounter: a MANIFEST that differs in any line
// but its id, counter and commit, or whose id, counter or commit lines do
// not name the two releases, or whose lines moved, is unexpected.
func TestCompareManifestBeyondIDCounter(t *testing.T) {
	for _, tc := range []struct {
		name, manifest string
	}{
		{"package snapshot", strings.Replace(stageManifest(), "package_snapshot: snap", "package_snapshot: other", 1)},
		{"commit of another release", strings.Replace(stageManifest(), "commit: aaaaaaa0123456789", "commit: ccccccc0123456789", 1)},
		{"commit with the short commit inside", strings.Replace(stageManifest(), "commit: aaaaaaa0123456789", "commit: 0bbbbbbb123456789", 1)},
		{"added key", stageManifest() + "components: static\n"},
		{"comment", stageManifest() + "# a note\n"},
		{"id of another release", strings.Replace(stageManifest(), "id: "+rel2, "id: "+rel3, 1)},
		{"counter of another release", strings.Replace(stageManifest(), "counter: 2", "counter: 3", 1)},
		{"lines moved", "counter: 2\nid: " + rel2 + "\ncommit: aaaaaaa0123456789\nbuilt_on: dev\ngo_version: fixture-go\npackage_snapshot: snap\n"},
		{"blanks", strings.Replace(stageManifest(), "built_on: dev", "built_on:  dev", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCompareFixture(t)
			f.setStage(ManifestFile, tc.manifest, 0o644)
			c := f.mustCompare(false)
			ch := c.find(ManifestFile, false)
			if ch == nil || ch.expected || ch.kind != changeChanged {
				t.Fatalf("MANIFEST: %+v", ch)
			}
			if c.unexpected() != 1 {
				t.Errorf("%d unexpected", c.unexpected())
			}
			wantNeedsBuilder(t, c.verdict(), "changed MANIFEST")
		})
	}
}

// TestCompareManifestCommitLine: the commit line of MANIFEST is an
// expected change when the live value starts with the live release id's
// short commit and the new value with the stage's; a live value that does
// not name the live release makes it unexpected, though the new one names
// the stage.
func TestCompareManifestCommitLine(t *testing.T) {
	newCommit := strings.Replace(stageManifest(), "commit: aaaaaaa0123456789", "commit: bbbbbbb0123456789", 1)
	t.Run("expected", func(t *testing.T) {
		f := newCompareFixture(t)
		f.setStage(ManifestFile, newCommit, 0o644)
		c := f.mustCompare(false)
		ch := c.find(ManifestFile, false)
		if ch == nil || !ch.expected || ch.why != "only its id, counter and commit lines differ" {
			t.Fatalf("MANIFEST: %+v", ch)
		}
		if c.unexpected() != 0 || c.verdict() != nil {
			t.Errorf("%d unexpected, verdict %v", c.unexpected(), c.verdict())
		}
	})
	t.Run("live value of another release", func(t *testing.T) {
		f := newCompareFixture(t)
		f.setLive(ManifestFile, strings.Replace(liveManifest, "commit: aaaaaaa0123456789", "commit: ddddddd0123456789", 1), 0o644)
		f.setStage(ManifestFile, newCommit, 0o644)
		c := f.mustCompare(false)
		ch := c.find(ManifestFile, false)
		if ch == nil || ch.expected || ch.kind != changeChanged {
			t.Fatalf("MANIFEST: %+v", ch)
		}
		if c.unexpected() != 1 {
			t.Errorf("%d unexpected", c.unexpected())
		}
	})
}

// TestCompareNeverShowsContent: no byte of a file is ever shown, whatever it
// holds (a terminal's escape, a carriage return, a NUL, a byte above 0x7e);
// a planted name with a terminal's escape is quoted, in the list and in the
// verdict.
func TestCompareNeverShowsContent(t *testing.T) {
	f := newCompareFixture(t)
	f.setLive("etc/banner", "hello world\n", 0o644)
	f.setStage("etc/banner", "hello \x1b]0;owned\x07 world\n", 0o644)
	f.setStage(ReloadList, "/usr/bin/true\r\n/usr/bin/planted\r\n", 0o644)
	f.setLive("share/old.bin", "\x00\x01caf\xc3\xa9\n", 0o644)
	f.setLive("etc/a\x1b[2Jb", "x\n", 0o644)
	c := f.mustCompare(false)
	noRawBytes(t, c)
	shown := strings.Join(c.lines(), "\n") + c.verdict().Error()
	for _, never := range []string{"owned", "planted", "caf", "hello"} {
		if strings.Contains(shown, never) {
			t.Errorf("a byte of a file is shown (%q):\n%s", never, shown)
		}
	}
	if ch := c.find("share/old.bin", false); ch == nil || ch.expected || ch.kind != changeRemoved || ch.why != "" {
		t.Fatalf("removed file that is not text: %+v", ch)
	}
	if got := lineIndex(strings.Join(c.lines(), "\n"), "  unexpected  removed share/old.bin"); got < 0 {
		t.Errorf("the removed file that is not text is not listed as unexpected:\n%s", shown)
	}
	ch := c.find("etc/a\x1b[2Jb", false)
	if ch == nil || ch.expected {
		t.Fatalf("planted name: %+v", ch)
	}
	if got := ch.describe(); got != `removed "etc/a\x1b[2Jb"` {
		t.Errorf("planted name described as %q", got)
	}
	wantNeedsBuilder(t, c.verdict(), `removed "etc/a\x1b[2Jb"`)
}

// wantSumsNotCanonical fails the test unless err is the compare-failed of
// a stage's SHA256SUMS that is not in its canonical form, naming it and
// saying a matching second build is needed.
func wantSumsNotCanonical(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("the comparison passed")
	}
	code, detail := codeOf(err)
	if code != CodeCompareFailed {
		t.Fatalf("code %s, want %s: %v", code, CodeCompareFailed, err)
	}
	for _, want := range []string{
		SumsFile + " is not byte for byte the form the release builder writes",
		"so nothing may be signed without a matching second build",
		"--second-builder-digest HEX",
	} {
		if !strings.Contains(detail, want) {
			t.Errorf("detail %q lacks %q", detail, want)
		}
	}
	if strings.Count(err.Error(), CodeCompareFailed) != 1 {
		t.Errorf("the code is repeated: %v", err)
	}
}

// sumsVariants are SHA256SUMS texts that the switch's parser reads as the
// same lines as the canonical text s, but that are not its bytes.
var sumsVariants = map[string]func(s string) string{
	"an extra blank line": func(s string) string {
		i := strings.Index(s, "\n")
		return s[:i+1] + "\n" + s[i+1:]
	},
	"a blank line at the end": func(s string) string { return s + "\n" },
	"a line out of order": func(s string) string {
		lines := strings.SplitAfter(s, "\n")
		lines[0], lines[1] = lines[1], lines[0]
		return strings.Join(lines, "")
	},
	"the binary marker":     func(s string) string { return strings.Replace(s, "  ", " *", 1) },
	"no newline at the end": func(s string) string { return strings.TrimSuffix(s, "\n") },
}

// TestCompareSumsCanonical: the stage's SHA256SUMS, the bytes the owner
// signs, must be byte for byte the canonical form of its own lines (the
// form the release builder writes) unless a matching second build explains
// the archive. The fixture's sums are in that form and pass on the fixed
// rules alone; the same lines with an extra blank line, a line out of
// order, the binary marker or no final newline fail with compare-failed
// naming SHA256SUMS without a second build, and pass with one. Trailing
// spaces are not a form of the same lines at all: the parser reads them as
// part of the path, so the stage does not open with or without a digest.
func TestCompareSumsCanonical(t *testing.T) {
	t.Run("canonical", func(t *testing.T) {
		f := newCompareFixture(t)
		data, err := os.ReadFile(filepath.Join(f.stage, SumsFile))
		if err != nil {
			t.Fatal(err)
		}
		sums, err := ParseSums(data)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(data, CanonicalSums(sums)) {
			t.Fatalf("the fixture's sums are not canonical:\n%s", data)
		}
		if err := f.mustCompare(false).verdict(); err != nil {
			t.Errorf("verdict: %v", err)
		}
	})
	for name, mod := range sumsVariants {
		t.Run(name, func(t *testing.T) {
			f := newCompareFixture(t)
			p := filepath.Join(f.stage, SumsFile)
			data, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			f.e.write(p, mod(string(data)), 0o644)
			c, err := f.compare(false)
			if c != nil {
				t.Errorf("a comparison was made: %+v", c)
			}
			wantSumsNotCanonical(t, err)
			c = f.mustCompare(true)
			if err := c.verdict(); err != nil || !c.explained {
				t.Errorf("with a matching second build: explained %v, verdict %v", c.explained, err)
			}
		})
	}
	t.Run("trailing spaces", func(t *testing.T) {
		f := newCompareFixture(t)
		p := filepath.Join(f.stage, SumsFile)
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		f.e.write(p, strings.Replace(string(data), "\n", "  \n", 1), 0o644)
		parent, err := os.OpenRoot(filepath.Dir(f.stage))
		if err != nil {
			t.Fatal(err)
		}
		defer parent.Close()
		id, _ := ParseID(rel2)
		if rel, err := openRelease(id, parent, rel2, f.stage, nil, nil); err == nil {
			rel.Close()
			t.Fatal("a SHA256SUMS with trailing spaces verifies")
		}
	})
}

// TestCanonicalSums: one line "<sha256>  <path>" per file, sorted by path
// by byte, each ending in a newline, and nothing else.
func TestCanonicalSums(t *testing.T) {
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	got := string(CanonicalSums(map[string]string{"share/x": a, "MANIFEST": b, "bin/app": a, "Z": b}))
	want := b + "  MANIFEST\n" + b + "  Z\n" + a + "  bin/app\n" + a + "  share/x\n"
	if got != want {
		t.Errorf("CanonicalSums = %q, want %q", got, want)
	}
}

// TestCompareReadFailure: a file the fixed rules read (a unit, MANIFEST)
// that cannot be read, or that is no longer the file its sums list, or a
// tree that no longer holds what its sums list, fails the comparison: there
// is no list.
func TestCompareReadFailure(t *testing.T) {
	unit := "etc/systemd/system/app.service"
	t.Run("unreadable", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root reads a file of mode 0")
		}
		f := newCompareFixture(t)
		c, err := f.compareStageOpenFirst(func() { os.Chmod(filepath.Join(f.stage, unit), 0) })
		if c != nil {
			t.Fatalf("a list: %v", c.lines())
		}
		wantCompareFailed(t, err, CodeReadFailed)
	})
	t.Run("changed since verified", func(t *testing.T) {
		f := newCompareFixture(t)
		c, err := f.compareStageOpenFirst(func() {
			f.e.write(filepath.Join(f.stage, ManifestFile), stageManifest()+"# later\n", 0o644)
		})
		if c != nil {
			t.Fatalf("a list: %v", c.lines())
		}
		wantCompareFailed(t, err, CodeFileChanged)
	})
	t.Run("file gone since verified", func(t *testing.T) {
		f := newCompareFixture(t)
		c, err := f.compareStageOpenFirst(func() { os.Remove(filepath.Join(f.stage, HealthCmd)) })
		if c != nil {
			t.Fatalf("a list: %v", c.lines())
		}
		wantCompareFailed(t, err, CodeFileChanged)
	})
	t.Run("file added since verified", func(t *testing.T) {
		f := newCompareFixture(t)
		c, err := f.compareStageOpenFirst(func() { f.e.write(filepath.Join(f.stage, "etc/late"), "x\n", 0o644) })
		if c != nil {
			t.Fatalf("a list: %v", c.lines())
		}
		wantCompareFailed(t, err, CodeFileChanged)
	})
	t.Run("live release missing", func(t *testing.T) {
		f := newCompareFixture(t)
		if err := os.RemoveAll(f.live); err != nil {
			t.Fatal(err)
		}
		c, err := f.compare(false)
		if c != nil {
			t.Fatalf("a list: %v", c.lines())
		}
		wantCompareFailed(t, err, CodeReleaseMissing)
	})
	t.Run("live release does not verify", func(t *testing.T) {
		f := newCompareFixture(t)
		f.e.write(filepath.Join(f.live, ReloadList), "changed after its sums\n", 0o644)
		c, err := f.compare(false)
		if c != nil {
			t.Fatalf("a list: %v", c.lines())
		}
		wantCompareFailed(t, err, CodeSumsMismatch)
	})
	t.Run("current not a release", func(t *testing.T) {
		f := newCompareFixture(t)
		cur := filepath.Join(f.e.root, BaseDir, "current")
		os.Remove(cur)
		os.Symlink("/etc", cur)
		c, err := f.compare(false)
		if c != nil {
			t.Fatalf("a list: %v", c.lines())
		}
		wantCompareFailed(t, err, CodeStateInvalid)
	})
}

// compareStageOpenFirst opens the stage, then runs change, then compares:
// the stage is changed after it was verified.
func (f *compareFixture) compareStageOpenFirst(change func()) (*comparison, error) {
	f.e.t.Helper()
	staged := f.openStage()
	change()
	s := f.e.switcher()
	if err := s.openReleases(); err != nil {
		f.e.t.Fatal(err)
	}
	defer s.closeRoots()
	return s.compareWithCurrent(staged, false)
}

// openLive opens and verifies the live release; the test closes it.
func (f *compareFixture) openLive() *release {
	f.e.t.Helper()
	parent, err := os.OpenRoot(filepath.Dir(f.live))
	if err != nil {
		f.e.t.Fatal(err)
	}
	defer parent.Close()
	id, _ := ParseID(rel1)
	rel, err := openRelease(id, parent, rel1, f.live, nil, nil)
	if err != nil {
		f.e.t.Fatal(err)
	}
	f.e.t.Cleanup(func() { rel.Close() })
	return rel
}

// TestCompareOverBudget: a comparison that runs out of the switch's budget
// (time, entries or bytes) fails, with no list.
func TestCompareOverBudget(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		b    *budget
		code string
	}{
		{"time", &budget{lim: DefaultLimits, deadline: now, now: func() time.Time { return now }}, CodeTimeBudget},
		{"entries", &budget{lim: Limits{Entries: 5, Bytes: 1 << 30, FileBytes: 1 << 20}, deadline: now.Add(time.Hour), now: func() time.Time { return now }}, CodeTooManyEntries},
		{"bytes", &budget{lim: Limits{Entries: 1000, Bytes: 10, FileBytes: 1 << 20}, deadline: now.Add(time.Hour), now: func() time.Time { return now }}, CodeTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCompareFixture(t)
			f.setStage("share/a.txt", "new\n", 0o644)
			f.setLive("share/a.txt", "old\n", 0o644)
			c, err := compareReleases(f.openStage(), f.openLive(), true, tc.b)
			if c != nil {
				t.Fatalf("a list: %v", c.lines())
			}
			wantCompareFailed(t, err, tc.code)
		})
	}
	t.Run("time runs out midway", func(t *testing.T) {
		f := newCompareFixture(t)
		for _, p := range []string{"share/a.txt", "share/b.txt", "share/c.txt"} {
			f.setStage(p, "new\n", 0o644)
			f.setLive(p, "old\n", 0o644)
		}
		calls := 0
		b := &budget{lim: DefaultLimits, deadline: now.Add(time.Hour), now: func() time.Time {
			calls++
			if calls > 40 {
				return now.Add(2 * time.Hour)
			}
			return now
		}}
		c, err := compareReleases(f.openStage(), f.openLive(), true, b)
		if c != nil {
			t.Fatalf("a list: %v", c.lines())
		}
		wantCompareFailed(t, err, CodeTimeBudget)
	})
	t.Run("switcher budget spent", func(t *testing.T) {
		f := newCompareFixture(t)
		c, err := f.compare(false, func(s *Switcher) {
			s.budget = &budget{lim: s.cfg.Limits, deadline: now, now: func() time.Time { return now }}
		})
		if c != nil {
			t.Fatalf("a list: %v", c.lines())
		}
		wantCompareFailed(t, err, CodeTimeBudget)
	})
}

// TestCompareNoCurrent: with no current (a first release) no fixed rule
// explains any path: without a matching second build the comparison fails
// with first-release-needs-builder and gives no list; with one every path of
// the stage is new and expected.
func TestCompareNoCurrent(t *testing.T) {
	f := newCompareFixture(t)
	if err := os.Remove(filepath.Join(f.e.root, BaseDir, "current")); err != nil {
		t.Fatal(err)
	}
	c, err := f.compare(false)
	if c != nil {
		t.Fatalf("a list: %v", c.lines())
	}
	if code, detail := codeOf(err); code != CodeFirstReleaseNeedsBuilder || !strings.Contains(detail, "a first release is only checked by a matching second build") {
		t.Fatalf("error %v, want %s", err, CodeFirstReleaseNeedsBuilder)
	}
	// compareReleases, which compareWithCurrent calls, refuses it too.
	if c, err := compareReleases(f.openStage(), nil, false, &budget{lim: DefaultLimits, deadline: time.Now().Add(time.Hour), now: time.Now}); c != nil || !strings.Contains(fmt.Sprint(err), CodeFirstReleaseNeedsBuilder) {
		t.Fatalf("compareReleases: %v, %v", c, err)
	}

	c = f.mustCompare(true)
	if c.liveID != "" {
		t.Fatalf("live %q", c.liveID)
	}
	want := map[string]bool{}
	filepath.Walk(f.stage, func(p string, info os.FileInfo, err error) error {
		rel, _ := filepath.Rel(f.stage, p)
		switch {
		case err != nil:
			return err
		case rel == "." || rel == SumsFile:
		case info.IsDir():
			want["added folder "+filepath.ToSlash(rel)] = true
		default:
			want["added "+filepath.ToSlash(rel)] = true
		}
		return nil
	})
	wantChanges(t, c, want)
	for _, ch := range c.changes {
		if ch.why != "no live release to compare with; "+explainedWhy {
			t.Errorf("%+v", ch)
		}
	}
	if l := c.lines(); l[0] != "stage: no live release (there is no current): every path of "+rel2+" is new, and explained by a matching second build" ||
		l[len(l)-1] != "stage: every change is explained by a matching second build" {
		t.Errorf("lines %q", l)
	}
	if got := c.counts(); got != "every change is explained by a matching second build ("+strconv.Itoa(len(want))+" changes)" {
		t.Errorf("counts %q", got)
	}
	if err := c.verdict(); err != nil {
		t.Errorf("verdict %v", err)
	}
}

// TestCompareShowWriteFailure: a line of the comparison that cannot be
// written fails it; a comparison written whole returns its verdict: nil
// when every change is expected, compare-failed after the whole list when
// one is not.
func TestCompareShowWriteFailure(t *testing.T) {
	f := newCompareFixture(t)
	c := f.mustCompare(false)
	s := f.e.switcher(func(cfg *Config) { cfg.Out = failWriter{} })
	wantCompareFailed(t, s.showComparison(c), CodeIOError)
	var out bytes.Buffer
	s = f.e.switcher(func(cfg *Config) { cfg.Out = &out })
	if err := s.showComparison(c); err != nil {
		t.Fatal(err)
	}
	if out.String() != strings.Join(c.lines(), "\n")+"\n" {
		t.Errorf("shown %q", out.String())
	}

	f.changeApp()
	c = f.mustCompare(false)
	out.Reset()
	wantNeedsBuilder(t, s.showComparison(c), "changed bin/app")
	if out.String() != strings.Join(c.lines(), "\n")+"\n" {
		t.Errorf("shown %q", out.String())
	}
}

type failWriter struct{}

func (failWriter) Write(p []byte) (int, error) { return 0, errors.New("no space left on device") }

// TestCompareLosesNoChange: with many changes of every kind, each is listed
// once, and the count of unexpected changes is the number of them.
func TestCompareLosesNoChange(t *testing.T) {
	f := newCompareFixture(t)
	f.changeApp()
	want := map[string]bool{
		"changed " + ManifestFile:                true,
		"changed etc/systemd/system/app.service": true,
		"changed bin/app":                        false,
	}
	for i := 0; i < 50; i++ {
		n := strconv.Itoa(100 + i)
		switch i % 5 {
		case 0:
			f.setStage("share/add/"+n, n+"\n", 0o644)
			want["added share/add/"+n] = false
		case 1:
			f.setLive("share/rm/"+n, n+"\n", 0o644)
			want["removed share/rm/"+n] = false
		case 2:
			f.setLive("etc/ch/"+n, "old\n", 0o644)
			f.setStage("etc/ch/"+n, "new\n", 0o644)
			want["changed etc/ch/"+n] = false
		case 3:
			f.setLive("etc/mode/"+n, "same\n", 0o644)
			f.setStage("etc/mode/"+n, "same\n", 0o755)
			want["mode changed etc/mode/"+n] = false
		case 4:
			f.setLive("etc/systemd/system/u"+n+".service", unitOf(rel1), 0o644)
			f.setStage("etc/systemd/system/u"+n+".service", unitOf(rel2), 0o644)
			want["changed etc/systemd/system/u"+n+".service"] = true
		}
	}
	want["added folder share/add"] = false
	want["removed folder share/rm"] = false
	c := f.mustCompare(false)
	wantChanges(t, c, want)
	unexpected := 0
	for _, exp := range want {
		if !exp {
			unexpected++
		}
	}
	if c.unexpected() != unexpected {
		t.Errorf("%d unexpected, want %d", c.unexpected(), unexpected)
	}
}

// TestCompareLongPathsWhole: a path of a release is at most MaxPath (255)
// bytes, more than q's maxField; the list, its last line and the verdict
// show every path whole, never cut, so two paths that differ only past
// their first 200 bytes read as two.
func TestCompareLongPathsWhole(t *testing.T) {
	head := "share/" + strings.Repeat("a", 100) + "/" + strings.Repeat("b", 48) + "/" + strings.Repeat("c", 44)
	one, two := head+strings.Repeat("x", 55), head+strings.Repeat("y", 55)
	for _, p := range []string{one, two} {
		if len(p) != MaxPath || !ValidPath(p) || p[:200] != one[:200] {
			t.Fatalf("the path %q is not a valid path of %d bytes sharing its first 200", p, MaxPath)
		}
	}
	f := newCompareFixture(t)
	f.setStage(two, "two\n", 0o644)
	c := f.mustCompare(false)
	var out bytes.Buffer
	err := f.e.switcher(func(cfg *Config) { cfg.Out = &out }).showComparison(c)
	shown := out.String()
	for _, want := range []string{
		"\n  unexpected  added " + two + "\n",
		"\nstage: 3 changes are not explained by the fixed rules, the first added folder share/" + strings.Repeat("a", 100) + ": they need a matching second build\n",
	} {
		if !strings.Contains(shown, want) {
			t.Errorf("the comparison lacks %q:\n%s", want, shown)
		}
	}
	wantNeedsBuilder(t, err, "added folder share/"+strings.Repeat("a", 100))

	f.setStage(one, "one\n", 0o644)
	f.remove(f.stage, two)
	f.setLive(two, "two\n", 0o644)
	c = f.mustCompare(false)
	out.Reset()
	f.e.switcher(func(cfg *Config) { cfg.Out = &out }).showComparison(c)
	shown = out.String()
	for _, want := range []string{"\n  unexpected  added " + one + "\n", "\n  unexpected  removed " + two + "\n", "\nstage: 2 changes are not explained by the fixed rules, the first added " + one + ": they need a matching second build\n"} {
		if !strings.Contains(shown, want) {
			t.Errorf("the comparison lacks %q:\n%s", want, shown)
		}
	}
	if strings.Contains(shown, "...") {
		t.Errorf("a path is cut:\n%s", shown)
	}
	wantNeedsBuilder(t, c.verdict(), "added "+one)
	if strings.Contains(c.verdict().Error(), "...") {
		t.Errorf("the verdict cuts the path: %v", c.verdict())
	}
}

// TestQWhole: qWhole quotes as q does but never cuts.
func TestQWhole(t *testing.T) {
	long := strings.Repeat("a", 300)
	for in, want := range map[string]string{
		"share/x":       "share/x",
		"":              `""`,
		"a b":           `"a b"`,
		"etc/a\x1b[2Jb": `"etc/a\x1b[2Jb"`,
		long:            long,
		long + "\n":     `"` + long + `\n"`,
	} {
		if got := qWhole(in); got != want {
			t.Errorf("qWhole(%q) = %q, want %q", in, got, want)
		}
	}
	if got := q(long); got != long[:maxField]+"..." {
		t.Errorf("q of a long value: %q", got)
	}
}
