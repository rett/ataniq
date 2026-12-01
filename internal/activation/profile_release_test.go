//go:build !ataniq_devlaunch

package activation

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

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

	register("DevRecordRefusedInRelease", func(t *testing.T) {
		waiver := readFixture(t, "waiver.json")
		// The release decoder refuses the dev waiver, for a member the release
		// record needs that it lacks, or one it does not have: the first names
		// a member of the schema, the second only the object that holds it.
		_, err := Decode(waiver)
		e, ok := err.(*Error)
		if !ok || e.Reason != ReasonInvalid {
			t.Fatalf("the release decoder gave %v for a dev waiver", err)
		}
		if !strings.HasSuffix(e.Detail, ": missing member") && !strings.HasSuffix(e.Detail, ": unknown member") && !strings.Contains(e.Detail, "format") {
			t.Fatalf("reason %q is neither a missing member, an unknown member nor the format", e.Detail)
		}
		if strings.Contains(e.Detail, "absent_checks") || strings.Contains(e.Detail, "production_pins_sha256") {
			t.Fatalf("reason %q names a member of the waiver, which the release schema does not have", e.Detail)
		}
		// The release digest of the same bytes is not the dev digest.
		if d := Digest(waiver); d == waiverGoldenDigest {
			t.Fatal("the release digest of the waiver is its dev digest")
		}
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
