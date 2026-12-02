//go:build linux && ataniq_devlaunch

package launcher

import (
	"strings"
	"testing"
	"time"

	"ataniq/internal/activation"
	"ataniq/internal/hostlayout"
)

// The dev half of the profile seam. A dev launch build's record is the
// unsigned waiver: the fixture gets the waiver's five members, and the reader
// of a test decodes it and takes its digest, as the dev profile's reader does
// after its file checks. The release half is devlaunch_off_linux_test.go.

// The fixture's signing window, computed once per test binary so that two
// fixtures of one spec are the same bytes and have one digest. The window is
// an hour behind and six days ahead: inside the profile's seven days.
var (
	fixtureSigned   = time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	fixtureNotAfter = fixtureSigned.Add(6 * 24 * time.Hour)
)

const fixtureTimeLayout = "2006-01-02T15:04:05Z"

// fixtureProfile gives the fixture record the waiver's members. Every check
// this build lacks is listed, so the lists the checks leave empty are empty.
func fixtureProfile(r *activation.Record) {
	r.SignedAt = fixtureSigned.Format(fixtureTimeLayout)
	r.Waiver = activation.Waiver{
		Machine:              hexOf('4', 64),
		NotAfter:             fixtureNotAfter.Format(fixtureTimeLayout),
		Reason:               "launcher test waiver",
		AbsentChecks:         []string{"assertion-10", "g12-go", "pk4-client", "s3-provider-facts", "s6-qualification", "sb2-holder"},
		ProductionPinsSHA256: hexOf('3', 64),
	}
	r.ProfileDigests = nil
	r.ReportDigest = ""
	r.Providers = nil
}

// stateOf is the State the reader of a test returns for a built fixture: the
// record decoded from its bytes, and the digest of those bytes. A record that
// does not decode is an Invalid state.
func stateOf(a actFiles) activation.State {
	rec, err := activation.Decode(a.file)
	if err != nil {
		ae, ok := err.(*activation.Error)
		if !ok {
			ae = &activation.Error{Reason: activation.ReasonInvalid, Detail: err.Error()}
		}
		return activation.State{Status: activation.Invalid, Reason: ae}
	}
	return activation.State{Status: activation.Valid, Verified: &activation.Verified{Record: rec, Digest: activation.Digest(a.file)}}
}

// flipIndex is the byte of the record that makeActivation's flip changes: the
// opening brace. A byte in the middle of an unsigned waiver can change to
// another that still decodes (a hex digit to another hex digit) and then gives
// a valid record with another digest; the first byte never decodes.
func flipIndex(int) int { return 0 }

// releaseProfileOnly skips a case whose subject a dev build has not: a
// signature, a signer pin, a namespace of the record, the release layout's
// record paths, the dev residue refusal (the dev layout's own folder is no
// residue) and the release mode's refusal of the dev tag.
func releaseProfileOnly(t *testing.T, why string) {
	t.Helper()
	t.Skip("release profile only: " + why)
}

// flippedDetail is the start of the detail of a record whose flipped byte the
// reader refuses: the unsigned record does not decode.
const flippedDetail = "invalid: "

// acceptsOwnTag reports whether the launcher of the build accepts an executable
// whose build the word names (buildRefusal's words): the dev tag and the mark
// are a dev launcher's own.
func acceptsOwnTag(word string) bool { return word == "ataniq_devlaunch" || word == "mark" }

// goldenNames are the names and layout paths (no leading slash) that the
// goldens of the spec hold: the dev layout's.
type goldenNames struct {
	holderUser, workloadUser, slicePrefix        string
	libDir, holderExe, instRun, launcherRun, cfg string
}

func profileNames() goldenNames {
	l := hostlayout.Current()
	rel := func(p string) string { return strings.TrimPrefix(p, "/") }
	return goldenNames{l.HolderUserPrefix + "01", l.WorkloadUserPrefix + "01", l.SlicePrefix,
		rel(l.LibDir), l.HolderExe, rel(l.InstanceRun), rel(l.LauncherRun), rel(l.ConfigDir)}
}
