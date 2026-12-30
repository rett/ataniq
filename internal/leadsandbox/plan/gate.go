package plan

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"

	"ataniq/internal/leadsandbox/profile"
)

// The options of the gate (see "The gate" in the package documentation).
const (
	// PassFDsConnect is the pass-through step's option that connects a stream
	// socket through a pinned entry and places it at two numbers:
	// --connect FD,FD2 DEV:INO PATH.
	PassFDsConnect = "--connect"
	// ProbeReleaseFD is the probe's option for its release descriptor.
	ProbeReleaseFD = "--release-fd"
	// ProbeReleaseExpect is the probe's option for the binding it expects of
	// the release frame: EPOCH:INTENT:DIGEST.
	ProbeReleaseExpect = "--release-expect"
	// ProbeStrictDeliveryV2 selects the private delivery exchange before release.
	ProbeStrictDeliveryV2 = "--strict-delivery-v2"
)

// NoteGate is the note of a plan with a gate, in place of the report channel's.
const NoteGate = "gate: the report and the release cross on one connection to the holder's start socket, which the pass-through step makes after every file and walk with --connect, through the entry it pins and only when the entry is the socket of the given device and inode, and places at the report and the release descriptor; the step waits for one admission byte from the holder before it executes anything; the probe inside writes its report line on it and executes the agent only after one release frame bound to this launch's role epoch and intent, this plan's digest and the SHA-256 of its own report line (--release-expect), and closes both descriptors before it does; whether the holder sees end of file once the probe inside closed both descriptors, so that no process of the chain keeps a copy open, is a qualification item that nothing here shows [qualify]"

// Gate is the connection of a managed start: the holder's start socket, which
// the pass-through step connects to, and the binding the probe inside expects
// of the release. A plan with a gate carries no report path: the report and
// the release cross on the one connection.
type Gate struct {
	// Path is the socket's host path, HOOKDIR/start.sock: absolute and clean.
	Path string
	// Dev and Ino are the socket's identity as the starter pinned it; the
	// holder gives the identity of the socket it bound, and the two are the
	// same file. Ino is never 0.
	Dev, Ino uint64
	// ReportFD and ReleaseFD are the numbers the pass-through step places the
	// connected socket at, each from MinReportFD to MaxReportFD, different from
	// each other and from the seccomp descriptor.
	ReportFD, ReleaseFD int
	// RoleEpoch and Intent are the launch's: an epoch of 1 or more and 32
	// lower-case hex digits. With the plan's digest they are the binding the
	// probe inside expects.
	RoleEpoch uint64
	Intent    string
}

// connectArgs are the operands of --connect for the gate: "FD,FD2", "DEV:INO"
// and the path, in decimal with no leading zeros.
func (g *Gate) connectArgs() []string {
	return []string{
		strconv.Itoa(g.ReportFD) + "," + strconv.Itoa(g.ReleaseFD),
		strconv.FormatUint(g.Dev, 10) + ":" + strconv.FormatUint(g.Ino, 10),
		g.Path,
	}
}

// bindingArg is the operand of --release-expect: EPOCH:INTENT:DIGEST, the
// epoch in decimal with no leading zero and the digest the plan's own. It is
// formed here in text; the assert package parses it (a test joins the two).
func (g *Gate) bindingArg(digest string) string {
	return strconv.FormatUint(g.RoleEpoch, 10) + ":" + g.Intent + ":" + digest
}

// check refuses a gate whose fields break the rules of the type, and options
// that give a report channel beside it. The rules of the path are the report
// path's (checkChannelPath) but the rule of the report folder.
func (o Options) checkGate(in profile.Inputs, table []profile.Bind) error {
	g := o.Gate
	switch {
	case o.ReportPath != "":
		return refuse("report path", "is given with a gate: a plan with a gate carries no report path")
	case o.ReportDir != "":
		return refuse("report folder", "is given with a gate: a plan with a gate carries no report path")
	case o.ReportFD != 0:
		return refuse("report descriptor", "%d is given with a gate: the gate's two numbers replace it", o.ReportFD)
	}
	if err := checkPath("gate path", g.Path); err != nil {
		return err
	}
	if g.Ino == 0 {
		return refuse("gate", "the inode of the socket is 0")
	}
	for _, n := range []struct {
		name string
		fd   int
	}{{"gate report descriptor", g.ReportFD}, {"gate release descriptor", g.ReleaseFD}} {
		switch {
		case n.fd < MinReportFD || n.fd > MaxReportFD:
			return refuse(n.name, "%d is outside %d to %d (0 to 2 are the standard streams)", n.fd, MinReportFD, MaxReportFD)
		case in.SeccompEnabled() && n.fd == o.SeccompFD:
			return refuse(n.name, "%d is the seccomp descriptor; they must differ", n.fd)
		}
	}
	if g.ReportFD == g.ReleaseFD {
		return refuse("gate", "the report and the release descriptor are both %d; they must differ", g.ReportFD)
	}
	if g.RoleEpoch == 0 {
		return refuse("gate", "the role epoch is 0; an epoch is 1 or more")
	}
	if !lowerHex(g.Intent, 32) {
		return refuse("gate", "the intent must be 32 lower-case hex digits")
	}
	return checkChannelPath("gate path", g.Path, in, table)
}

// lowerHex says s is exactly n lower-case hex digits.
func lowerHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// ArgvSHA256 is the SHA-256, in lower-case hex, of the arguments, each
// followed by one NUL byte, in order. It is the argv_sha256 that the holder
// and the starter of a managed start put in their frames: two plans built from
// the same inputs and gate give the same value.
func ArgvSHA256(argv []string) string {
	h := sha256.New()
	for _, a := range argv {
		h.Write([]byte(a))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}
