//go:build linux && ataniq_devlaunch

package sendtable

import "ataniq/internal/hostlayout"

// sendCandidates says that a candidate row counts. It does in this build, the
// dev launch build, whose layout mode is "devlaunch".
const sendCandidates = hostlayout.Mode == "devlaunch"
