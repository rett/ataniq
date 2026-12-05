//go:build linux && !ataniq_devlaunch

package main

import (
	"bytes"
	"go/build"
	"path/filepath"
	"strings"
	"testing"
)

// TestNoDevChecksInRelease holds the build without the dev launch tag, the
// release among them: it has none of the dev launch build's checks.
func TestNoDevChecksInRelease(t *testing.T) {
	// No file of this build fills a seam of the release: the package values,
	// read before any fixture empties them, are nil.
	release, proof := managedRelease, proofOpensStart
	t.Run("SeamsAreEmpty", func(t *testing.T) {
		if observeStartRefusal != nil {
			t.Error("the workload refusal reader is installed")
		}
		if selected, err := build.Default.MatchFile(".", "devlaunch_refusal_linux.go"); err != nil || selected {
			t.Errorf("release selection of the workload diagnostic: selected=%v err=%v", selected, err)
		}
		if release != nil || proof != nil {
			t.Errorf("the release seam is set %v, the open rule is set %v", release != nil, proof != nil)
		}
	})
	// devStart writes nothing and reads nothing: over a root that does not
	// exist it returns nil for every line, and entry passes --version to run
	// with no word on its diagnostics.
	t.Run("NoStartLine", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "no-such-root")
		for _, args := range [][]string{{"--version"}, {"--help"}, {}, {managedFlag, launchDirFlag, "/x"}, {"--scratch"}} {
			var diag bytes.Buffer
			if err := devStart(missing, args, &diag); err != nil || diag.Len() != 0 {
				t.Errorf("%q: devStart gave %v and wrote %q", args, err, diag.String())
			}
		}
		var out, diag bytes.Buffer
		made := 0
		code := entry(missing, []string{"--version"}, &diag, func() deps { made++; return deps{stdout: &out, stderr: &out} })
		if code != exitOK || !strings.HasPrefix(out.String(), "ataniq-holder ") || diag.Len() != 0 || made != 1 {
			t.Errorf("entry: exit %d, out %q, diag %q, deps made %d times", code, out.String(), diag.String(), made)
		}
	})
	// The help says what this build does with the managed line: the untagged
	// build checks it and refuses it as not ready, the canary build refuses it
	// before it reads anything; neither has the dev-local release.
	t.Run("HelpSaysWhatThisBuildDoes", func(t *testing.T) {
		var b bytes.Buffer
		if code := run([]string{"--help"}, deps{stderr: &b}); code != exitOK {
			t.Fatalf("exit %d", code)
		}
		help := b.String()
		want, not := []string{"--managed --launch-dir DIR", "managed-not-ready"}, []string{"dev-local", "No build", "Every build"}
		if !managedBuild {
			want, not = []string{"--managed --launch-dir DIR", "managed-tag"}, append(not, "managed-not-ready")
		}
		for _, w := range want {
			if !strings.Contains(help, w) {
				t.Errorf("the help does not say %q", w)
			}
		}
		for _, w := range not {
			if strings.Contains(help, w) {
				t.Errorf("the help says %q", w)
			}
		}
	})
}
