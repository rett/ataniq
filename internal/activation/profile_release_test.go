//go:build !ataniq_devlaunch

package activation

import (
	"crypto/ed25519"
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

	register("RenderBuilds", func(t *testing.T) { checkRenderBuilds(t, fixtureRecord(), fixtureFile(t)) })
	register("SignedRenderBuilds", func(t *testing.T) {
		rec := fixtureRecord()
		rec.Builds.Render = strings.Repeat("7", 64)
		rec.Builds.RenderWitness = strings.Repeat("8", 64)
		file, err := Encode(rec)
		if err != nil {
			t.Fatal(err)
		}
		key := signerKey(t)
		pin := pinFor(key.Public().(ed25519.PublicKey))
		sig := signRecord(t, key, Namespace, file)
		got, err := Verify(file, sig, pin)
		if err != nil || got.Record.Builds != rec.Builds {
			t.Fatalf("signed render builds: %v, %v", got.Record.Builds, err)
		}
		rec.Builds.Render, rec.Builds.RenderWitness = rec.Builds.RenderWitness, rec.Builds.Render
		swapped, err := Encode(rec)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Verify(swapped, sig, pin); err == nil {
			t.Fatal("signature accepted after exchanging the render hashes")
		}
	})
}
