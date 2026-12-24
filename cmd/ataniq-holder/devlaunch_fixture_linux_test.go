//go:build linux && ataniq_devlaunch

package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"ataniq/internal/activation"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/managedprovision"
)

// The managed fixture's activation record in a dev launch build: the dev
// waiver, which has no signature (owner ruling Q2 (b)), lists every check this
// build lacks and pins no profile digest while s6-qualification is listed. Its
// release counterpart is devlaunch_off_fixture_linux_test.go.

// fixtureSigned says the fixture's record is signed and can pin profile
// digests: a waiver is neither.
const fixtureSigned = false

// fixtureAbsentChecks are the checks the fixture's waiver lists, sorted: every
// check of the dev profile, as its golden lists them.
var fixtureAbsentChecks = []string{"assertion-10", "g12-go", "pk4-client", "s3-provider-facts", "s6-qualification", "sb2-holder"}

// profileRecord sets the waiver's members, each an obvious test value, and
// empties the lists the waiver's absent checks leave empty.
func profileRecord(r *activation.Record) {
	r.Waiver = activation.Waiver{
		Machine: hexOf('4', 64), NotAfter: "2026-12-05T00:00:00Z",
		Reason:       "obvious test reason: the holder fixture's waiver",
		AbsentChecks: slices.Clone(fixtureAbsentChecks), ProductionPinsSHA256: hexOf('3', 64),
	}
	r.ProfileDigests, r.Providers, r.ReportDigest = []string{}, []activation.Provider{}, ""
}

// verifyRecord is the build's reader of the fixture's file, without the
// reader's file rules (the fixture's activation seam stands in for
// activation.Load in both builds): the file is decoded by the dev profile's
// rules, and no signature is verified.
func verifyRecord(file []byte, _ string, _ []byte) (activation.Verified, error) {
	rec, err := activation.Decode(file)
	if err != nil {
		return activation.Verified{}, err
	}
	return activation.Verified{Record: rec, Digest: activation.Digest(file)}, nil
}

// unverifiable makes the spec's record one the reader refuses: the encoded
// waiver's one phase member set to 3, which the dev profile refuses (it takes 1
// or 2). A flipped byte is not used: a JSON file with one byte changed can
// still decode.
func unverifiable(s *actSpec) {
	s.editFile = func(b []byte) []byte {
		return bytes.Replace(b, []byte(`"phase":1`), []byte(`"phase":3`), 1)
	}
}

// TestDevManagedFixture holds the dev launch build's fixture record.
func TestDevManagedFixture(t *testing.T) {
	t.Run("WaiverListsEveryAbsentCheck", func(t *testing.T) {
		raw, err := os.ReadFile(filepath.Join("..", "..", "internal", "activation", "testdata", "waiver.json"))
		if err != nil {
			t.Fatal(err)
		}
		golden, err := activation.Decode(raw)
		if err != nil {
			t.Fatal(err)
		}
		f := newMFix(t)
		if f.act == nil || f.act.Status != activation.Valid || f.act.Verified == nil {
			t.Fatalf("the fixture's state is %+v, want valid", f.act)
		}
		got := f.act.Verified.Record.Waiver.AbsentChecks
		if !slices.Equal(got, golden.Waiver.AbsentChecks) || !slices.Equal(got, fixtureAbsentChecks) {
			t.Errorf("the fixture's waiver lists %v, the golden %v", got, golden.Waiver.AbsentChecks)
		}
	})
	t.Run("ProfileDigestNotPinnedWhileS6Absent", func(t *testing.T) {
		f := newMFix(t)
		rec := f.act.Verified.Record
		if !slices.Contains(rec.Waiver.AbsentChecks, "s6-qualification") || len(rec.ProfileDigests) != 0 {
			t.Fatalf("the fixture's waiver lists %v and pins %v", rec.Waiver.AbsentChecks, rec.ProfileDigests)
		}
		// The inputs' profile digest is the fixture's or another: the checks
		// pass either way, and the run ends at the empty seam.
		for _, digest := range []string{hexOf('6', 64), hexOf('7', 64)} {
			f.writeInputs(func(_ map[string]any, m *managedprovision.Managed) { m.ProfileDigest = digest })
			f.approveInputs()
			if out := f.refusedWith(codeNotReady, f.lineArgs()...); out != f.notReady() {
				t.Errorf("inputs with profile digest %s: stderr %q, want %q", digest[:4], out, f.notReady())
			}
		}
	})
	t.Run("UnverifiableIsInvalid", func(t *testing.T) {
		f := newMFix(t)
		f.installActivation(actSpec{unverifiable: true})
		if f.act.Status != activation.Invalid || f.act.Verified != nil {
			t.Errorf("the state of an unverifiable waiver is %+v, want invalid", f.act)
		}
		f.expect(codeActivationInvalid, "invalid")
	})
}

// TestDevManagedWaiverPhase holds the dev holder's reading of the waiver's
// phase: a waiver of phase 1 or 2 goes on to the end of the checks, and one of
// any other phase is refused as invalid before them.
func TestDevManagedWaiverPhase(t *testing.T) {
	for _, phase := range []int{1, 2} {
		t.Run(fmt.Sprintf("phase %d reaches not-ready", phase), func(t *testing.T) {
			f := newMFix(t)
			digest := f.installActivation(actSpec{mutate: func(r *activation.Record) { r.Phase = phase }})
			if f.act.Status != activation.Valid || f.act.Verified.Record.Phase != phase {
				t.Fatalf("the fixture's state is %+v, want a valid waiver of phase %d", f.act, phase)
			}
			f.line = f.seal(func(r *launchrec.Record) { r.ActivationDigest = digest }, testHomeKey())
			f.writeRecord(f.line)
			if out := f.refusedWith(codeNotReady, f.lineArgs()...); out != f.notReady() {
				t.Errorf("stderr %q, want %q", out, f.notReady())
			}
		})
	}
	for _, phase := range []string{"0", "3", "4"} {
		t.Run("phase "+phase+" is invalid", func(t *testing.T) {
			f := newMFix(t)
			f.installActivation(actSpec{editFile: func(b []byte) []byte {
				if n := bytes.Count(b, []byte(`"phase":1`)); n != 1 {
					t.Fatalf("the encoded waiver has %d phase members, want 1", n)
				}
				return bytes.Replace(b, []byte(`"phase":1`), []byte(`"phase":`+phase), 1)
			}})
			if f.act.Status != activation.Invalid || f.act.Verified != nil {
				t.Fatalf("the state of a waiver of phase %s is %+v, want invalid", phase, f.act)
			}
			f.expect(codeActivationInvalid, "invalid")
		})
	}
}
