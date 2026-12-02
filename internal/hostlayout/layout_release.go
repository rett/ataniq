//go:build !ataniq_devlaunch

package hostlayout

// Mode names the build's layout: "release" here.
const Mode = "release"

// Current returns the build's table: the production values.
func Current() Layout { return production }

// StartLine returns the line a process prints at start to mark a dev build:
// empty in a release build.
func StartLine() string { return "" }
