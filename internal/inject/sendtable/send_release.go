//go:build !ataniq_devlaunch

package sendtable

// sendCandidates says that a candidate row counts. It never does in a build
// without the dev launch tag.
const sendCandidates = false
