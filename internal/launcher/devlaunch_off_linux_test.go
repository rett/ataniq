//go:build linux && !ataniq_devlaunch

package launcher

import (
	"testing"

	"ataniq/internal/activation"
)

// The release half of the profile seam. A release build's record is signed, so
// the fixture is the record the tests have always used, and the seam returns
// exactly what they used before it existed. The dev half is
// devlaunch_linux_test.go.

// fixtureProfile shapes the fixture record for the build's profile: nothing in
// a release build.
func fixtureProfile(*activation.Record) {}

// stateOf is the State the launcher's reader returns for a built fixture: the
// package's own Verify of its three files.
func stateOf(a actFiles) activation.State { return fromFiles(a.file, a.sig, a.pin) }

// flipIndex is the byte of an n-byte record that makeActivation's flip changes:
// the middle one, which breaks the signature and leaves the record readable.
func flipIndex(n int) int { return n / 2 }

// releaseProfileOnly marks a case whose subject a dev build has not (a
// signature, a signer pin, the release layout's record paths): a release build
// runs it.
func releaseProfileOnly(*testing.T, string) {}

// flippedDetail is the start of the detail of a record whose flipped byte the
// reader refuses: the signature fails.
const flippedDetail = "invalid: signature"

// acceptsOwnTag reports whether the launcher of the build accepts an executable
// whose build the word names (buildRefusal's words): no word, in a release
// build.
func acceptsOwnTag(string) bool { return false }

// goldenNames are the names and layout paths (no leading slash) that the
// goldens of the spec hold. A release build writes them as literals, so a change
// of the release table shows up in them; a dev build takes them from its layout.
type goldenNames struct {
	holderUser, workloadUser, slicePrefix        string
	libDir, holderExe, instRun, launcherRun, cfg string
}

func profileNames() goldenNames {
	return goldenNames{"ataniq-h01", "ataniq-w01", "ataniq-", "usr/lib/ataniq", "ataniq-holder", "run/ataniq", "run/ataniq-launcher", "etc/ataniq"}
}
