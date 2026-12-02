//go:build linux && ataniq_devlaunch && (ataniq_canary || ataniq_ownerchannel)

// This file is built only when the dev launch tag is paired with the canary or
// the owner channel tag, which is never allowed: such a build carries the
// waiver and the owner extension together, and a managed process may have
// neither. The package name below differs from the package's own, so the
// folder then holds two packages, which "go build" and "go list -e" refuse.
// The file holds nothing else.
package hostlayout_devlaunch_never_pairs
