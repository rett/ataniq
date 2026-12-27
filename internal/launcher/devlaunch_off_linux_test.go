//go:build linux && !ataniq_devlaunch

package launcher

import (
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/activation"
	"ataniq/internal/launcher/brokerwire"
)

func TestReleaseRefusesHolderBootLimit(t *testing.T) {
	rg := newRig(t)
	line, _ := testRecord(t, recOpts{})
	ok, ref := rg.call(brokerwire.KindStartHolder, &brokerwire.StartHolderRequest{
		Seq: rg.next(), Line: line, HolderSecret: rigSecret, Definition: rigDefinition(), BootLimitNS: 1,
	})
	rg.mustRefuse(ok, ref, brokerwire.CodeMalformed)
	if rg.starts() != 0 {
		t.Fatal("release launcher accepted a dev start")
	}
}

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
	recordings                                   string
}

func profileNames() goldenNames {
	return goldenNames{"ataniq-h01", "ataniq-w01", "ataniq-", "usr/lib/ataniq", "ataniq-holder", "run/ataniq", "run/ataniq-launcher", "etc/ataniq",
		"var/lib/ataniq-recordings"}
}

func TestWaiverUsesOff(t *testing.T) { runSuite(t, "waiver-uses-off") }

func init() {
	// A release launcher keeps no waiver-uses record: a start, a signal and a
	// refused start leave no file of that name in its folders.
	addCase("waiver-uses-off", "NoFileInRelease", func(t *testing.T) {
		rg := newRig(t)
		l := rg.startLead(1, 'a')
		ok, ref := rg.signal(l.line, l.holder, "SIGTERM", l.state)
		rg.mustOK(ok, ref)
		rg.closeLead(l)
		rg.act.set(offState())
		line, _ := testRecord(t, recOpts{epoch: 2, intent: 'b'})
		ok, ref = rg.startHolder(line)
		rg.mustRefuse(ok, ref, brokerwire.CodeActivationOff)
		if rg.srv.uses != nil {
			t.Error("a release server holds a waiver-uses store")
		}
		err := filepath.WalkDir(rg.tree.root, func(p string, d fs.DirEntry, err error) error {
			if err == nil && strings.HasPrefix(d.Name(), "waiver-uses") {
				t.Errorf("a waiver-uses file in a release launcher: %s", p)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	})
}
