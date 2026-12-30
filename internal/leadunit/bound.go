package leadunit

import (
	"errors"
	"fmt"
	"os"
	"path"
	"strconv"
	"strings"

	"ataniq/internal/unitid"
)

// ErrUnbound is wrapped by every refusal of [MatchBound] that says a loaded
// unit is not shown to be the unit of the launch: a name that does not match,
// an alias, a unit file or a drop-in nobody allowed, the wrong slice, user or
// parent, a unit that is not transient, or an inspection that did not read a
// member. Nothing may be signalled for such a unit.
var ErrUnbound = errors.New("leadunit: unit is not bound to the launch")

// Bound ties a [Spec] to one launch of a managed role: the U1 tuple of the
// launch and the purpose of this unit, holder or workload. The unit name of
// the spec is not chosen by the caller: [Spec.Validate] accepts only the name
// that internal/unitid derives from the tuple for the purpose, so a name is
// valid because of the tuple and for no other reason. Nothing in this package
// computes a digest or writes the prefix of such a name.
//
// A spec whose Bound is nil is a scratch lead's spec: its unit is a user unit
// with a legacy name and the description of [ParseDescription], none of the
// rules here apply to it, and nothing here touches a unit of a legacy name.
type Bound struct {
	// Tuple is the U1 tuple of the launch. It must validate.
	Tuple unitid.Tuple
	// Purpose is the unit of the launch this spec is for: [unitid.Holder] or
	// [unitid.Workload].
	Purpose unitid.Purpose
}

// Stdio carries the descriptors the caller opened for the standard streams of
// a bound unit: the holder gets the master of the pseudo-terminal as Input,
// the workload gets the slave as Input, Output and Error. leadunit never
// opens, reads, writes or closes them, and a copy of a [Spec] shares them. How
// they reach the unit is for the manager that starts it.
type Stdio struct {
	// Input is the unit's standard input.
	Input *os.File
	// Output is the unit's standard output.
	Output *os.File
	// Error is the unit's standard error.
	Error *os.File
}

// display renders the description of a bound spec.
func (b Bound) display() string {
	return "ataniq managed " + string(b.Purpose) + " " + b.Tuple.Role +
		" e" + strconv.FormatUint(b.Tuple.Launch.Epoch, 10) +
		" " + head(b.Tuple.Launch.Intent, 8) + " " + head(b.Tuple.Authority, 16)
}

// head returns the first n bytes of s, or s when it is shorter.
func head(s string, n int) string {
	if len(s) < n {
		return s
	}
	return s[:n]
}

// holderParent returns the name a holder unit of the tuple must be bound to:
// the derived holder name of the lead the coordinator lives under, or "" for a
// holder that is bound to nothing. The tuple has validated.
func (b Bound) holderParent() (string, error) {
	if b.Tuple.Parent == nil {
		return "", nil
	}
	project, _, _ := strings.Cut(b.Tuple.Role, "/")
	lead := unitid.Tuple{
		Authority:   b.Tuple.Authority,
		Incarnation: b.Tuple.Incarnation,
		Role:        project + "/lead",
		Launch:      *b.Tuple.Parent,
	}
	return lead.UnitName(unitid.Holder)
}

// wantParent returns the Parent a bound spec must have. The tuple and the
// purpose have validated.
func (b Bound) wantParent() (string, error) {
	if b.Purpose == unitid.Workload {
		return b.Tuple.UnitName(unitid.Holder)
	}
	return b.holderParent()
}

// validateUnbound refuses the members that only a bound spec may carry.
func (s Spec) validateUnbound() error {
	for _, m := range []struct{ name, value string }{
		{"user", s.User}, {"group", s.Group}, {"slice", s.Slice}, {"go file", s.GoFile},
	} {
		if m.value != "" {
			return fmt.Errorf("%w: %s is set on a spec that is not bound", ErrInvalidSpec, m.name)
		}
	}
	if s.Stdio != nil {
		return fmt.Errorf("%w: stdio is set on a spec that is not bound", ErrInvalidSpec)
	}
	if len(s.SupplementaryGroups) != 0 {
		return fmt.Errorf("%w: supplementary groups are set on a spec that is not bound", ErrInvalidSpec)
	}
	if s.Network != nil {
		return fmt.Errorf("%w: a network limit is set on a spec that is not bound", ErrInvalidSpec)
	}
	return nil
}

// validateBound checks what only a bound spec has, after the rules every spec
// has. Every refusal wraps [ErrInvalidSpec] and names the member.
func (s Spec) validateBound() error {
	if err := s.validateBoundIdentity(); err != nil {
		return err
	}
	if err := validAccount("group", s.Group); err != nil {
		return err
	}
	if err := validGoFilePath(s.GoFile); err != nil {
		return err
	}
	if path.Base(s.GoFile) != s.Unit {
		return fmt.Errorf("%w: go file %q does not end in the unit name %q", ErrInvalidSpec, s.GoFile, s.Unit)
	}
	if err := s.validateGroups(); err != nil {
		return err
	}
	if err := s.validateNetwork(); err != nil {
		return err
	}
	return s.validateStdio()
}

// validateNetwork checks the network limit of a bound spec: a workload must
// have one, of the form [Network.Validate] accepts, so that none can start
// without it, and a holder never has one.
func (s Spec) validateNetwork() error {
	switch {
	case s.Bound.Purpose != unitid.Workload && s.Network != nil:
		return fmt.Errorf("%w: a network limit is set on a %s; only a workload has one", ErrInvalidSpec, s.Bound.Purpose)
	case s.Bound.Purpose != unitid.Workload:
		return nil
	case s.Network == nil:
		return fmt.Errorf("%w: a workload has no network limit", ErrInvalidSpec)
	}
	return s.Network.Validate()
}

// validateGroups checks the supplementary groups of a bound spec: none, or,
// for a workload only, exactly one id that [ValidGroupID] accepts. A holder
// never gets one, and a second group is refused whatever it is.
func (s Spec) validateGroups() error {
	g := s.SupplementaryGroups
	switch {
	case len(g) == 0:
		return nil
	case s.Bound.Purpose != unitid.Workload:
		return fmt.Errorf("%w: supplementary groups are set on a %s; only a workload may have one", ErrInvalidSpec, s.Bound.Purpose)
	case len(g) != 1:
		return fmt.Errorf("%w: %d supplementary groups; a workload has at most one", ErrInvalidSpec, len(g))
	case !ValidGroupID(g[0]):
		return fmt.Errorf("%w: supplementary group %d is not an id from 1 to %d outside the dynamic and overflow ids", ErrInvalidSpec, g[0], maxGroupID)
	}
	return nil
}

// validateBoundIdentity checks the members of a bound spec that say which unit
// it is: the tuple, the purpose, the derived name, the epoch, the intent, the
// parent, the user and the slice. It does not look at the group, the go-file,
// the stdio, the network limit, the argv or the working directory, which a
// caller that only recognises a unit (the check before a signal, after a
// restart that lost the descriptors) does not have. Every refusal wraps
// [ErrInvalidSpec] and names the member.
func (s Spec) validateBoundIdentity() error {
	b := s.Bound
	if err := b.Tuple.Validate(); err != nil {
		return fmt.Errorf("%w: bound tuple: %w", ErrInvalidSpec, err)
	}
	if !b.Purpose.Valid() {
		return fmt.Errorf("%w: bound purpose %q is not holder or workload", ErrInvalidSpec, string(b.Purpose))
	}
	name, err := b.Tuple.UnitName(b.Purpose)
	if err != nil {
		return fmt.Errorf("%w: bound name: %w", ErrInvalidSpec, err)
	}
	if s.Unit != name {
		return fmt.Errorf("%w: unit %q is not the name derived from the tuple for the %s purpose", ErrInvalidSpec, s.Unit, b.Purpose)
	}
	if s.Epoch != b.Tuple.Launch.Epoch {
		return fmt.Errorf("%w: epoch %d is not the tuple's launch epoch %d", ErrInvalidSpec, s.Epoch, b.Tuple.Launch.Epoch)
	}
	if s.Intent != b.Tuple.Launch.Intent {
		return fmt.Errorf("%w: intent is not the tuple's launch intent", ErrInvalidSpec)
	}
	want, err := b.wantParent()
	if err != nil {
		return fmt.Errorf("%w: bound parent: %w", ErrInvalidSpec, err)
	}
	if s.Parent != want {
		return fmt.Errorf("%w: parent %q is not the derived parent %q", ErrInvalidSpec, s.Parent, want)
	}
	if err := validAccount("user", s.User); err != nil {
		return err
	}
	return validSlice(s.Slice)
}

func (s Spec) validateStdio() error {
	io := s.Stdio
	if io == nil {
		return fmt.Errorf("%w: stdio is not set", ErrInvalidSpec)
	}
	if io.Input == nil {
		return fmt.Errorf("%w: stdio input is not set", ErrInvalidSpec)
	}
	switch s.Bound.Purpose {
	case unitid.Holder:
		if io.Output != nil || io.Error != nil {
			return fmt.Errorf("%w: a holder has an stdio input and no output or error", ErrInvalidSpec)
		}
	case unitid.Workload:
		if io.Output == nil || io.Error == nil {
			return fmt.Errorf("%w: a workload has an stdio input, output and error", ErrInvalidSpec)
		}
	}
	return nil
}

// validAccount checks a user or group name: 1 to 31 bytes of [a-z0-9_-]
// starting with [a-z_], and not "root". A numeric id never passes, and a
// managed unit never runs as root.
func validAccount(what, v string) error {
	if v == "" || len(v) > 31 {
		return fmt.Errorf("%w: %s %q is not 1 to 31 bytes", ErrInvalidSpec, what, v)
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		switch {
		case c >= 'a' && c <= 'z', c == '_':
		case i > 0 && (c >= '0' && c <= '9' || c == '-'):
		default:
			return fmt.Errorf("%w: %s %q is not [a-z_][a-z0-9_-]*", ErrInvalidSpec, what, v)
		}
	}
	if v == "root" {
		return fmt.Errorf("%w: %s is root", ErrInvalidSpec, what)
	}
	return nil
}

// validSlice checks a slice name: components of [a-z0-9]+ separated by single
// hyphens and followed by ".slice", within the unit-name length bound.
func validSlice(v string) error {
	base, ok := strings.CutSuffix(v, ".slice")
	if !ok || len(v) > maxUnitName {
		return fmt.Errorf("%w: slice %q is not components and .slice within %d bytes", ErrInvalidSpec, v, maxUnitName)
	}
	for _, c := range strings.Split(base, "-") {
		if c == "" {
			return fmt.Errorf("%w: slice %q has an empty component", ErrInvalidSpec, v)
		}
		for i := 0; i < len(c); i++ {
			if !(c[i] >= 'a' && c[i] <= 'z' || c[i] >= '0' && c[i] <= '9') {
				return fmt.Errorf("%w: slice %q has a byte outside [a-z0-9] in a component", ErrInvalidSpec, v)
			}
		}
	}
	return nil
}

// validGoFilePath checks the path of a go-file: absolute, clean, and without a
// NUL or a newline. The base-name rule of a [Spec] is not part of it.
func validGoFilePath(p string) error {
	switch {
	case p == "" || !path.IsAbs(p):
		return fmt.Errorf("%w: go file %q is not an absolute path", ErrInvalidSpec, p)
	case hasNULOrNewline(p):
		return fmt.Errorf("%w: go file has a NUL or a newline", ErrInvalidSpec)
	case path.Clean(p) != p:
		return fmt.Errorf("%w: go file %q is not a clean path", ErrInvalidSpec, p)
	}
	return nil
}

// ManagedProperties returns the properties a bound spec adds to
// [FixedProperties], in the order they are set: User, Group, Slice and
// ConditionPathExists, the last with the go-file path as its value, and, only
// for a spec with [Spec.SupplementaryGroups], SupplementaryGroups with the ids
// in decimal, separated by single blanks (a valid spec has exactly one). It
// returns nil for an unbound spec. The network limit of a workload has its own
// list, [NetworkProperties]. The stdio descriptors are not properties:
// the manager that starts the unit hands them over by its own call. The caller
// owns the returned slice. ManagedProperties does not validate the spec:
// [Spec.Validate] does.
func ManagedProperties(s Spec) []Property {
	if s.Bound == nil {
		return nil
	}
	props := []Property{
		{Name: "User", Value: s.User},
		{Name: "Group", Value: s.Group},
		{Name: "Slice", Value: s.Slice},
		{Name: "ConditionPathExists", Value: s.GoFile},
	}
	if len(s.SupplementaryGroups) != 0 {
		ids := make([]string, len(s.SupplementaryGroups))
		for i, g := range s.SupplementaryGroups {
			ids[i] = strconv.FormatUint(uint64(g), 10)
		}
		props = append(props, Property{Name: "SupplementaryGroups", Value: strings.Join(ids, " ")})
	}
	return props
}

// MatchBound checks that st, an inspection of a loaded unit, shows the unit of
// the bound spec before anything trusts it: it is the check that comes before
// any signal to a managed unit. allowedDropIns is the set of drop-in files
// that may apply (nil allows none); each entry of the inspection must equal
// one of them as a whole string.
//
// It returns an error wrapping [ErrInvalidSpec] when spec is not a bound spec
// whose identity members are valid (the tuple, the purpose, the derived name,
// the epoch, the intent, the parent, the user and the slice; the group, the
// go-file, the stdio, the network limit, the argv and the working directory are
// not looked at, so a spec rebuilt after a restart, with no descriptors, can be
// checked), one wrapping [ErrNotLoaded] when st is not loaded, and otherwise nil
// only when all of these hold, each failure wrapping [ErrUnbound] and naming
// the check:
//
//   - st.Unit is the spec's unit, and st.Names holds that name and no other
//     (an empty Names is refused: an inspection that did not read it proves
//     nothing);
//   - st.Transient is set, st.SourcePath is empty, and st.FragmentPath is
//     empty or exactly [TransientFragmentPath] of the spec's unit (the file
//     systemd makes for a transient unit under /run/systemd/transient; any
//     other value, another unit's file included, is refused);
//   - every entry of st.DropInPaths is in allowedDropIns;
//   - st.Slice and st.User are the spec's, and st.Parent is the spec's Parent
//     (the derived holder name for a workload, the derived parent holder name
//     for a coordinator's holder, empty otherwise).
//
// It never reads Description, Epoch, Intent or Ours: the description of a
// managed unit is display text, and a unit of a legacy name whose v1
// description carries the launch's own epoch and intent is [ErrUnbound]
// because its name is another. The checks against a recorded invocation and
// control group identity are the caller's.
func MatchBound(spec Spec, st State, allowedDropIns []string) error {
	if spec.Bound == nil {
		return fmt.Errorf("%w: the spec is not bound", ErrInvalidSpec)
	}
	if err := spec.validateBoundIdentity(); err != nil {
		return err
	}
	if !st.Loaded {
		return fmt.Errorf("%w: %s", ErrNotLoaded, spec.Unit)
	}
	if st.Unit != spec.Unit {
		return fmt.Errorf("%w: id %q is not %q", ErrUnbound, st.Unit, spec.Unit)
	}
	if len(st.Names) != 1 || st.Names[0] != spec.Unit {
		return fmt.Errorf("%w: names %q are not exactly %q", ErrUnbound, st.Names, spec.Unit)
	}
	if !st.Transient {
		return fmt.Errorf("%w: unit is not transient", ErrUnbound)
	}
	if st.FragmentPath != "" && st.FragmentPath != TransientFragmentPath(spec.Unit) {
		return fmt.Errorf("%w: unit has a fragment path %q", ErrUnbound, st.FragmentPath)
	}
	if st.SourcePath != "" {
		return fmt.Errorf("%w: unit has a source path %q", ErrUnbound, st.SourcePath)
	}
	for _, d := range st.DropInPaths {
		if !containsString(allowedDropIns, d) {
			return fmt.Errorf("%w: drop-in %q is not allowed", ErrUnbound, d)
		}
	}
	if st.Slice != spec.Slice {
		return fmt.Errorf("%w: slice %q is not %q", ErrUnbound, st.Slice, spec.Slice)
	}
	if st.User != spec.User {
		return fmt.Errorf("%w: user %q is not %q", ErrUnbound, st.User, spec.User)
	}
	if st.Parent != spec.Parent {
		return fmt.Errorf("%w: parent %q is not %q", ErrUnbound, st.Parent, spec.Parent)
	}
	return nil
}

// TransientFragmentPath returns the FragmentPath systemd reports for the
// transient unit of that name: the file it keeps for it under
// /run/systemd/transient. [MatchBound] accepts this path for the spec's own
// unit and no other non-empty path.
func TransientFragmentPath(unit string) string {
	return "/run/systemd/transient/" + unit
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
