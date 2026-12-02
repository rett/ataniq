//go:build linux && ataniq_canary

package main

// guardListFlags are the flags of go list for this build: the tag.
var guardListFlags = []string{"-tags", canaryTag}

// canaryRepoDeps are the packages of this repository that canary mode adds to
// the scratch dependencies: the start sequence, the bridge, the screen recorder,
// the root check, the packages of the lead sandbox the start
// sequence drives, the packages of the injection library the bridge needs, and
// the hook port with its frames and its filter installer.
var canaryRepoDeps = []string{
	"ataniq/internal/leadholder/sandboxstart",
	"ataniq/internal/leadholder/injectbridge",
	"ataniq/internal/leadholder/screenrec",
	"ataniq/internal/leadholder/canaryroot",
	"ataniq/internal/leadsandbox/profile",
	"ataniq/internal/leadsandbox/plan",
	"ataniq/internal/leadsandbox/mountpoints",
	"ataniq/internal/leadsandbox/assert",
	"ataniq/internal/leadsandbox/safefile",
	"ataniq/internal/leadsandbox/sandboxnet",
	// The injection library: the fence (inject), what it reads of a screen
	// (screen, title, idle) and the status protocol (osc7501).
	"ataniq/internal/inject",
	"ataniq/internal/inject/idle",
	"ataniq/internal/inject/osc7501",
	"ataniq/internal/inject/screen",
	"ataniq/internal/inject/title",
	"ataniq/internal/inject/versions",
	// The hook port (canary_hookport_linux.go): the port, the frames of the
	// hook helper it reads, and the installer of the holder's filter.
	"ataniq/internal/leadholder/hookport",
	"ataniq/internal/agentsession/hookwire",
	"ataniq/internal/sandboxfilter",
	// The start sequence's managed files read root's provisioning file.
	"ataniq/internal/managedprovision",
	// The start sequence's managed files speak the starter's frames.
	"ataniq/internal/leadsandbox/startwire",
}

// guardRepoDeps combines the scratch dependencies with the additions for canary mode.
func guardRepoDeps() []string {
	return append(append([]string(nil), scratchRepoDeps...), canaryRepoDeps...)
}
