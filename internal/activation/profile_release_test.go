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

	register("RenderBuildsRefusedInRelease", func(t *testing.T) {
		// The render pair is a dev waiver's only: a release record that names
		// either member, or both, is refused as one with an unknown member of
		// builds, and never quotes the value.
		h := strings.Repeat("7", 64)
		for _, members := range [][]string{{"ataniq-render"}, {"ataniq-render-witness"}, {"ataniq-render", "ataniq-render-witness"}} {
			b := mutate(t, func(root any) {
				for _, m := range members {
					set(root, loc{"builds", m}, h, false)
				}
			})
			wantInvalid(t, b, "builds: unknown member", h)
		}
		// The encoder refuses a release record that holds the pair, or one
		// of it, so no release file is ever made with it.
		for _, c := range []struct{ render, witness string }{{h, h}, {h, ""}, {"", h}} {
			r := fixtureRecord()
			r.Builds.Render, r.Builds.RenderWitness = c.render, c.witness
			if _, err := Encode(r); err == nil || !strings.Contains(err.Error(), "builds: the render members are a dev waiver's only") {
				t.Fatalf("Encode with the render pair %q %q: %v", c.render, c.witness, err)
			}
		}
		// The release record has no render hash to check against.
		b := fixtureRecord().Builds
		for _, exe := range []Executable{ExeRender, ExeRenderWitness} {
			wantRefused(t, b.Check(exe, b.Ataniqd), ReasonBuildMismatch)
		}
	})
}
