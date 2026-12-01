//go:build linux

package main

// The managed command line of the holder: ataniq-holder --managed --launch-dir
// DIR, the exact line the root launcher builds for a holder unit (the holder
// case of buildSpec in internal/launcher/spec.go). The launch it serves comes
// from the root-written record in DIR, never from a flag.
//
// No build starts a managed lead yet: there is no release path (no release
// descriptor, no signed go, no per-launch secret delivered to a holder). So the
// managed mode ends in a refusal, managed-not-ready, exit 2, in every build. It
// takes no role lock, writes no state file or event log, makes no socket,
// opens no session, runs no sandbox start sequence and executes nothing: no
// code path leads from here to any of those, and the DONE check of the row
// greps this file for them.
//
// A refusal is one line, "ataniq-holder: refused: CODE: reason". The reason
// names the check and the rule, never a path, a file's content, a key or the
// record's line.

import (
	"path"
	"strings"

	"ataniq/internal/hostlayout"
	"ataniq/internal/unitid"
)

// The words of the managed command line and of the folders below the
// instance's run folder. The launcher's own are in internal/launcher/names.go
// and spec.go, and a test reads that source to keep the two in step.
const (
	managedFlag   = "--managed"
	launchDirFlag = "--launch-dir"
	// holderFolder is the folder of the launch folders under
	// <InstanceRun>/<inst16>/.
	holderFolder = "holder"
	// stemPrefix starts the stem of a holder unit's name, which names the
	// launch folder.
	stemPrefix = "ataniq-m2-"
)

// The codes of a managed refusal.
const (
	codeManagedTag   = "managed-tag"
	codeManagedUsage = "managed-usage"
	codeLaunchDir    = "launch-dir"
	codeNotReady     = "managed-not-ready"
)

// managedNotReadyText is the reason of the refusal every build ends in. It is
// one constant so that the dev-local release and the release row find one place
// to change.
const managedNotReadyText = "this build does not start managed leads yet; nothing was started"

// managedTagText is the reason of the refusal of a build with the
// ataniq_canary tag.
const managedTagText = "a build with the tag ataniq_canary never runs managed; nothing was read"

// managedConfig is what the managed command line selects: the launch folder as
// given. It is not yet checked against the host layout.
type managedConfig struct {
	launchDir string
}

// managedDeps are the seams of the managed mode. The zero value is the real
// host. No flag, environment variable or file selects any of them.
type managedDeps struct {
	// root is the prefix joined to every host-layout path; empty is "/". It
	// never comes from the command line.
	root string
}

// managedRefusal is the refusal parse makes of a line that carries --managed:
// the tag refusal and the usage refusal.
type managedRefusal struct{ code, reason string }

func (e managedRefusal) Error() string { return e.code + ": " + e.reason }

// managedFault is the refusal of one check of the managed mode.
type managedFault struct{ code, reason string }

// hasManagedToken reports whether an argument before "--" is the managed flag,
// in any form the flag package would read it: --managed, -managed, or either
// followed by "=".
func hasManagedToken(before []string) bool {
	for _, a := range before {
		switch {
		case a == "--managed", a == "-managed", strings.HasPrefix(a, "--managed="), strings.HasPrefix(a, "-managed="):
			return true
		}
	}
	return false
}

// parseManaged reads a command line that carries a managed token. A build
// that never runs managed refuses it at once, before anything else of the line
// is looked at. Otherwise the line must be exactly --managed, --launch-dir and
// the folder, in that order, as the launcher builds it, with nothing after (no
// "--" and agent command either); the folder itself is checked by the place
// rule, not here.
func parseManaged(before []string, dash bool) (managedConfig, error) {
	if !managedBuild {
		return managedConfig{}, managedRefusal{codeManagedTag, managedTagText}
	}
	if dash || len(before) != 3 || before[0] != managedFlag || before[1] != launchDirFlag {
		return managedConfig{}, managedRefusal{codeManagedUsage, "the managed command line is exactly " + managedFlag + " " + launchDirFlag + " DIR, and nothing else"}
	}
	return managedConfig{launchDir: before[2]}, nil
}

// hostJoin joins the root and host-layout paths, as the launcher's hostJoin
// does.
func hostJoin(root string, elems ...string) string {
	return path.Join(append([]string{root}, elems...)...)
}

// lowerHexN reports n lower-case hex digits.
func lowerHexN(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// launchPlace is a launch folder's name parts: the instance (16 lower hex) and
// the stem of its holder unit's name.
type launchPlace struct{ inst16, stem string }

// placeOf checks the launch folder's place in the host layout, reading
// nothing: dir must be root + InstanceRun + "/" + inst16 + "/holder/" + stem,
// the inst16 of 16 lower-case hex digits and the stem "ataniq-m2-" and 32
// lower-case hex digits, so that stem + "-holder.service" parses as a holder
// unit name.
func placeOf(dir, root string, lay hostlayout.Layout) (launchPlace, *managedFault) {
	bad := func(rule string) (launchPlace, *managedFault) {
		return launchPlace{}, &managedFault{codeLaunchDir, rule}
	}
	if !absPlain(dir) || path.Clean(dir) != dir {
		return bad("the launch folder is not an absolute, clean path of plain text")
	}
	rest, ok := strings.CutPrefix(dir, hostJoin(root, lay.InstanceRun)+"/")
	if !ok {
		return bad("the launch folder is not below the instances' run folder of the host layout")
	}
	parts := strings.Split(rest, "/")
	if len(parts) != 3 || parts[1] != holderFolder {
		return bad("the launch folder is not <instance>/" + holderFolder + "/<unit stem> below the instances' run folder")
	}
	inst16, stem := parts[0], parts[2]
	if !lowerHexN(inst16, 16) {
		return bad("the instance folder is not 16 lower-case hex digits")
	}
	hex, purpose, err := unitid.ParseName(stem + "-holder.service")
	if err != nil || purpose != unitid.Holder || stem != stemPrefix+hex {
		return bad("the launch folder's name is not the stem of a holder unit")
	}
	return launchPlace{inst16: inst16, stem: stem}, nil
}

// runManaged is the managed mode. It returns the exit status, 2, after one
// line on stderr.
func runManaged(m managedConfig, d deps, out holderOut) int {
	refuse := func(code, reason string) int {
		out.line("refused: %s: %s", code, reason)
		return exitRefuse
	}
	if _, bad := placeOf(m.launchDir, d.managed.root, hostlayout.Current()); bad != nil {
		return refuse(bad.code, bad.reason)
	}
	return refuse(codeNotReady, managedNotReadyText)
}
