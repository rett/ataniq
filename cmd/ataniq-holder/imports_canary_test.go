//go:build linux && ataniq_canary

package main

// guardListFlags are the flags of go list for this build: the tag.
var guardListFlags = []string{"-tags", canaryTag}

// canaryRepoDeps are the packages of this repository that canary mode adds to
// the scratch dependencies: the bridge, the screen recorder, the root check and
// the packages of the injection library the bridge needs. The start sequence,
// the packages of the lead sandbox it drives, root's inputs, the starter's
// frames and the hook port with its frames and its filter installer are on the
// untagged list since the managed holder uses them (N7 10.1), and none of them
// is written here again.
var canaryRepoDeps = []string{
	"ataniq/internal/leadholder/injectbridge",
	"ataniq/internal/leadholder/screenrec",
	"ataniq/internal/leadholder/canaryroot",
	// The injection library: the fence (inject), what it reads of a screen
	// (screen, title, idle) and the status protocol (osc7501).
	"ataniq/internal/inject",
	"ataniq/internal/inject/idle",
	"ataniq/internal/inject/osc7501",
	"ataniq/internal/inject/screen",
	"ataniq/internal/inject/title",
	"ataniq/internal/inject/versions",
}

// guardRepoDeps combines the scratch dependencies with the additions for canary mode.
func guardRepoDeps() []string {
	return append(append([]string(nil), scratchRepoDeps...), canaryRepoDeps...)
}
