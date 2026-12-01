package launcher

import "ataniq/internal/buildtags"

// The two modes of a launcher build, hostlayout.Mode's values.
const (
	modeRelease   = "release"
	modeDevLaunch = "devlaunch"
)

// buildRefusal is the rule that decides whether an executable's build is
// refused, a pure function of the launcher's mode and what buildtags.Inspect
// found. It returns the one word that names why ("ataniq_canary",
// "ataniq_ownerchannel", "ataniq_devlaunch", "mark" or "unreadable"), or ""
// when the build is accepted.
//
// In a release launcher any word of Detail refuses: a canary, owner-channel or
// dev launch build, the dev mark, a build whose information cannot be read. In
// a dev launch launcher the dev tag and the mark are the build's own and are
// accepted; a canary or owner-channel tag, and build information that cannot
// be read, still refuse. A mode that is not one of the two is a release.
func buildRefusal(mode string, r buildtags.Result) string {
	if mode != modeDevLaunch {
		return r.Detail()
	}
	for _, tag := range r.Tags {
		if tag != buildtags.TagDevLaunch {
			return tag
		}
	}
	if r.Unreadable {
		return buildtags.DetailUnreadable
	}
	return ""
}
