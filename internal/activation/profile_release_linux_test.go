//go:build !ataniq_devlaunch

package activation

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The reader's tests of the release profile are Linux only, as the reader is:
// loadAt, installTree and ownerIsMe are in files with a Linux suffix. The
// decoder's own test of the release profile is in profile_release_test.go.

// SignedRenderReader supplies the external self-check test with the real
// loader under a private root owned by the test user.
func SignedRenderReader(t *testing.T, render, witness string, sign bool) func() State {
	t.Helper()
	base := installTree(t)
	rec := fixtureRecord()
	rec.Builds.Render, rec.Builds.RenderWitness = render, witness
	file, err := Encode(rec)
	if err != nil {
		t.Fatal(err)
	}
	put(t, base, recordRel, file)
	// Without a new signature the fixture still signs the original six hashes.
	if sign {
		put(t, base, sigRel, []byte(signRecord(t, signerKey(t), Namespace, file)))
	}
	return func() State { return load(base, ownerIsMe) }
}

func init() {
	register("ReleaseReadsNoClock", func(t *testing.T) {
		noClock := func() time.Time {
			t.Fatal("the release reader read the clock")
			return time.Time{}
		}
		st := loadAt(installTree(t), ownerIsMe, noClock)
		wantState(t, st, Valid, "")
		if st.Verified.Digest != goldenDigest {
			t.Fatalf("digest %s", st.Verified.Digest)
		}
		base := installTree(t)
		if err := os.Remove(filepath.Join(base, recordRel)); err != nil {
			t.Fatal(err)
		}
		wantState(t, loadAt(base, ownerIsMe, noClock), Off, ReasonAbsent)
	})

	register("DevTreeIsNoReleaseRecord", func(t *testing.T) {
		// The release reader looks at no dev path: a tree that holds only a dev
		// waiver, its pins file and a machine ID is not an installed record.
		base := t.TempDir()
		for rel, fixture := range map[string]string{
			"etc/ataniq-devlaunch/waiver.json":     "waiver.json",
			"etc/ataniq-devlaunch/production-pins": "production-pins",
		} {
			if err := os.MkdirAll(filepath.Join(base, filepath.Dir(rel)), 0o755); err != nil {
				t.Fatal(err)
			}
			put(t, base, rel, readFixture(t, fixture))
		}
		put(t, base, "etc/machine-id", []byte(waiverMachineID+"\n"))
		for _, d := range []string{"", "etc", "etc/ataniq-devlaunch"} {
			if err := os.Chmod(filepath.Join(base, d), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		before := listing(t, base)
		wantState(t, load(base, ownerIsMe), Off, ReasonAbsent)
		if got := listing(t, base); strings.Join(got, "\n") != strings.Join(before, "\n") {
			t.Fatal("the tree changed")
		}
	})
}
