//go:build linux && !ataniq_devlaunch

package main

import (
	"bytes"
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
}
