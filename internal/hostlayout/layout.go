package hostlayout

import (
	"errors"
	"fmt"
	"strings"
)

// ErrInvalid is wrapped by the refusal of a helper argument.
var ErrInvalid = errors.New("hostlayout: invalid argument")

// Layout is the table of fixed names of one build. Every path field is
// absolute and clean, or empty where the build has no such file. The names of
// executables are file names inside LibDir. The user and group names are
// account names; a holder or workload account is the prefix and two digits.
type Layout struct {
	// LibDir is the root-owned folder of the pinned executables, the trust
	// root of the build.
	LibDir string
	// ConfigDir is the folder of the host's managed configuration files.
	ConfigDir string

	// ManagedConfig is the managed configuration file.
	ManagedConfig string
	// RecordPath is the activation record (the waiver in a dev build).
	RecordPath string
	// RecordSigPath is the record's signature; empty where the record has none.
	RecordSigPath string
	// RecordSignersPath is the record's signers file; empty where the record
	// has none.
	RecordSignersPath string
	// ProductionPinsPath lists the fingerprints of production keys; empty in a
	// build that has no such list.
	ProductionPinsPath string

	// SeatPins is the file of the seat's key pins.
	SeatPins string
	// Desks is the desk register.
	Desks string
	// RosterAnchor is the host's roster anchor.
	RosterAnchor string
	// Ceilings is the file of the host's ceilings.
	Ceilings string
	// RosterDeny is the roster's deny list.
	RosterDeny string

	// LauncherDigests is the file of the launcher's pinned digests.
	LauncherDigests string
	// LauncherInstances is the folder of the launcher's instances.
	LauncherInstances string
	// LauncherProjects is the file of the launcher's projects.
	LauncherProjects string
	// LauncherState is the launcher's state folder.
	LauncherState string
	// LauncherRun is the launcher's run folder.
	LauncherRun string
	// LauncherSock is the folder of the launcher's socket.
	LauncherSock string

	// HomeGate is the run folder of the home gate.
	HomeGate string
	// InstanceRun is the run folder of the instances.
	InstanceRun string
	// DeskState is the desk's state folder.
	DeskState string
	// WitnessGuard is the witness's guard folder.
	WitnessGuard string

	// RecordingsDir is the lasting folder of the managed leads' screen
	// recordings, with one folder per project below it. It lies outside every
	// launch folder, workspace and configuration folder, and no other folder
	// of the layout lies in it. No bind of a managed start may reach it: the
	// managed holder gives it to the sandbox start as a holder path
	// (sandboxstart HolderConfig.RecordingsDir), and the launcher's workload
	// vector names it to the probe (--recordings, WorkloadConfig.RecordingsDir).
	RecordingsDir string
	// RecordingSwitchDir is the root-owned folder of the recording switch,
	// with one file per project, below ConfigDir.
	RecordingSwitchDir string

	// RenderStateDir is the render broker's state folder.
	RenderStateDir string
	// RenderSocketDir is the folder of the render broker's socket.
	RenderSocketDir string
	// RenderOperatorSocketDir is the folder of the render broker's operator
	// socket, root's alone: the socket in it admits root, and the broker
	// takes it from the system manager and checks it by its path.
	RenderOperatorSocketDir string
	// RenderWitnessStateDir is the folder where the render witness keeps the generation counter.
	RenderWitnessStateDir string
	// RenderWitnessSocketDir is the folder of the render witness's socket.
	RenderWitnessSocketDir string
	// RenderAnchorRelaySocketDir contains the broker-facing anchor relay socket.
	RenderAnchorRelaySocketDir string
	// RenderAnchorPinsPath is the root-owned configuration for the anchor peer.
	RenderAnchorPinsPath string
	// RenderAnchorRelayUser owns the relay's TLS identity and Unix listener.
	RenderAnchorRelayUser string
	// RenderAnchorRelayUnit is the relay's service unit.
	RenderAnchorRelayUnit string
	// RenderEgressUser is the account of the managed leads' egress proxy.
	RenderEgressUser string
	// RenderEgressUnit is the egress proxy's service unit.
	RenderEgressUnit string
	// RenderEgressSocketUnit is the egress proxy's socket unit, which listens
	// on the host's loopback.
	RenderEgressSocketUnit string
	// RenderSignersPath is the signers file for owner-signed render budgets.
	RenderSignersPath string
	// RenderPacksDir is the root-owned folder of the render broker's
	// installed packs: the hosts a job may reach and the pricing rules. The
	// owner installs each pack there by hand as root; the broker only reads it.
	RenderPacksDir string
	// RenderGatePeersPath is the root-owned file of the render broker's gate
	// peers: the users, control groups, projects and roles its gate socket
	// admits. The owner writes it by hand as root; the broker only reads it.
	RenderGatePeersPath string

	// SandboxInputs is the root-owned folder of the managed inputs: one folder
	// per project, holding <layout role>.json, .lock, .provisioned and .d/; it
	// lies under ConfigDir.
	SandboxInputs string
	// AgentsDir is the root-owned folder of agent installs, outside the trust
	// root: never LibDir or below it.
	AgentsDir string

	// DaemonExe, HomeExe, LauncherExe, HolderExe and WitnessExe are the file
	// names of executables renamed in a dev build.
	DaemonExe   string
	HomeExe     string
	LauncherExe string
	HolderExe   string
	WitnessExe  string

	// RenderExe is the file name of the render broker executable.
	RenderExe string
	// RenderWitnessExe is the file name of the render witness executable.
	RenderWitnessExe string

	// ProbeExe, HookExe and DeskExe are the executables every build shares.
	ProbeExe string
	HookExe  string
	DeskExe  string

	// DaemonUser, HomeUser and WitnessUser are the service accounts.
	DaemonUser  string
	HomeUser    string
	WitnessUser string

	// RenderUser is the render broker's service account.
	RenderUser string
	// RenderWitnessUser is the render witness's service account.
	RenderWitnessUser string

	// HolderUserPrefix and WorkloadUserPrefix start the per-lead accounts.
	HolderUserPrefix   string
	WorkloadUserPrefix string
	// DeskUser is the desk's owner account.
	DeskUser string

	// HomeGateGroup, LaunchGroup and DeskGroup are the access groups.
	HomeGateGroup string
	LaunchGroup   string
	DeskGroup     string
	// RenderGateGroup is the group that may connect to the render broker's
	// socket.
	RenderGateGroup string

	// UnitPrefix starts the name of every one-use unit.
	UnitPrefix string
	// SlicePrefix starts the name of a slice: SlicePrefix, the sixteen hex
	// digits of an instance, and ".slice".
	SlicePrefix string
	// WitnessUnit is the witness's unit name.
	WitnessUnit string
	// DaemonUnit is the daemon's service unit.
	DaemonUnit string
	// HomeUnit is the home's service unit.
	HomeUnit string
	// LauncherUnit is the root launcher's service unit.
	LauncherUnit string
	// LauncherSocket is the socket unit that activates LauncherUnit.
	LauncherSocket string

	// RenderUnit is the render broker's service unit.
	RenderUnit string
	// RenderSocketUnit is the socket unit that activates RenderUnit.
	RenderSocketUnit string
	// RenderOperatorSocketUnit is the socket unit of the render broker's
	// operator socket, whose service is RenderUnit.
	RenderOperatorSocketUnit string
	// RenderWitnessUnit is the render witness's service unit.
	RenderWitnessUnit string
	// RenderWitnessSocketUnit is the socket unit that activates RenderWitnessUnit.
	RenderWitnessSocketUnit string
}

// HolderUser returns the holder account of lead number n, 1 to 99: the holder
// prefix and two digits.
func (l Layout) HolderUser(n int) (string, error) {
	return numbered(l.HolderUserPrefix, n)
}

// WorkloadUser returns the workload account of lead number n, 1 to 99: the
// workload prefix and two digits.
func (l Layout) WorkloadUser(n int) (string, error) {
	return numbered(l.WorkloadUserPrefix, n)
}

func numbered(prefix string, n int) (string, error) {
	if n < 1 || n > 99 {
		return "", fmt.Errorf("%w: account number %d is not in 1 to 99", ErrInvalid, n)
	}
	return fmt.Sprintf("%s%02d", prefix, n), nil
}

// Slice returns the slice name of an instance: SlicePrefix, inst16 and
// ".slice". inst16 must be sixteen lower-case hex digits.
func (l Layout) Slice(inst16 string) (string, error) {
	if err := checkInstance(inst16); err != nil {
		return "", err
	}
	return l.SlicePrefix + inst16 + ".slice", nil
}

// AdminSocket returns the path of an instance's root admin socket:
// InstanceRun, inst16 and "admin.sock". inst16 must be sixteen lower-case hex
// digits, the first sixteen of the instance's authority.
func (l Layout) AdminSocket(inst16 string) (string, error) {
	if err := checkInstance(inst16); err != nil {
		return "", err
	}
	return l.InstanceRun + "/" + inst16 + "/admin.sock", nil
}

// checkInstance refuses an instance that is not sixteen lower-case hex
// digits.
func checkInstance(inst16 string) error {
	if len(inst16) != 16 || strings.Trim(inst16, "0123456789abcdef") != "" {
		return fmt.Errorf("%w: an instance is sixteen lower-case hex digits", ErrInvalid)
	}
	return nil
}
