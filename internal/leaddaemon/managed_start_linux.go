package leaddaemon

// This file is the daemon's half of a managed start after the seat's
// decision (N7 section 7). Its codes come first: the dial of D1
// (managed_dial_linux.go) names its failures by them.

// The drive's reason codes (N7 section 7, the ten of its new codes; the
// launcher's codes it passes on; the reason of a released start).
const (
	codeDriveHolderUnreachable = "holder-unreachable"
	codeHolderPeer             = "holder-peer"
	codeSpecMissing            = "spec-missing"
	codeWorkloadSilent         = "workload-silent"
	codeHolderRefused          = "holder-refused"
	codeStartTimeout           = "start-timeout"
	codeReleaseRefused         = "release-refused"
	codeDaemonRestart          = "daemon-restart"
	codeStatusLost             = "status-lost"
	codeRestartClosing         = "restart-closing"
	codePtraceScope            = "ptrace-scope"
	codePtyLost                = "pty-lost"
	codeHolderNotLive          = "holder-not-live"
	codeNotNewest              = "not-newest"
	codeWorkloadSent           = "workload-sent"
	codeDevLocalRelease        = "dev-local-release"
	codeDriveLaunchRefused     = "launch-refused"
	codeDriveStartFailed       = "start-failed"
	codeDriveLaunchUncertain   = "launch-uncertain"
)
