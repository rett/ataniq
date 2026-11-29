package release

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/authorityhost/switcher"
)

// fetchHelperSource is the pull helper in the repository, which every release
// built from deploy/authority-host carries as share/ah-fetch.
const fetchHelperSource = "../../../deploy/authority-host/share/ah-fetch"

// A release built from a tree whose share/ holds the pull helper carries it
// as share/ah-fetch, with the mode the build gives every file outside bin/
// (0644: the owner installs it with install -m 0755), listed in SHA256SUMS
// with its own digest, and ah-release check accepts the release.
func TestBuildShipsFetchHelper(t *testing.T) {
	helper, err := os.ReadFile(fetchHelperSource)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(helper), "#!/bin/sh\n") {
		t.Fatalf("the helper does not start with a #!/bin/sh line: %.20q", helper)
	}
	for _, mode := range []os.FileMode{0o755, 0o700, 0o644} {
		src := staticSrc(t)
		writeTestFile(t, filepath.Join(src, "share/ah-fetch"), string(helper), mode)
		o := testOptions(t, src)
		id, _, err := Build(o)
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(o.Out, id)

		info, err := os.Lstat(filepath.Join(dir, "share/ah-fetch"))
		if err != nil {
			t.Fatal(err)
		}
		if !info.Mode().IsRegular() || info.Mode().Perm() != 0o644 {
			t.Errorf("source mode %v: share/ah-fetch is %v, want a regular file of mode 0644", mode, info.Mode())
		}
		got, err := os.ReadFile(filepath.Join(dir, "share/ah-fetch"))
		if err != nil || string(got) != string(helper) {
			t.Errorf("source mode %v: share/ah-fetch is not the helper (%v)", mode, err)
		}

		sums, err := os.ReadFile(filepath.Join(dir, "SHA256SUMS"))
		if err != nil {
			t.Fatal(err)
		}
		listed, err := switcher.ParseSums(sums)
		if err != nil {
			t.Fatal(err)
		}
		if listed["share/ah-fetch"] != sumOf(helper) {
			t.Errorf("source mode %v: SHA256SUMS lists share/ah-fetch as %q, want %q", mode, listed["share/ah-fetch"], sumOf(helper))
		}

		if findings := Check(dir, noRun); len(findings) != 0 {
			t.Errorf("source mode %v: ah-release check: %s", mode, lines(findings))
		}
	}
}
