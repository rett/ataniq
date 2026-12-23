package systemdmgr

import (
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// showProperties is the fixed property list of one inspection. The parser
// refuses any output that lacks one of them or has another.
const showProperties = "Id,LoadState,ActiveState,SubState,InvocationID,ControlGroup,MainPID,Description,Transient,BindsTo"

// showPropertiesSystem is the property list of an inspection at system scope:
// the user list, then the properties the launcher judges (N2 section 3.3). The
// parser refuses any output that lacks one of them or has another.
const showPropertiesSystem = showProperties + ",Names,FragmentPath,SourcePath,DropInPaths,Slice,User"

// timeoutArg renders the tool's own timeout, in whole seconds rounded up.
func timeoutArg(d time.Duration) string {
	s := int64((d + time.Second - 1) / time.Second)
	if s < 1 {
		s = 1
	}
	return "--timeout=" + strconv.FormatInt(s, 10) + "s"
}

// showArgv is the inspection of one unit at the scope's manager. --all makes
// systemctl print the properties whose value is empty, which the parser
// requires. The unit comes after "--" so that its name is never read as an
// option.
func showArgv(scope Scope, unit string) []string {
	return []string{toolSystemctl, scope.flag(), "show", "--all", "--property=" + scope.showProperties(), "--", unit}
}

// userManagerGroupArgv asks for the control group of the root slice of the
// user manager, which is the manager's own control group.
func userManagerGroupArgv() []string {
	return []string{toolSystemctl, "--user", "show", "--all", "--property=ControlGroup", "--", "-.slice"}
}

// startArgv renders the StartTransientUnit call as busctl takes it: the
// signature "ssa(sv)a(sa(sv))", the unit name, the mode "fail", the number of
// properties and each as name, variant signature and value (an array as its
// length and elements, a struct flattened), and 0 auxiliary units. Every word
// after busctl's own options is a positional word of the command, and some of
// them are caller text (the command's arguments, which may start with "-"). A
// parser that permutes would read such a word as an option wherever it stands,
// so "--" ends the options before the verb: the terminator is harmless to a
// parser that stops at the verb and protects against one that does not.
//
// The scope chooses the manager's flag and the kind of spec: a bound spec
// (see [leadunit.Bound]) is started at system scope only and an unbound one at
// user scope only, and either is refused at the other scope with an error
// wrapping [ErrScope] and [leadunit.ErrInvalidSpec] ([checkSpecScope]). The
// properties, in order, are [leadunit.FixedProperties]; BindsTo, PartOf and
// After for a Parent; MemoryMax, MemorySwapMax and TasksMax for Limits; for a
// bound spec [leadunit.ManagedProperties] (User, Group, Slice, the go-file
// condition and, for a workload that has one, its one supplementary group, see
// [managedProperty]), for a workload [leadunit.NetworkProperties]
// (IPAddressDeny and IPAddressAllow, see [networkProperty]; a workload without a
// network limit and a holder with one are errors here too, whatever
// [leadunit.Spec.Validate] said), and then the stdio descriptors (see
// [stdioSlots]); and the description, the working directory, the environment
// and the command. The user-scope call of an unbound spec carries none of the
// bound spec's properties and is byte for byte what it always was.
func startArgv(scope Scope, spec leadunit.Spec, timeout time.Duration) ([]string, error) {
	if err := checkSpecScope(scope, spec); err != nil {
		return nil, err
	}
	var props []string
	n := 0
	add := func(parts ...string) {
		props = append(props, parts...)
		n++
	}
	for _, p := range leadunit.FixedProperties() {
		parts, err := fixedProperty(p)
		if err != nil {
			return nil, err
		}
		add(parts...)
	}
	if spec.Parent != "" {
		for _, p := range leadunit.BoundProperties(spec.Parent) {
			parts, err := boundProperty(p)
			if err != nil {
				return nil, err
			}
			add(parts...)
		}
	}
	if spec.Limits != nil {
		for _, p := range leadunit.LimitProperties(*spec.Limits) {
			parts, err := limitProperty(p)
			if err != nil {
				return nil, err
			}
			add(parts...)
		}
	}
	if spec.Bound != nil {
		for _, p := range leadunit.ManagedProperties(spec) {
			parts, err := managedProperty(p)
			if err != nil {
				return nil, err
			}
			add(parts...)
		}
		if (spec.Bound.Purpose == unitid.Workload) != (spec.Network != nil) {
			return nil, fmt.Errorf("%w: a workload has a network limit, and only a workload", leadunit.ErrInvalidSpec)
		}
		if spec.Network != nil {
			for _, p := range leadunit.NetworkProperties(*spec.Network) {
				parts, err := networkProperty(p)
				if err != nil {
					return nil, err
				}
				add(parts...)
			}
		}
		slots, err := stdioSlots(spec)
		if err != nil {
			return nil, err
		}
		for _, parts := range stdioProperties(spec.Bound.Purpose, slots) {
			add(parts...)
		}
	}
	add("Description", "s", spec.Description())
	add("WorkingDirectory", "s", spec.WorkDir)
	env := append([]string{"Environment", "as", strconv.Itoa(len(spec.Env))}, spec.Env...)
	add(env...)
	// ExecStartEx is a(sasas): path, argv (with argv[0]), flags. no-env-expand
	// stops systemd from expanding $VAR and ${VAR} in the arguments.
	exec := []string{"ExecStartEx", "a(sasas)", "1", spec.Argv[0], strconv.Itoa(len(spec.Argv))}
	exec = append(exec, spec.Argv...)
	exec = append(exec, "1", "no-env-expand")
	add(exec...)

	argv := []string{toolBusctl, scope.flag(), timeoutArg(timeout), "--", "call",
		"org.freedesktop.systemd1", "/org/freedesktop/systemd1", "org.freedesktop.systemd1.Manager",
		"StartTransientUnit", "ssa(sv)a(sa(sv))", spec.Unit, "fail", strconv.Itoa(n)}
	argv = append(argv, props...)
	return append(argv, "0"), nil
}

// checkSpecScope refuses a bound spec at user scope and an unbound spec at
// system scope, with an error wrapping [ErrScope] and [leadunit.ErrInvalidSpec]
// so that a caller reads it as "nothing started". A bound spec at user scope
// would start with no user, slice or condition; an unbound one at system scope
// would start as root with no condition and no terminal.
func checkSpecScope(scope Scope, spec leadunit.Spec) error {
	switch {
	case spec.Bound != nil && !scope.system:
		return fmt.Errorf("%w: %w: a bound spec is started at the system scope only", ErrScope, leadunit.ErrInvalidSpec)
	case spec.Bound == nil && scope.system:
		return fmt.Errorf("%w: %w: a spec that is not bound is started at the user scope only", ErrScope, leadunit.ErrInvalidSpec)
	}
	return nil
}

// stdioSlot is one descriptor a bound unit's call hands to busctl: the
// property that names it and the open file behind it.
type stdioSlot struct {
	property string
	file     *os.File
}

// stdioSlots lists the descriptor slots of a bound spec in a fixed order, which
// is both the order of the call's "h" arguments and the order of the files
// handed to busctl: slot i is busctl's descriptor 3+i. A holder has one slot,
// StandardInputFileDescriptor with Stdio.Input. A workload has three:
// StandardInputFileDescriptor, StandardOutputFileDescriptor and
// StandardErrorFileDescriptor with Input, Output and Error. A file used in
// several slots is one slot each. A missing Stdio, a nil file in a slot, a file
// in a slot the purpose does not have and a spec that is not bound are errors
// wrapping [leadunit.ErrInvalidSpec]; [leadunit.Spec.Validate] refuses the same
// and this does not rely on it.
func stdioSlots(spec leadunit.Spec) ([]stdioSlot, error) {
	if spec.Bound == nil {
		return nil, fmt.Errorf("%w: a spec that is not bound has no descriptor slots", leadunit.ErrInvalidSpec)
	}
	io := spec.Stdio
	if io == nil {
		return nil, fmt.Errorf("%w: stdio is not set", leadunit.ErrInvalidSpec)
	}
	switch spec.Bound.Purpose {
	case unitid.Holder:
		if io.Input == nil || io.Output != nil || io.Error != nil {
			return nil, fmt.Errorf("%w: a holder has an stdio input and no output or error", leadunit.ErrInvalidSpec)
		}
		return []stdioSlot{{"StandardInputFileDescriptor", io.Input}}, nil
	case unitid.Workload:
		if io.Input == nil || io.Output == nil || io.Error == nil {
			return nil, fmt.Errorf("%w: a workload has an stdio input, output and error", leadunit.ErrInvalidSpec)
		}
		return []stdioSlot{
			{"StandardInputFileDescriptor", io.Input},
			{"StandardOutputFileDescriptor", io.Output},
			{"StandardErrorFileDescriptor", io.Error},
		}, nil
	}
	return nil, fmt.Errorf("%w: bound purpose %q is not holder or workload", leadunit.ErrInvalidSpec, string(spec.Bound.Purpose))
}

// stdioFiles returns the files of the slots in order, as the call hands them
// to busctl.
func stdioFiles(slots []stdioSlot) []*os.File {
	files := make([]*os.File, len(slots))
	for i, s := range slots {
		files[i] = s.file
	}
	return files
}

// stdioProperties renders the stdio block of a bound start: one property per
// slot, "<name> h <3+i>", and for a holder, whose one input descriptor would
// otherwise make systemd copy its input onto its output, the explicit
// StandardOutput and StandardError "journal". The holder's output and error
// are then never the terminal's master.
func stdioProperties(purpose unitid.Purpose, slots []stdioSlot) [][]string {
	var out [][]string
	for i, s := range slots {
		out = append(out, []string{s.property, "h", strconv.Itoa(firstFileDescriptor + i)})
	}
	if purpose == unitid.Holder {
		out = append(out, []string{"StandardOutput", "s", "journal"}, []string{"StandardError", "s", "journal"})
	}
	return out
}

// firstFileDescriptor is the number of the first file handed to busctl:
// descriptors 0 to 2 are its standard streams.
const firstFileDescriptor = 3

// fixedProperty renders one of [leadunit.FixedProperties] as the name, the
// signature and the value the bus takes. TimeoutStopSec is TimeoutStopUSec on
// the bus, in microseconds. A property this table does not know is an error,
// so that adding one to the fixed set cannot be silently dropped from the
// call.
func fixedProperty(p leadunit.Property) ([]string, error) {
	switch p.Name {
	case "Type", "CollectMode", "KillMode", "Restart":
		return []string{p.Name, "s", p.Value}, nil
	case "NoNewPrivileges":
		switch p.Value {
		case "yes":
			return []string{p.Name, "b", "true"}, nil
		case "no":
			return []string{p.Name, "b", "false"}, nil
		}
	case "TimeoutStopSec":
		if d, err := time.ParseDuration(p.Value); err == nil && d > 0 && d%time.Microsecond == 0 {
			return []string{"TimeoutStopUSec", "t", strconv.FormatInt(d.Microseconds(), 10)}, nil
		}
	}
	return nil, fmt.Errorf("systemdmgr: no bus rendering for fixed property %s=%q", p.Name, p.Value)
}

// boundProperty renders one of [leadunit.BoundProperties] as the name, the
// signature and the value the bus takes: each is a list of unit names, "as",
// and the unit has exactly one. A property this table does not know is an
// error, as for [fixedProperty].
func boundProperty(p leadunit.Property) ([]string, error) {
	switch p.Name {
	case "BindsTo", "PartOf", "After":
		if p.Value != "" {
			return []string{p.Name, "as", "1", p.Value}, nil
		}
	}
	return nil, fmt.Errorf("systemdmgr: no bus rendering for bound property %s=%q", p.Name, p.Value)
}

// limitProperty renders one of [leadunit.LimitProperties] as the name, the
// signature and the value the bus takes: MemoryMax, MemorySwapMax and TasksMax
// are all unsigned 64-bit numbers ("t"), written in decimal. A property this
// table does not know, or a value that is not a decimal unsigned 64-bit number,
// is an error, as for [fixedProperty].
func limitProperty(p leadunit.Property) ([]string, error) {
	switch p.Name {
	case "MemoryMax", "MemorySwapMax", "TasksMax":
		if n, err := strconv.ParseUint(p.Value, 10, 64); err == nil && strconv.FormatUint(n, 10) == p.Value {
			return []string{p.Name, "t", p.Value}, nil
		}
	}
	return nil, fmt.Errorf("systemdmgr: no bus rendering for limit property %s=%q", p.Name, p.Value)
}

// managedProperty renders one of [leadunit.ManagedProperties] as the name, the
// signature and the value the bus takes: User, Group and Slice are strings,
// ConditionPathExists is the bus property Conditions of signature a(sbbs) with
// one entry: the condition type, "trigger" false, "negate" false and the path
// as its parameter, and SupplementaryGroups is a list of strings ("as") with
// exactly one entry, the decimal id of one group that
// [leadunit.ValidGroupID] accepts (systemd reads a decimal entry as a gid, so
// no name service is asked). A property this table does not know, and an
// empty value, are errors, as for [fixedProperty]: a property added to the
// managed set cannot be dropped from the call. A SupplementaryGroups value of
// two ids, of an id that is not canonical decimal, or of one ValidGroupID
// refuses, is an error too, whatever [leadunit.Spec.Validate] said.
func managedProperty(p leadunit.Property) ([]string, error) {
	if p.Value != "" {
		switch p.Name {
		case "User", "Group", "Slice":
			return []string{p.Name, "s", p.Value}, nil
		case "ConditionPathExists":
			return []string{"Conditions", "a(sbbs)", "1", "ConditionPathExists", "false", "false", p.Value}, nil
		case "SupplementaryGroups":
			if n, err := strconv.ParseUint(p.Value, 10, 32); err == nil && strconv.FormatUint(n, 10) == p.Value && leadunit.ValidGroupID(uint32(n)) {
				return []string{p.Name, "as", "1", p.Value}, nil
			}
		}
	}
	return nil, fmt.Errorf("systemdmgr: no bus rendering for managed property %s=%q", p.Name, p.Value)
}

// networkProperty renders one of [leadunit.NetworkProperties] as the name, the
// signature and the value the bus takes: IPAddressDeny and IPAddressAllow are
// lists of prefixes, "a(iayu)", each entry the address family, the address as
// an array of bytes and the prefix length (see [prefixWords]). The value is
// parsed again: a property this table does not know, an empty value and a value
// that is not single blanks between canonical prefixes, none repeated, are
// errors, as for [fixedProperty], whatever [leadunit.Spec.Validate] said.
func networkProperty(p leadunit.Property) ([]string, error) {
	switch p.Name {
	case "IPAddressDeny", "IPAddressAllow":
		if words, ok := prefixWords(p.Value); ok {
			return append([]string{p.Name, "a(iayu)"}, words...), nil
		}
	}
	return nil, fmt.Errorf("systemdmgr: no bus rendering for network property %s=%q", p.Name, p.Value)
}

// prefixWords renders a list of prefixes as the words of an a(iayu): the number
// of entries, then for each the address family (AF_INET or AF_INET6), the
// number of address bytes, each byte in decimal and the prefix length, so
// 10.0.0.0/8 is "2 4 10 0 0 0 8".
func prefixWords(list string) ([]string, bool) {
	entries := strings.Split(list, " ")
	words := []string{strconv.Itoa(len(entries))}
	seen := make(map[netip.Prefix]bool, len(entries))
	for _, e := range entries {
		p, err := netip.ParsePrefix(e)
		if err != nil || p != p.Masked() || p.String() != e || p.Addr().Is4In6() || seen[p] {
			return nil, false
		}
		seen[p] = true
		family := syscall.AF_INET6
		if p.Addr().Is4() {
			family = syscall.AF_INET
		}
		addr := p.Addr().AsSlice()
		words = append(words, strconv.Itoa(family), strconv.Itoa(len(addr)))
		for _, b := range addr {
			words = append(words, strconv.Itoa(int(b)))
		}
		words = append(words, strconv.Itoa(p.Bits()))
	}
	return words, true
}

// parentFromBindsTo reads the BindsTo value of a show answer, a list of unit
// names separated by single spaces, as the Parent of a unit. It is that unit
// when the list has exactly one entry and [leadunit.ValidateUnitName] accepts
// it. In every other case (no entry, several, or an entry that is not a
// service unit name) it is empty: the unit is not shown to be bound to one
// parent.
func parentFromBindsTo(v string) string {
	if v == "" || strings.Contains(v, " ") {
		return ""
	}
	if leadunit.ValidateUnitName(v) != nil {
		return ""
	}
	return v
}

// snippet returns text made safe and short for an error message: printable
// ASCII only, at most 200 bytes.
func snippet(s string) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	for _, r := range s {
		if b.Len() >= 200 {
			b.WriteString("...")
			break
		}
		if r >= 0x20 && r < 0x7f {
			b.WriteRune(r)
		} else {
			b.WriteByte('?')
		}
	}
	return b.String()
}
