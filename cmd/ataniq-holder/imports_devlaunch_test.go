//go:build linux && ataniq_devlaunch

package main

// guardListFlags are the flags of go list for this build: the dev launch tag.
var guardListFlags = []string{"-tags", "ataniq_devlaunch"}

// devLaunchRepoDeps are the packages of this repository that the dev launch
// build adds to the release dependencies: the recording code it shares with
// canary mode (record_shared_linux.go), which holds the bridge's status-report
// hook and counters, the screen recorder, and the packages of the injection
// library the bridge needs. The root check of canary mode is not among them.
var devLaunchRepoDeps = []string{
	"ataniq/internal/leadholder/injectbridge",
	"ataniq/internal/leadholder/screenrec",
	// The injection library: the fence (inject), what it reads of a screen
	// (screen, title, idle) and the status protocol (osc7501).
	"ataniq/internal/inject",
	"ataniq/internal/inject/idle",
	"ataniq/internal/inject/osc7501",
	"ataniq/internal/inject/screen",
	"ataniq/internal/inject/title",
	"ataniq/internal/inject/versions",
}

// guardRepoDeps combines the release dependencies with the additions of the
// dev launch build.
func guardRepoDeps() []string {
	return append(append([]string(nil), scratchRepoDeps...), devLaunchRepoDeps...)
}
