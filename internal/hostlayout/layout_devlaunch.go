//go:build linux && ataniq_devlaunch

package hostlayout

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"
)

// Mode names the build's layout: "devlaunch" here.
const Mode = "devlaunch"

// Mark is the constant text that marks a dev build in its bytes. No other
// non-test file of the repository may hold it.
const Mark = "ATANIQ-DEVLAUNCH-BUILD-v1"

// Sunset is the date after which every start of a dev build is refused. It is
// 60 days after the merge of the row that added this package. Moving it is a
// reviewed commit with the owner's word.
var Sunset = time.Date(2027, 1, 30, 0, 0, 0, 0, time.UTC)

// dev is the dev column of the table. No path of it equals a production path
// or lies under one, and no name of it is a production name, but the three
// executables every build shares and the one-use unit prefix, which
// internal/unitid derives in every build.
var dev = Layout{
	LibDir:             "/usr/lib/ataniq-devlaunch",
	ConfigDir:          "/etc/ataniq-devlaunch",
	ManagedConfig:      "/etc/ataniq-devlaunch/managed.json",
	RecordPath:         "/etc/ataniq-devlaunch/waiver.json",
	RecordSigPath:      "",
	RecordSignersPath:  "",
	ProductionPinsPath: "/etc/ataniq-devlaunch/production-pins",
	SeatPins:           "/etc/ataniq-devlaunch/seat-pins",
	Desks:              "/etc/ataniq-devlaunch/desks",
	RosterAnchor:       "/etc/ataniq-devlaunch/roster-anchor",
	Ceilings:           "/etc/ataniq-devlaunch/ceilings",
	RosterDeny:         "/etc/ataniq-devlaunch/roster-deny",
	LauncherDigests:    "/etc/ataniq-devlaunch/launcher/digests",
	LauncherInstances:  "/etc/ataniq-devlaunch/launcher/instances",
	LauncherProjects:   "/etc/ataniq-devlaunch/launcher/projects",
	LauncherState:      "/var/lib/ataniq-devlaunch-launcher",
	LauncherRun:        "/run/ataniq-devlaunch-launcher",
	LauncherSock:       "/run/ataniq-devlaunch-launcher-sock",
	HomeGate:           "/run/ataniq-devlaunch-home",
	InstanceRun:        "/run/ataniq-devlaunch-instance",
	DeskState:          "/var/lib/ataniq-devlaunch-desk",
	WitnessGuard:       "/var/lib/ataniq-devlaunch-witness",
	RecordingsDir:      "/var/lib/ataniq-devlaunch-recordings",
	RecordingSwitchDir: "/etc/ataniq-devlaunch/recording",

	RenderStateDir:             "/var/lib/ataniq-devlaunch-render",
	RenderSocketDir:            "/run/ataniq-devlaunch-render",
	RenderOperatorSocketDir:    "/run/ataniq-devlaunch-render-operator",
	RenderWitnessStateDir:      "/var/lib/ataniq-devlaunch-render-witness",
	RenderWitnessSocketDir:     "/run/ataniq-devlaunch-render-witness",
	RenderAnchorRelaySocketDir: "/run/ataniq-devlaunch-render-anchor-relay",
	RenderSignersPath:          "/etc/ataniq-devlaunch/render-signers",
	RenderPacksDir:             "/etc/ataniq-devlaunch/render-packs",
	RenderGatePeersPath:        "/etc/ataniq-devlaunch/render-gate-peers",
	RenderAnchorPinsPath:       "/etc/ataniq-devlaunch/render-anchor-pins",

	SandboxInputs: "/etc/ataniq-devlaunch/sandbox-inputs",
	AgentsDir:     "/usr/lib/ataniq-devlaunch-agents",

	DaemonExe:   "ataniqd-devlaunch",
	HomeExe:     "ataniq-home-devlaunch",
	LauncherExe: "ataniq-launcher-devlaunch",
	HolderExe:   "ataniq-holder-devlaunch",
	WitnessExe:  "ataniq-witness-devlaunch",

	RenderExe:        "ataniq-render-devlaunch",
	RenderWitnessExe: "ataniq-render-witness-devlaunch",

	ProbeExe: "ataniq-probe",
	HookExe:  "ataniq-hook",
	DeskExe:  "ataniq-desk",

	DaemonUser:  "ataniqd-dev",
	HomeUser:    "ataniq-home-dev",
	WitnessUser: "ataniq-witness-dev",

	RenderUser:            "ataniq-render-dev",
	RenderWitnessUser:     "ataniq-render-witness-dev",
	RenderAnchorRelayUser: "ataniq-render-anchor-relay-dev",
	RenderEgressUser:      "ataniq-render-egress-dev",

	HolderUserPrefix:   "ataniq-dev-h",
	WorkloadUserPrefix: "ataniq-dev-w",
	DeskUser:           "ataniq-desk-owner-dev",

	HomeGateGroup: "ataniq-homegate-dev",
	LaunchGroup:   "ataniq-launch-dev",
	DeskGroup:     "ataniq-desk-dev",

	RenderGateGroup: "ataniq-render-gate-dev",

	UnitPrefix:  "ataniq-m2-",
	SlicePrefix: "ataniq-dev-",
	WitnessUnit: "ataniq-dev-witness.service",

	DaemonUnit:     "ataniq-dev-daemon.service",
	HomeUnit:       "ataniq-dev-home.service",
	LauncherUnit:   "ataniq-dev-launcher.service",
	LauncherSocket: "ataniq-dev-launcher.socket",

	RenderUnit:               "ataniq-dev-render.service",
	RenderSocketUnit:         "ataniq-dev-render.socket",
	RenderOperatorSocketUnit: "ataniq-dev-render-operator.socket",
	RenderWitnessUnit:        "ataniq-dev-render-witness.service",
	RenderAnchorRelayUnit:    "ataniq-dev-render-anchor-relay.service",
	RenderEgressUnit:         "ataniq-dev-render-egress.service",
	RenderEgressSocketUnit:   "ataniq-dev-render-egress.socket",
	RenderWitnessSocketUnit:  "ataniq-dev-render-witness.socket",
}

// Current returns the build's table: the dev values.
func Current() Layout { return dev }

// StartLine returns the line a process prints at start: the mode, the build
// mark and the sunset date.
func StartLine() string {
	return "DEV LAUNCH MODE " + Mark + " sunset " + Sunset.Format(time.RFC3339)
}

// The codes of a [Refusal].
const (
	// CodeProductionHost: the host, a key or the executable's own place is
	// production's.
	CodeProductionHost = "production-host"
	// CodeOutsideTrustRoot: the executable is not one of the dev executables in
	// the dev folder.
	CodeOutsideTrustRoot = "outside-dev-trust-root"
	// CodePinsMissing: the production pins file is absent or lists no pin.
	CodePinsMissing = "production-pins-missing"
	// CodePinsInvalid: a line of the pins file or an input fingerprint is
	// malformed.
	CodePinsInvalid = "production-pins-invalid"
	// CodeMachineMismatch: the machine is not the one a waiver names, or it
	// cannot be told.
	CodeMachineMismatch = "machine-mismatch"
	// CodeSunset: the compiled sunset date has passed.
	CodeSunset = "devlaunch-sunset"
)

// Refusal is the error of every check of this file. Code is one of the Code
// constants, Marker names what was found (a production path, relative to the
// root, or the rule), and Detail says more, never the content of a secret.
type Refusal struct {
	Code   string
	Marker string
	Detail string
}

// Error names the code and the marker, and the detail when there is one.
func (r *Refusal) Error() string {
	s := "hostlayout: refused: " + r.Code + ": " + r.Marker
	if r.Detail != "" {
		s += ": " + r.Detail
	}
	return s
}

// rel returns an absolute path without its leading slash, the form a name has
// in an [io/fs.FS].
func rel(p string) string { return strings.TrimPrefix(p, "/") }

// under reports whether p is dir or lies below it, by path component.
func under(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, dir+"/")
}

// absClean reports whether p is an absolute, clean path.
func absClean(p string) bool { return path.IsAbs(p) && path.Clean(p) == p }

// present reports whether name exists in root, a dangling symbolic link
// included. Any error but "does not exist" counts as present, so the check
// fails closed; unreadable then says so.
func present(root fs.FS, name string) (hit bool, unreadable bool) {
	_, err := fs.Lstat(root, name)
	switch {
	case err == nil:
		return true, false
	case errors.Is(err, fs.ErrNotExist):
		return false, false
	}
	return true, true
}

// hasEntry reports whether the folder name holds any entry; an error but
// "does not exist" counts as a hit, like [present].
func hasEntry(root fs.FS, name string) (hit bool, unreadable bool) {
	entries, err := fs.ReadDir(root, name)
	switch {
	case err == nil:
		return len(entries) > 0, false
	case errors.Is(err, fs.ErrNotExist):
		return false, false
	}
	return true, true
}

// CheckHost refuses a host that carries a production marker, read through
// root, and an executable exe that lies under the production folder. The
// markers are, in this order: the authority host's three folders, the
// production activation record, its signature and its signers file, any entry
// of the production launcher instances folder, any entry of the production
// executables folder, the production roster anchor, and the executable's own
// place. A marker is present when [io/fs.Lstat] finds it, a dangling symbolic
// link included. Any other error is a hit with the detail "unreadable". The
// production configuration folder itself is no marker: the desk's own file
// lives there on a dev host.
//
// root must implement [io/fs.ReadLinkFS], as [os.DirFS] does, and exe must be
// absolute and clean; otherwise CheckHost refuses.
func CheckHost(root fs.FS, exe string) error {
	if _, ok := root.(fs.ReadLinkFS); !ok {
		return &Refusal{CodeProductionHost, "root", "the root cannot tell a symbolic link"}
	}
	if !absClean(exe) {
		return &Refusal{CodeProductionHost, "own-path", "not absolute and clean"}
	}

	refuse := func(marker string, unreadable bool) error {
		r := &Refusal{Code: CodeProductionHost, Marker: marker, Detail: "present"}
		if unreadable {
			r.Detail = "unreadable"
		}
		return r
	}
	for _, m := range []struct {
		name   string
		folder bool // any entry is a hit, not the folder itself
	}{
		{"etc/authority-host", false},
		{"opt/authority-host", false},
		{rel(production.WitnessGuard), false},
		{rel(production.RecordPath), false},
		{rel(production.RecordSigPath), false},
		{rel(production.RecordSignersPath), false},
		{rel(production.LauncherInstances), true},
		{rel(production.LibDir), true},
		{rel(production.RosterAnchor), false},
	} {
		check := present
		if m.folder {
			check = hasEntry
		}
		if hit, unreadable := check(root, m.name); hit {
			return refuse(m.name, unreadable)
		}
	}
	if under(exe, production.LibDir) {
		return &Refusal{CodeProductionHost, rel(production.LibDir), "the executable lies under the production folder"}
	}
	return nil
}

// CheckSelf refuses an executable that is not one of the seven dev
// executables, by name, in the dev folder: the daemon, the home, the
// launcher, the holder, the witness, the render broker and the render witness.
// exe must be absolute and clean, its folder exactly the dev LibDir. The read-only commands "waiver-draft" and
// "--version" are exempt from this rule only; [CheckHost] still applies to
// them.
func CheckSelf(exe, command string) error {
	if command == "waiver-draft" || command == "--version" {
		return nil
	}
	names := []string{dev.DaemonExe, dev.HomeExe, dev.LauncherExe, dev.HolderExe, dev.WitnessExe, dev.RenderExe, dev.RenderWitnessExe}
	if !absClean(exe) || path.Dir(exe) != dev.LibDir || !slices.Contains(names, path.Base(exe)) {
		return &Refusal{CodeOutsideTrustRoot, "own-path", "the executable is not a dev executable in " + dev.LibDir}
	}
	return nil
}

// validFingerprint reports whether s is "SHA256:" and 43 characters of
// unpadded standard base64.
func validFingerprint(s string) bool {
	body, ok := strings.CutPrefix(s, "SHA256:")
	if !ok || len(body) != 43 {
		return false
	}
	for _, c := range []byte(body) {
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '+', c == '/':
		default:
			return false
		}
	}
	return true
}

// CheckPins refuses a key whose fingerprint is listed as a production key.
// The list is the dev ProductionPinsPath under root: one fingerprint per line
// ("SHA256:" and 43 base64 characters), blank lines and lines that start with
// "#" skipped. An absent file or a file with no pin is "production-pins-missing":
// the check cannot say a key is not production's. A malformed line, or a
// malformed input fingerprint, is "production-pins-invalid". An input equal to
// a pin is a "production-host" refusal with the marker "production-pins" and
// the fingerprint as its detail. The file's owner and mode are the caller's
// check, not this one's.
func CheckPins(root fs.FS, fingerprints []string) error {
	data, err := fs.ReadFile(root, rel(dev.ProductionPinsPath))
	if err != nil {
		detail := "unreadable"
		if errors.Is(err, fs.ErrNotExist) {
			detail = "absent"
		}
		return &Refusal{CodePinsMissing, "production-pins", detail}
	}
	var pins []string
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !validFingerprint(line) {
			return &Refusal{CodePinsInvalid, "production-pins", "a line is not a fingerprint"}
		}
		pins = append(pins, line)
	}
	if len(pins) == 0 {
		return &Refusal{CodePinsMissing, "production-pins", "no pin"}
	}
	for _, fp := range fingerprints {
		if !validFingerprint(fp) {
			return &Refusal{CodePinsInvalid, "production-pins", "an input is not a fingerprint"}
		}
	}
	for _, fp := range fingerprints {
		if slices.Contains(pins, fp) {
			return &Refusal{CodeProductionHost, "production-pins", fp}
		}
	}
	return nil
}

// machineIDName is the machine's identity file under the root.
const machineIDName = "etc/machine-id"

// MachineHash returns the hash of this machine's identity under root: the
// lower-case hex SHA-256 of "ataniq.devlaunch.machine", a zero byte and the 32
// hex digits of etc/machine-id. The file must be exactly 32 lower-case hex
// digits, optionally followed by one newline, which is not hashed. The raw
// identity is never returned or logged, and no error holds it.
func MachineHash(root fs.FS) (string, error) {
	data, err := fs.ReadFile(root, machineIDName)
	if err != nil {
		return "", &Refusal{CodeMachineMismatch, machineIDName, "unreadable"}
	}
	return MachineHashOf(data)
}

// MachineIDMaxBytes is the longest identity file: 32 hex digits and one
// newline. A caller that reads the file itself reads at most this many bytes
// plus one and hands them to [MachineHashOf] or [CheckMachineBytes].
const MachineIDMaxBytes = 33

// MachineHashOf is [MachineHash] of the bytes of the identity file as the
// caller read them, for a caller that opens the file by a trusted descriptor
// instead of a path: the same rules, so the hash is of exactly those bytes.
func MachineHashOf(data []byte) (string, error) {
	if len(data) > MachineIDMaxBytes {
		return "", &Refusal{CodeMachineMismatch, machineIDName, "malformed"}
	}
	id := strings.TrimSuffix(string(data), "\n")
	if !isLowerHex(id, 32) {
		return "", &Refusal{CodeMachineMismatch, machineIDName, "malformed"}
	}
	sum := sha256.Sum256([]byte("ataniq.devlaunch.machine\x00" + id))
	return hex.EncodeToString(sum[:]), nil
}

// CheckMachine refuses a machine whose [MachineHash] is not want, which must be
// 64 lower-case hex digits. A bad identity file and a bad want are refused
// the same way.
func CheckMachine(root fs.FS, want string) error {
	if !isLowerHex(want, 64) {
		return &Refusal{CodeMachineMismatch, machineIDName, "the expected hash is malformed"}
	}
	data, err := fs.ReadFile(root, machineIDName)
	if err != nil {
		return &Refusal{CodeMachineMismatch, machineIDName, "unreadable"}
	}
	return CheckMachineBytes(data, want)
}

// CheckMachineBytes is [CheckMachine] on the bytes of the identity file as the
// caller read them.
func CheckMachineBytes(data []byte, want string) error {
	if !isLowerHex(want, 64) {
		return &Refusal{CodeMachineMismatch, machineIDName, "the expected hash is malformed"}
	}
	got, err := MachineHashOf(data)
	if err != nil {
		return err
	}
	if got != want {
		return &Refusal{CodeMachineMismatch, machineIDName, "a different machine"}
	}
	return nil
}

// isLowerHex reports whether s is n lower-case hex digits.
func isLowerHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for _, c := range []byte(s) {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// CheckSunset refuses a start at or after [Sunset]. It is for starts only;
// stops of running units still work after the date.
func CheckSunset(now time.Time) error {
	if !now.Before(Sunset) {
		return &Refusal{CodeSunset, "sunset", Sunset.Format(time.RFC3339)}
	}
	return nil
}
