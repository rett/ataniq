package systemdmgr

import (
	"net/netip"
	"os"
	"strings"
	"testing"

	"ataniq/internal/hostlayout"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// The fixtures of the bound-spec goldens: one lead and one coordinator under
// it, each with a holder and a workload, built as the launcher builds them.
// Every fixed host path, account and slice comes from the build's layout, every
// unit name from internal/unitid. No private name appears here.
const (
	fixInst16      = "0123456789abcdef"
	fixIncarnation = "00112233445566778899aabbccddeeff"
	fixLeadIntent  = "89abcdef0123456789abcdef01234567"
	fixCoordIntent = "fedcba9876543210fedcba9876543210"
	fixWorkDir     = "/srv/demo"
	fixAccountNo   = 1
)

// fixLimits are the limits of every fixture spec.
var fixLimits = leadunit.Limits{MemoryMax: 1 << 30, SwapMax: 0, TasksMax: 512}

// boundFix is the four bound specs, their names and the layout they were
// built from.
type boundFix struct {
	l    hostlayout.Layout
	user struct{ holder, workload string }
	slc  string

	leadHolder, leadWorkload, coordHolder, coordWorkload leadunit.Spec
}

// fixTuple returns the lead's tuple (parent false) or the coordinator's.
func fixTuple(coordinator bool) unitid.Tuple {
	t := unitid.Tuple{
		Authority:   strings.Repeat("0123456789abcdef", 4),
		Incarnation: fixIncarnation,
		Role:        "demo/lead",
		Launch:      unitid.Launch{Epoch: 3, Intent: fixLeadIntent},
	}
	if coordinator {
		t.Role = "demo/coord/fix"
		t.Launch = unitid.Launch{Epoch: 2, Intent: fixCoordIntent}
		t.Parent = &unitid.Launch{Epoch: 3, Intent: fixLeadIntent}
	}
	return t
}

// fixPipe returns the read end of a pipe, closed with the test.
func fixPipe(t *testing.T) *os.File {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(); w.Close() })
	return r
}

func fixName(t *testing.T, tuple unitid.Tuple, p unitid.Purpose) string {
	t.Helper()
	n, err := tuple.UnitName(p)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func newBoundFix(t *testing.T) *boundFix {
	t.Helper()
	f := &boundFix{l: hostlayout.Current()}
	var err error
	if f.user.holder, err = f.l.HolderUser(fixAccountNo); err != nil {
		t.Fatal(err)
	}
	if f.user.workload, err = f.l.WorkloadUser(fixAccountNo); err != nil {
		t.Fatal(err)
	}
	if f.slc, err = f.l.Slice(fixInst16); err != nil {
		t.Fatal(err)
	}
	lead, coord := fixTuple(false), fixTuple(true)
	leadHolder := fixName(t, lead, unitid.Holder)
	coordHolder := fixName(t, coord, unitid.Holder)
	f.leadHolder = f.holder(t, lead, "")
	f.leadWorkload = f.workload(t, lead, leadHolder)
	f.coordHolder = f.holder(t, coord, leadHolder)
	f.coordWorkload = f.workload(t, coord, coordHolder)
	return f
}

// stem returns the 32 hex digits of a unit name.
func fixStem(t *testing.T, unit string) string {
	t.Helper()
	stem, _, err := unitid.ParseName(unit)
	if err != nil {
		t.Fatal(err)
	}
	return stem
}

func (f *boundFix) common(t *testing.T, tuple unitid.Tuple, p unitid.Purpose, parent string) leadunit.Spec {
	t.Helper()
	unit := fixName(t, tuple, p)
	limits := fixLimits
	return leadunit.Spec{
		Unit:    unit,
		Epoch:   tuple.Launch.Epoch,
		Intent:  tuple.Launch.Intent,
		Env:     []string{"LANG=C", "PATH=/usr/bin:/bin"},
		Parent:  parent,
		Limits:  &limits,
		Bound:   &leadunit.Bound{Tuple: tuple, Purpose: p},
		Slice:   f.slc,
		GoFile:  f.l.LauncherRun + "/go/" + unit,
		WorkDir: fixWorkDir,
	}
}

func (f *boundFix) holder(t *testing.T, tuple unitid.Tuple, parent string) leadunit.Spec {
	t.Helper()
	s := f.common(t, tuple, unitid.Holder, parent)
	dir := f.l.InstanceRun + "/" + fixInst16 + "/holder/" + f.l.UnitPrefix + fixStem(t, s.Unit)
	s.Argv = []string{f.l.LibDir + "/" + f.l.HolderExe, "--managed", "--launch-dir", dir}
	s.WorkDir = dir
	s.User, s.Group = f.user.holder, f.user.holder
	s.Stdio = &leadunit.Stdio{Input: fixPipe(t)}
	return s
}

func (f *boundFix) workload(t *testing.T, tuple unitid.Tuple, parent string) leadunit.Spec {
	t.Helper()
	s := f.common(t, tuple, unitid.Workload, parent)
	hook := f.l.InstanceRun + "/" + fixInst16 + "/hook/" + fixStem(t, s.Unit)
	s.Argv = []string{f.l.LibDir + "/" + f.l.ProbeExe, "--managed-start", "--hook-dir", hook}
	s.User, s.Group = f.user.workload, f.user.workload
	slave := fixPipe(t)
	s.Stdio = &leadunit.Stdio{Input: slave, Output: slave, Error: slave}
	s.Network = fixNetwork()
	return s
}

// fixNetwork is the network limit of every workload of the fixture: one IPv4
// and one IPv6 prefix denied and one allowed, which the goldens write out word
// by word. The unit proof's self-test has the same three.
func fixNetwork() *leadunit.Network {
	return &leadunit.Network{
		Deny:  []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("::/0")},
		Allow: []netip.Prefix{netip.MustParsePrefix("::1/128")},
	}
}

// wantLeadHolderArgv is the whole system-scope argv of the lead's holder,
// written out. 19 properties.
func (f *boundFix) wantLeadHolderArgv(t *testing.T) []string {
	t.Helper()
	l := f.l
	unit := f.leadHolder.Unit
	dir := f.leadHolder.WorkDir
	return []string{
		"busctl", "--system", "--timeout=5s", "--", "call",
		"org.freedesktop.systemd1", "/org/freedesktop/systemd1", "org.freedesktop.systemd1.Manager",
		"StartTransientUnit", "ssa(sv)a(sa(sv))", unit, "fail", "19",
		"Type", "s", "exec",
		"CollectMode", "s", "inactive-or-failed",
		"KillMode", "s", "control-group",
		"Restart", "s", "no",
		"TimeoutStopUSec", "t", "2000000",
		"MemoryMax", "t", "1073741824",
		"MemorySwapMax", "t", "0",
		"TasksMax", "t", "512",
		"User", "s", f.user.holder,
		"Group", "s", f.user.holder,
		"Slice", "s", f.slc,
		"Conditions", "a(sbbs)", "1", "ConditionPathExists", "false", "false", l.LauncherRun + "/go/" + unit,
		"StandardInputFileDescriptor", "h", "3",
		"StandardOutput", "s", "journal",
		"StandardError", "s", "journal",
		"Description", "s", "ataniq managed holder demo/lead e3 89abcdef 0123456789abcdef",
		"WorkingDirectory", "s", dir,
		"Environment", "as", "2", "LANG=C", "PATH=/usr/bin:/bin",
		"ExecStartEx", "a(sasas)", "1", l.LibDir + "/" + l.HolderExe, "4",
		l.LibDir + "/" + l.HolderExe, "--managed", "--launch-dir", dir, "1", "no-env-expand",
		"0",
	}
}

// wantLeadWorkloadArgv is the whole system-scope argv of the lead's workload,
// written out. 24 properties.
func (f *boundFix) wantLeadWorkloadArgv(t *testing.T) []string {
	t.Helper()
	l := f.l
	unit := f.leadWorkload.Unit
	holder := f.leadHolder.Unit
	hook := l.InstanceRun + "/" + fixInst16 + "/hook/" + fixStem(t, unit)
	return []string{
		"busctl", "--system", "--timeout=5s", "--", "call",
		"org.freedesktop.systemd1", "/org/freedesktop/systemd1", "org.freedesktop.systemd1.Manager",
		"StartTransientUnit", "ssa(sv)a(sa(sv))", unit, "fail", "24",
		"Type", "s", "exec",
		"CollectMode", "s", "inactive-or-failed",
		"KillMode", "s", "control-group",
		"Restart", "s", "no",
		"TimeoutStopUSec", "t", "2000000",
		"BindsTo", "as", "1", holder,
		"PartOf", "as", "1", holder,
		"After", "as", "1", holder,
		"MemoryMax", "t", "1073741824",
		"MemorySwapMax", "t", "0",
		"TasksMax", "t", "512",
		"User", "s", f.user.workload,
		"Group", "s", f.user.workload,
		"Slice", "s", f.slc,
		"Conditions", "a(sbbs)", "1", "ConditionPathExists", "false", "false", l.LauncherRun + "/go/" + unit,
		"IPAddressDeny", "a(iayu)", "2",
		"2", "4", "192", "0", "2", "0", "24",
		"10", "16", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0",
		"IPAddressAllow", "a(iayu)", "1",
		"10", "16", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "1", "128",
		"StandardInputFileDescriptor", "h", "3",
		"StandardOutputFileDescriptor", "h", "4",
		"StandardErrorFileDescriptor", "h", "5",
		"Description", "s", "ataniq managed workload demo/lead e3 89abcdef 0123456789abcdef",
		"WorkingDirectory", "s", "/srv/demo",
		"Environment", "as", "2", "LANG=C", "PATH=/usr/bin:/bin",
		"ExecStartEx", "a(sasas)", "1", l.LibDir + "/" + l.ProbeExe, "4",
		l.LibDir + "/" + l.ProbeExe, "--managed-start", "--hook-dir", hook, "1", "no-env-expand",
		"0",
	}
}
