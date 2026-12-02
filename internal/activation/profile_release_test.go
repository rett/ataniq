//go:build !ataniq_devlaunch

package activation

import (
	"strings"
	"testing"
)

func init() {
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
	})
}
