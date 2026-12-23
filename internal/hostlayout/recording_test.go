package hostlayout

import (
	"path"
	"strings"
	"testing"
)

// recordingUnder reports whether p is dir or lies below it, by path component.
func recordingUnder(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, dir+"/")
}

// recordingProblems says what is wrong with the two folders of the recordings
// in a table. The recordings folder is lasting (directly in /var/lib, not in a
// run folder in memory), and it is apart from every other path of the table: no
// launch, state, configuration or trust-root folder holds it and it holds none,
// so a folder bound for another reason never reaches it. The switch folder is
// root's configuration: below ConfigDir, and apart from every other path of the
// table but ConfigDir.
func recordingProblems(l Layout) []string {
	var out []string
	rec, sw := l.RecordingsDir, l.RecordingSwitchDir
	for _, f := range []struct{ name, v string }{{"RecordingsDir", rec}, {"RecordingSwitchDir", sw}} {
		if f.v == "" || !path.IsAbs(f.v) || path.Clean(f.v) != f.v {
			out = append(out, f.name+" "+f.v+" is not an absolute, clean path")
		}
	}
	if path.Dir(rec) != "/var/lib" {
		out = append(out, "RecordingsDir "+rec+" is not a folder directly in /var/lib")
	}
	if sw == l.ConfigDir || !recordingUnder(sw, l.ConfigDir) {
		out = append(out, "RecordingSwitchDir "+sw+" is not below ConfigDir "+l.ConfigDir)
	}
	if recordingUnder(rec, sw) || recordingUnder(sw, rec) {
		out = append(out, "RecordingsDir and RecordingSwitchDir are equal or one is below the other")
	}
	for name, v := range stringFields(l) {
		if !strings.HasPrefix(v, "/") {
			continue
		}
		if name != "RecordingsDir" && (recordingUnder(v, rec) || recordingUnder(rec, v)) {
			out = append(out, "RecordingsDir "+rec+" and "+name+" "+v+" are equal or one is below the other")
		}
		if name != "RecordingSwitchDir" && name != "ConfigDir" && (recordingUnder(v, sw) || recordingUnder(sw, v)) {
			out = append(out, "RecordingSwitchDir "+sw+" and "+name+" "+v+" are equal or one is below the other")
		}
	}
	return out
}

// TestRecordingFolders holds the two folders of the recordings to their place
// (recordingProblems), in the build's table and in the production table, which
// every build holds. The file has no build constraint, so it runs in the
// release build and in the dev build alike, and the dev build's table is held
// too.
func TestRecordingFolders(t *testing.T) {
	for _, c := range []struct {
		name string
		l    Layout
	}{{"Current", Current()}, {"Production", production}} {
		t.Run(c.name, func(t *testing.T) {
			for _, p := range recordingProblems(c.l) {
				t.Error(p)
			}
		})
	}

	// The rule is not dead: each wrong place is caught.
	t.Run("RuleCatchesWrongPlaces", func(t *testing.T) {
		if !recordingUnder("/var/lib/a/b", "/var/lib/a") || recordingUnder("/var/lib/ab", "/var/lib/a") {
			t.Fatal("recordingUnder does not compare by path component")
		}
		for name, edit := range map[string]func(l *Layout){
			"RecordingsInLauncherState": func(l *Layout) { l.RecordingsDir = "/var/lib/ataniq-launcher" },
			"RecordingsAboveDeskState":  func(l *Layout) { l.RecordingsDir = "/var/lib" },
			"RecordingsInARunFolder":    func(l *Layout) { l.RecordingsDir = "/run/ataniq-recordings" },
			"RecordingsInConfigDir":     func(l *Layout) { l.RecordingsDir = l.ConfigDir + "/recordings" },
			"RecordingsNotClean":        func(l *Layout) { l.RecordingsDir = "/var/lib/ataniq-recordings/" },
			"SwitchOutsideConfigDir":    func(l *Layout) { l.RecordingSwitchDir = "/etc/ataniq-recording" },
			"SwitchIsConfigDir":         func(l *Layout) { l.RecordingSwitchDir = l.ConfigDir },
			"SwitchInSandboxInputs":     func(l *Layout) { l.RecordingSwitchDir = l.SandboxInputs + "/recording" },
			"SwitchEmpty":               func(l *Layout) { l.RecordingSwitchDir = "" },
		} {
			l := production
			edit(&l)
			if len(recordingProblems(l)) == 0 {
				t.Errorf("%s: no problem found", name)
			}
		}
	})
}
