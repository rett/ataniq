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
	f.setLive("etc/systemd/app.service", unitOf(rel1), 0o644)
	f.setStage(ManifestFile, stageManifest(), 0o644)
	f.setStage("etc/systemd/app.service", unitOf(rel2), 0o644)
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

// TestCompareExpectedClasses: MANIFEST with only its id and counter lines
// changed and a unit that differs only by the release id are expected; a
// changed program is listed as changed, unexpected, and never shown.
func TestCompareExpectedClasses(t *testing.T) {
	f := newCompareFixture(t)
	f.changeApp()
	c := f.mustCompare(false)
	if c.liveID != rel1 || c.newID != rel2 {
		t.Fatalf("ids %q %q", c.liveID, c.newID)
	}
	wantChanges(t, c, map[string]bool{
		"changed " + ManifestFile:         true,
		"changed etc/systemd/app.service": true,
		"changed bin/app":                 false,
	})
	if ch := c.find(ManifestFile, false); ch.why != "only its id, counter and commit lines differ" || ch.diff != nil {
		t.Errorf("MANIFEST: %+v", ch)
	}
	if ch := c.find("etc/systemd/app.service", false); ch.why != "only the release id differs" || ch.diff != nil {
		t.Errorf("unit: %+v", ch)
	}
	if ch := c.find("bin/app", false); ch.why != "a program: not shown" || ch.diff != nil {
		t.Errorf("bin/app: %+v", ch)
	}
	if c.unexpected() != 1 {
		t.Errorf("%d unexpected", c.unexpected())
	}
	lines := c.lines()
	for _, want := range []string{
		"stage: changes of " + rel2 + " against the live release " + rel1 + ": 2 expected, 1 unexpected",
		"  expected    changed MANIFEST: only its id, counter and commit lines differ",
		"  unexpected  changed bin/app: a program: not shown",
		"stage: 1 unexpected changes: read each one before signing",
	} {
		found := false
		for _, l := range lines {
			found = found || l == want
		}
		if !found {
			t.Errorf("no line %q", want)
		}
	}
}

// TestCompareBinWithSecondBuilder: with the archive's digest the second
// builder's, every change is expected: a changed, added or removed program,
// a changed, added or removed text file of etc/ or share/, a change of mode
// alone, a MANIFEST and a unit that differ beyond their ids, and a folder
// that became a file. None is shown as a diff, and the comparison says
// that every change is explained by a matching second build. Without it
// the same changes are unexpected.
func TestCompareBinWithSecondBuilder(t *testing.T) {
	f := newCompareFixture(t)
	f.changeApp()
	c := f.mustCompare(true)
	wantChanges(t, c, map[string]bool{
		"changed " + ManifestFile:         true,
		"changed etc/systemd/app.service": true,
		"changed bin/app":                 true,
	})
	if ch := c.find("bin/app", false); ch.why != "the archive's sha256 is the second builder's" {
		t.Errorf("bin/app: %+v", ch)
	}
	if l := c.lines(); l[len(l)-1] != "stage: every change is explained by a matching second build" {
		t.Errorf("last line %q", l[len(l)-1])
	}

	f.setStage("bin/new-tool", "new\n", 0o755)
	f.remove(f.stage, PackageStepProgram)
	f.setStage("etc/added.conf", "a = 1\n", 0o644)
	f.remove(f.stage, StopList)
	f.setLive("share/notes.txt", "old\n", 0o644)
	f.setStage("share/notes.txt", "new\n", 0o644)
	f.setStage(HealthCmd, "health-probe http://127.0.0.1/healthz\n", 0o755)
	f.setStage(ManifestFile, strings.Replace(stageManifest(), "package_snapshot: snap", "package_snapshot: other", 1), 0o644)
	f.setStage("etc/systemd/app.service", unitOf(rel2)+"User=root\n", 0o644)
	f.setLive("share/thing/inner", "in\n", 0o644)
	f.setStage("share/thing", "now a file\n", 0o644)
	all := map[string]bool{
		"changed " + ManifestFile:         true,
		"changed etc/systemd/app.service": true,
		"changed bin/app":                 true,
		"added bin/new-tool":              true,
		"removed " + PackageStepProgram:   true,
		"added etc/added.conf":            true,
		"removed " + StopList:             true,
		"changed share/notes.txt":         true,
		"mode changed " + HealthCmd:       true,
		"removed folder share/thing":      true,
		"removed share/thing/inner":       true,
		"added share/thing":               true,
	}
	c = f.mustCompare(true)
	wantChanges(t, c, all)
	for _, ch := range c.changes {
		if ch.diff != nil || !strings.Contains(ch.why, "the archive's sha256 is the second builder's") && ch.path != ManifestFile {
			t.Errorf("%s: %+v", ch.path, ch)
		}
	}
	if ch := c.find("bin/new-tool", false); ch.why != "executable; the archive's sha256 is the second builder's" {
		t.Errorf("bin/new-tool: %+v", ch)
	}
	if c.unexpected() != 0 || !c.explained {
		t.Errorf("%d unexpected, explained %v", c.unexpected(), c.explained)
	}
	if got := c.counts(); got != "every change is explained by a matching second build (12 changes, none shown as a diff)" {
		t.Errorf("counts %q", got)
	}

	c = f.mustCompare(false)
	for k := range all {
		all[k] = false
	}
	all["changed etc/systemd/app.service"] = false
	wantChanges(t, c, all)
	if c.explained || c.unexpected() != len(all) {
		t.Errorf("without the second build: %d unexpected, explained %v", c.unexpected(), c.explained)
	}
}

// TestCompareSecondBuilderPastEveryBound: with a matching second build a
// share/ file rewritten past every bound of a diff (more cells, lines and
// bytes than a diff may hold, and a copy over maxShownFile) is expected and
// shown without a diff; without it the same release fails compare-failed.
func TestCompareSecondBuilderPastEveryBound(t *testing.T) {
	f := newCompareFixture(t)
	var live, staged strings.Builder
	for i := 0; i < 1100; i++ {
		live.WriteString("a" + strconv.Itoa(i) + "\n")
		staged.WriteString("b" + strconv.Itoa(i) + strings.Repeat("x", maxLine) + "\n")
	}
	f.setLive("share/ah-fetch", live.String(), 0o644)
	f.setStage("share/ah-fetch", staged.String(), 0o644)
	f.setStage("share/huge.txt", strings.Repeat("x\n", maxShownFile), 0o644)
	c := f.mustCompare(true)
	for _, p := range []string{"share/ah-fetch", "share/huge.txt"} {
		if ch := c.find(p, false); ch == nil || !ch.expected || ch.diff != nil || ch.why != explainedWhy {
			t.Errorf("%s: %+v", p, ch)
		}
	}
	_, err := f.compare(false)
	wantNotShownWhole(t, err, "share/ah-fetch")
}

// TestCompareModeOnly: a file whose bytes are the same and whose execute
// bits are not is an unexpected change, also of a unit or a program with the
// second builder's match; with its bytes changed too it is still one
// change, unexpected, shown as a diff.
func TestCompareModeOnly(t *testing.T) {
	f := newCompareFixture(t)
	f.setStage(HealthCmd, "health-probe http://127.0.0.1/healthz\n", 0o755)
	f.setStage("etc/systemd/app.service", unitOf(rel2), 0o755)
	f.setStage(NoAICheckProgram, "#!/bin/sh\nexit 0\n", 0o644)
	f.setStage(ReloadList, "reload-units\nreload-more\n", 0o755)
	c := f.mustCompare(false)
	wantChanges(t, c, map[string]bool{
		"changed " + ManifestFile:          true,
		"mode changed " + HealthCmd:        false,
		"mode changed " + NoAICheckProgram: false,
		"changed etc/systemd/app.service":  false,
		"changed " + ReloadList:            false,
	})
	if ch := c.find(HealthCmd, false); ch.mode != "not executable -> executable" || ch.diff != nil {
		t.Errorf("health: %+v", ch)
	}
	if ch := c.find(NoAICheckProgram, false); ch.mode != "executable -> not executable" {
		t.Errorf("noaicheck: %+v", ch)
	}
	if ch := c.find("etc/systemd/app.service", false); ch.mode == "" || ch.why != "" {
		t.Errorf("unit: %+v", ch)
	}
	ch := c.find(ReloadList, false)
	if ch.describe() != "changed share/reload.list: and its mode, not executable -> executable" || !strings.Contains(strings.Join(ch.diff, "\n"), "\n+reload-more") {
		t.Errorf("reload list: %q %q", ch.describe(), ch.diff)
	}
}

// TestCompareAddedAndRemoved: every added and removed file and folder is an
// unexpected change, and a text file outside bin/ (etc/, share/ or lib/) is
// shown whole as a diff against nothing.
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
		"changed " + ManifestFile:         true,
		"changed etc/systemd/app.service": true,
		"added etc/added.conf":            false,
		"added folder lib":                false,
		"added lib/extra":                 false,
		"added folder share/empty":        false,
		"removed " + StopList:             false,
		"removed folder share/old":        false,
		"removed share/old/notes.txt":     false,
	})
	if ch := c.find("etc/added.conf", false); strings.Join(ch.diff, "\n") != "--- live/etc/added.conf\n+++ new/etc/added.conf\n@@ -0,0 +1,1 @@\n+a = 1" {
		t.Errorf("added diff %q", ch.diff)
	}
	if ch := c.find(StopList, false); strings.Join(ch.diff, "\n") != "--- live/share/stop.list\n+++ new/share/stop.list\n@@ -1,1 +0,0 @@\n-stop-app" {
		t.Errorf("removed diff %q", ch.diff)
	}
	if ch := c.find("lib/extra", false); strings.Join(ch.diff, "\n") != "--- live/lib/extra\n+++ new/lib/extra\n@@ -0,0 +1,1 @@\n+x" {
		t.Errorf("a file outside etc/ and share/ is not shown: %q", ch.diff)
	}
}

// TestCompareFolderBecomesFile: a path that is a folder in one release and
// a file in the other is both a removed and an added change.
func TestCompareFolderBecomesFile(t *testing.T) {
	f := newCompareFixture(t)
	f.setLive("share/thing/inner", "in\n", 0o644)
	f.setStage("share/thing", "now a file\n", 0o644)
	c := f.mustCompare(false)
	wantChanges(t, c, map[string]bool{
		"changed " + ManifestFile:         true,
		"changed etc/systemd/app.service": true,
		"removed folder share/thing":      false,
		"added share/thing":               false,
		"removed share/thing/inner":       false,
	})
}

// TestCompareUnitDiffersBeyondID: a unit that differs in more than the
// release id is unexpected and shown as a diff; so is one whose live copy
// does not name the live release where the new one names the stage's.
func TestCompareUnitDiffersBeyondID(t *testing.T) {
	f := newCompareFixture(t)
	f.setStage("etc/systemd/app.service", unitOf(rel2)+"User=root\n", 0o644)
	f.setStage("etc/systemd/other.service", "[Service]\nExecStart=/opt/authority-host/releases/"+rel2+"/bin/app\n", 0o644)
	f.setLive("etc/systemd/other.service", "[Service]\nExecStart=/opt/authority-host/releases/0000-0000000/bin/app\n", 0o644)
	c := f.mustCompare(false)
	wantChanges(t, c, map[string]bool{
		"changed " + ManifestFile:           true,
		"changed etc/systemd/app.service":   false,
		"changed etc/systemd/other.service": false,
	})
	want := "--- live/etc/systemd/app.service\n+++ new/etc/systemd/app.service\n@@ -1,2 +1,3 @@\n [Service]\n" +
		"-ExecStart=/opt/authority-host/releases/" + rel1 + "/bin/app --release " + rel1 + "\n" +
		"+ExecStart=/opt/authority-host/releases/" + rel2 + "/bin/app --release " + rel2 + "\n" +
		"+User=root"
	if got := strings.Join(c.find("etc/systemd/app.service", false).diff, "\n"); got != want {
		t.Errorf("diff\n%s\nwant\n%s", got, want)
	}
}

// TestCompareManifestBeyondIDCounter: a MANIFEST that differs in any line
// but its id, counter and commit, or whose id, counter or commit lines do
// not name the two releases, or whose lines moved, is unexpected and shown
// as a diff.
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
			if len(ch.diff) < 4 || ch.diff[0] != "--- live/MANIFEST" {
				t.Errorf("no diff: %q", ch.diff)
			}
			if c.unexpected() != 1 {
				t.Errorf("%d unexpected", c.unexpected())
			}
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
		if ch == nil || !ch.expected || ch.why != "only its id, counter and commit lines differ" || ch.diff != nil {
			t.Fatalf("MANIFEST: %+v", ch)
		}
		if c.unexpected() != 0 {
			t.Errorf("%d unexpected", c.unexpected())
		}
	})
	t.Run("live value of another release", func(t *testing.T) {
		f := newCompareFixture(t)
		f.setLive(ManifestFile, strings.Replace(liveManifest, "commit: aaaaaaa0123456789", "commit: ddddddd0123456789", 1), 0o644)
		f.setStage(ManifestFile, newCommit, 0o644)
		c := f.mustCompare(false)
		ch := c.find(ManifestFile, false)
		if ch == nil || ch.expected || ch.kind != changeChanged || len(ch.diff) < 4 {
			t.Fatalf("MANIFEST: %+v", ch)
		}
		if c.unexpected() != 1 {
			t.Errorf("%d unexpected", c.unexpected())
		}
	})
}

// TestCompareDiffEscapesControlBytes: every line of a diff and of the list
// is escaped: a tab and a backslash in a shown file, and a planted name of
// the live release with a terminal's escape.
func TestCompareDiffEscapesControlBytes(t *testing.T) {
	f := newCompareFixture(t)
	f.setLive("share/table.txt", "a\tb\n", 0o644)
	f.setStage("share/table.txt", "a\tc \\ d\n", 0o644)
	f.setLive("etc/a\x1b[2Jb", "x\n", 0o644)
	c := f.mustCompare(false)
	noRawBytes(t, c)
	want := "--- live/share/table.txt\n+++ new/share/table.txt\n@@ -1,1 +1,1 @@\n-a\\x09b\n+a\\x09c \\x5c d"
	if got := strings.Join(c.find("share/table.txt", false).diff, "\n"); got != want {
		t.Errorf("diff\n%s\nwant\n%s", got, want)
	}
	ch := c.find("etc/a\x1b[2Jb", false)
	if ch == nil || ch.expected || ch.diff[0] != `--- live/"etc/a\x1b[2Jb"` {
		t.Fatalf("planted name: %+v", ch)
	}
	if got := ch.describe(); got != `removed "etc/a\x1b[2Jb"` {
		t.Errorf("planted name described as %q", got)
	}
}

// TestCompareNotTextFails: an added or changed file outside bin/ whose
// old or new copy holds any byte but printable ASCII, tab and newline (a
// carriage return of a command list, a terminal's escape, a byte above
// 0x7e, a NUL; in etc/, share/ or any other path) cannot be shown as text,
// so the comparison fails with compare-failed naming the path, the copy,
// the byte and its line, and gives no list. With the second builder's
// matching digest every change is expected and nothing fails; a program of
// bin/ is listed without a diff either way; and a removed file with such a
// byte is listed as holding bytes that are not shown.
func TestCompareNotTextFails(t *testing.T) {
	for _, tc := range []struct {
		name, path string
		live, cur  string // "" when that release does not hold the file
		want       string
	}{
		{"a command list with carriage returns", ReloadList, "/usr/bin/true\n", "/usr/bin/true\r\n/usr/bin/planted\r\n", "its new copy holds the byte 0x0d on line 1"},
		{"a terminal's escape", "etc/banner", "hello world\n", "hello \x1b]0;owned\x07 world\n", "its new copy holds the byte 0x1b on line 1"},
		{"a byte above 0x7e in the live copy", "share/msg", "plain\ncaf\xc3\xa9\n", "cafe\n", "its live copy holds the byte 0xc3 on line 2"},
		{"an added file with a carriage return", "share/crlf", "", "line\r\n", "its new copy holds the byte 0x0d on line 1"},
		{"an added file of another top folder", "lib/hook.sh", "", "#!/bin/sh\n\x00planted\n", "its new copy holds the byte 0x00 on line 2"},
		{"a changed file of another top folder", "lib/data", "a\n", "a\n\x80\n", "its new copy holds the byte 0x80 on line 2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCompareFixture(t)
			if tc.live != "" {
				f.setLive(tc.path, tc.live, 0o644)
			}
			f.setStage(tc.path, tc.cur, 0o644)
			c, err := f.compare(false)
			if c != nil {
				t.Fatalf("a list: %v", c.lines())
			}
			wantNotShownWhole(t, err, tc.path, "cannot be made: the file cannot be shown as text, "+tc.want, "only a program of bin/ may change without a diff")
			for _, never := range []string{"owned", "planted", "caf"} {
				if strings.Contains(err.Error(), never) {
					t.Errorf("a byte of the file is shown: %v", err)
				}
			}

			c = f.mustCompare(true)
			noRawBytes(t, c)
			if ch := c.find(tc.path, false); ch == nil || !ch.expected || ch.diff != nil {
				t.Errorf("with a matching build: %+v", ch)
			}
		})
	}
	t.Run("a program and a removed file", func(t *testing.T) {
		f := newCompareFixture(t)
		f.setStage("bin/app", "\x7fELF\x00\x01 of "+rel2, 0o755)
		f.setLive("share/old.bin", "\x00\x01\x02\n", 0o644)
		c := f.mustCompare(false)
		noRawBytes(t, c)
		if ch := c.find("bin/app", false); ch == nil || ch.expected || ch.diff != nil || ch.why != "a program: not shown" {
			t.Errorf("bin/app: %+v", ch)
		}
		if ch := c.find("share/old.bin", false); ch == nil || ch.expected || ch.kind != changeRemoved || ch.diff != nil || !strings.HasSuffix(ch.describe(), ": holds bytes that are not shown") {
			t.Errorf("share/old.bin: %+v", ch)
		}
	})
}

// TestCompareOtherTopFolderShown: an unexpected text file outside bin/,
// etc/, share/ and MANIFEST is shown as a diff like one of share/.
func TestCompareOtherTopFolderShown(t *testing.T) {
	f := newCompareFixture(t)
	f.setStage("lib/hook.sh", "#!/bin/sh\n/usr/bin/planted --now\n", 0o644)
	c := f.mustCompare(false)
	ch := c.find("lib/hook.sh", false)
	want := "--- live/lib/hook.sh\n+++ new/lib/hook.sh\n@@ -0,0 +1,2 @@\n+#!/bin/sh\n+/usr/bin/planted --now"
	if ch == nil || ch.expected || strings.Join(ch.diff, "\n") != want {
		t.Fatalf("lib/hook.sh: %+v", ch)
	}
	if c.find("lib", true) == nil {
		t.Errorf("the added folder lib is not listed")
	}
}

// TestCompareReadFailure: a file that cannot be read, or that is no longer
// the file its sums list, or a tree that no longer holds what its sums
// list, fails the comparison: there is no list.
func TestCompareReadFailure(t *testing.T) {
	t.Run("unreadable", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root reads a file of mode 0")
		}
		f := newCompareFixture(t)
		f.setStage("share/new.txt", "new\n", 0o644)
		f.setLive("share/new.txt", "old\n", 0o644)
		c, err := f.compareStageOpenFirst(func() { os.Chmod(filepath.Join(f.stage, "share/new.txt"), 0) })
		if c != nil {
			t.Fatalf("a list: %v", c.lines())
		}
		wantCompareFailed(t, err, CodeReadFailed)
	})
	t.Run("changed since verified", func(t *testing.T) {
		f := newCompareFixture(t)
		f.setStage("share/new.txt", "new\n", 0o644)
		f.setLive("share/new.txt", "old\n", 0o644)
		c, err := f.compareStageOpenFirst(func() {
			f.e.write(filepath.Join(f.stage, "share/new.txt"), "NEW\n", 0o644)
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

// TestCompareNoCurrent: with no current (a first release) there is no live
// release to show a change against: without a matching second build the
// comparison fails with first-release-needs-builder and gives no list; with
// one every path of the stage is new and expected, and nothing is shown of
// it.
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
		if ch.diff != nil || ch.why != "no live release to compare with; "+explainedWhy {
			t.Errorf("%+v", ch)
		}
	}
	if l := c.lines(); l[0] != "stage: no live release (there is no current): every path of "+rel2+" is new, and explained by a matching second build" ||
		l[len(l)-1] != "stage: every change is explained by a matching second build" {
		t.Errorf("lines %q", l)
	}
	if got := c.counts(); got != "every change is explained by a matching second build ("+strconv.Itoa(len(want))+" changes, none shown as a diff)" {
		t.Errorf("counts %q", got)
	}
}

// TestCompareShowWriteFailure: a line of the comparison that cannot be
// written fails it.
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
}

type failWriter struct{}

func (failWriter) Write(p []byte) (int, error) { return 0, errors.New("no space left on device") }

// wantNotShownWhole fails the test unless err is the compare-failed of a
// diff of p that passes a bound, naming the path and every word of bound.
func wantNotShownWhole(t *testing.T, err error, p string, bound ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("the comparison passed")
	}
	code, detail := codeOf(err)
	if code != CodeCompareFailed {
		t.Fatalf("code %s, want %s: %v", code, CodeCompareFailed, err)
	}
	for _, want := range append([]string{"cannot be shown whole, so nothing may be signed: the diff of " + p + " "}, bound...) {
		if !strings.Contains(detail, want) {
			t.Errorf("detail %q lacks %q", detail, want)
		}
	}
	if strings.Count(err.Error(), CodeCompareFailed) != 1 {
		t.Errorf("the code is repeated: %v", err)
	}
}

// numbered is n lines "line I", each as long as width (at least).
func numbered(n, width int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		l := "line " + strconv.Itoa(i)
		if len(l) < width {
			l += strings.Repeat("x", width-len(l))
		}
		b.WriteString(l + "\n")
	}
	return b.String()
}

// TestCompareDiffBounds: a diff is shown whole or the comparison fails with
// compare-failed, naming the path and the bound it would pass: a copy over
// maxShownFile, a diff over maxDiffCells, over maxDiffLines or maxDiffBytes
// of one file, or past maxShownDiffLines of the comparison. Up to each
// bound the diff is shown whole, and nothing is ever cut.
func TestCompareDiffBounds(t *testing.T) {
	// Each added file's diff is its lines and the two header lines and the
	// hunk line.
	const extra = 3
	t.Run("a file at the bounds is shown whole", func(t *testing.T) {
		f := newCompareFixture(t)
		f.setStage("share/long.txt", numbered(maxDiffLines-extra, 0), 0o644)
		f.setStage("share/wide.txt", numbered(maxDiffBytes/maxLine-extra, maxLine-1), 0o644)
		c := f.mustCompare(false)
		noRawBytes(t, c)
		if ch := c.find("share/long.txt", false); ch == nil || len(ch.diff) != maxDiffLines || ch.why != "" {
			t.Errorf("long: %+v", ch)
		}
		if ch := c.find("share/wide.txt", false); ch == nil || len(ch.diff) != maxDiffBytes/maxLine {
			t.Errorf("wide: %+v", ch)
		}
		for _, l := range c.lines() {
			if strings.Contains(l, "not shown") {
				t.Errorf("a line says something is not shown: %q", l)
			}
		}
	})
	t.Run("lines of one file", func(t *testing.T) {
		f := newCompareFixture(t)
		f.setStage("share/long.txt", numbered(maxDiffLines-extra+1, 0), 0o644)
		_, err := f.compare(false)
		wantNotShownWhole(t, err, "share/long.txt", strconv.Itoa(maxDiffLines+1)+" lines", "more than the "+strconv.Itoa(maxDiffLines)+" of one file's diff")
	})
	t.Run("bytes of one file", func(t *testing.T) {
		f := newCompareFixture(t)
		f.setStage("share/wide.txt", numbered(maxDiffBytes/maxLine+1, maxLine-1), 0o644)
		_, err := f.compare(false)
		wantNotShownWhole(t, err, "share/wide.txt", "bytes, more than the "+strconv.Itoa(maxDiffBytes)+" of one file's diff")
	})
	t.Run("lines of the comparison", func(t *testing.T) {
		f := newCompareFixture(t)
		n := maxShownDiffLines/maxDiffLines + 1
		for i := 0; i < n; i++ {
			f.setStage("share/many/"+strconv.Itoa(1000+i), numbered(maxDiffLines-extra, 0), 0o644)
		}
		_, err := f.compare(false)
		wantNotShownWhole(t, err, "share/many/"+strconv.Itoa(1000+n-1), "past the "+strconv.Itoa(maxShownDiffLines)+" diff lines of one comparison", "("+strconv.Itoa(maxShownDiffLines)+" shown before it)")
	})
	t.Run("a copy over the file bound", func(t *testing.T) {
		f := newCompareFixture(t)
		f.setLive("share/huge.txt", "small\n", 0o644)
		f.setStage("share/huge.txt", strings.Repeat("x\n", maxShownFile), 0o644)
		_, err := f.compare(false)
		wantNotShownWhole(t, err, "share/huge.txt", "larger than "+strconv.Itoa(maxShownFile)+" bytes")
	})
	t.Run("a live copy over the file bound", func(t *testing.T) {
		f := newCompareFixture(t)
		f.setLive("etc/huge.conf", strings.Repeat("x\n", maxShownFile), 0o644)
		_, err := f.compare(false)
		wantNotShownWhole(t, err, "etc/huge.conf", "larger than "+strconv.Itoa(maxShownFile)+" bytes")
	})
	t.Run("a line over the line bound", func(t *testing.T) {
		f := newCompareFixture(t)
		f.setLive("etc/app.conf", "a\nb\n", 0o644)
		f.setStage("etc/app.conf", "a\n"+strings.Repeat("y", maxLine)+"\n", 0o644)
		_, err := f.compare(false)
		wantNotShownWhole(t, err, "etc/app.conf", "holds 1 lines longer than the "+strconv.Itoa(maxLine)+" bytes a diff line shows")
	})
	t.Run("a tab makes a line longer once escaped", func(t *testing.T) {
		f := newCompareFixture(t)
		f.setStage("share/tabs.txt", strings.Repeat("\t", maxLine/4+1)+"\n", 0o644)
		_, err := f.compare(false)
		wantNotShownWhole(t, err, "share/tabs.txt", "longer than the "+strconv.Itoa(maxLine)+" bytes")
	})
	t.Run("the cells of a diff", func(t *testing.T) {
		// The sign-off review's case: a shipped helper replaced by as many lines, none
		// in common, short enough to pass the file bound.
		f := newCompareFixture(t)
		var live, staged strings.Builder
		for i := 0; i < 1100; i++ {
			live.WriteString("a" + strconv.Itoa(i) + "\n")
			staged.WriteString("b" + strconv.Itoa(i) + "\n")
		}
		f.setLive("share/ah-fetch", live.String(), 0o644)
		f.setStage("share/ah-fetch", staged.String(), 0o644)
		_, err := f.compare(false)
		wantNotShownWhole(t, err, "share/ah-fetch", "more than "+strconv.Itoa(maxDiffCells)+" cells")
	})
}

// TestCompareUnifiedDiff: the hunks of a diff, with their context, a
// missing last newline, and two changes far apart.
func TestCompareUnifiedDiff(t *testing.T) {
	var a, b []string
	for i := 1; i <= 20; i++ {
		a = append(a, "l"+strconv.Itoa(i)+"\n")
		b = append(b, "l"+strconv.Itoa(i)+"\n")
	}
	b[1] = "two\n"
	b = append(b[:15], b[16:]...)
	b[len(b)-1] = "end"
	got, long, ok := unifiedDiff("f", a, b)
	if !ok || long != 0 {
		t.Fatal("too large")
	}
	want := []string{
		"--- live/f", "+++ new/f",
		"@@ -1,5 +1,5 @@", " l1", "-l2", "+two", " l3", " l4", " l5",
		"@@ -13,8 +13,7 @@", " l13", " l14", " l15", "-l16", " l17", " l18", " l19", "-l20", "+end", `\ No newline at end of file`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("diff\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if _, _, ok := unifiedDiff("f", []string{"same\n"}, []string{"same\n"}); !ok {
		t.Error("no diff of equal files")
	}
	big := make([]string, 2000)
	other := make([]string, 2000)
	for i := range big {
		big[i], other[i] = "a"+strconv.Itoa(i)+"\n", "b"+strconv.Itoa(i)+"\n"
	}
	if _, _, ok := unifiedDiff("f", big, other); ok {
		t.Error("a diff over maxDiffCells was made")
	}
}

// TestCompareLosesNoChange: with many changes of every kind, each is listed
// once, and the count of unexpected changes is the number of them.
func TestCompareLosesNoChange(t *testing.T) {
	f := newCompareFixture(t)
	f.changeApp()
	want := map[string]bool{
		"changed " + ManifestFile:         true,
		"changed etc/systemd/app.service": true,
		"changed bin/app":                 false,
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
			f.setLive("etc/systemd/u"+n+".service", unitOf(rel1), 0o644)
			f.setStage("etc/systemd/u"+n+".service", unitOf(rel2), 0o644)
			want["changed etc/systemd/u"+n+".service"] = true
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
// bytes, more than q's maxField; the list and the diff headers show every
// path whole, never cut, so two paths that differ only past their first
// 200 bytes read as two. A failure of the comparison names its path whole.
func TestCompareLongPathsWhole(t *testing.T) {
	head := "share/" + strings.Repeat("a", 100) + "/" + strings.Repeat("b", 48) + "/" + strings.Repeat("c", 44)
	one, two := head+strings.Repeat("x", 55), head+strings.Repeat("y", 55)
	for _, p := range []string{one, two} {
		if len(p) != MaxPath || !ValidPath(p) || p[:200] != one[:200] {
			t.Fatalf("the path %q is not a valid path of %d bytes sharing its first 200", p, MaxPath)
		}
	}
	f := newCompareFixture(t)
	f.setStage(one, "one\n", 0o644)
	f.setStage(two, "two\n", 0o644)
	c := f.mustCompare(false)
	var out bytes.Buffer
	if err := f.e.switcher(func(cfg *Config) { cfg.Out = &out }).showComparison(c); err != nil {
		t.Fatal(err)
	}
	shown := out.String()
	for p, content := range map[string]string{one: "one", two: "two"} {
		for _, want := range []string{
			"\n  unexpected  added " + p + "\n",
			"\n      --- live/" + p + "\n      +++ new/" + p + "\n      @@ -0,0 +1,1 @@\n      +" + content + "\n",
		} {
			if !strings.Contains(shown, want) {
				t.Errorf("the comparison lacks %q:\n%s", want, shown)
			}
		}
	}
	if strings.Contains(shown, "...") {
		t.Errorf("a path is cut:\n%s", shown)
	}

	f.setStage(two, "two\r\n", 0o644)
	_, err := f.compare(false)
	wantNotShownWhole(t, err, two, "cannot be shown as text")
	if strings.Contains(err.Error(), "...") {
		t.Errorf("the failure cuts the path: %v", err)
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
