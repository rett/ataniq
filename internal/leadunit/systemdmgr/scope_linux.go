package systemdmgr

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// Scope says which systemd manager a [Manager] and an [ExecRunner] talk to.
// The zero Scope is the user manager, which is what every caller of this
// package used before the system scope existed. The system scope is made only
// by [SystemScope], which is for the root launcher alone (see the package
// documentation, "Scopes"); a test of this package refuses any other package
// that names it.
type Scope struct {
	system bool
}

// SystemScope returns the scope of the system manager. Only internal/launcher
// and cmd/ataniq-launcher may call it.
func SystemScope() Scope { return Scope{system: true} }

// String returns "user" or "system".
func (s Scope) String() string {
	if s.system {
		return "system"
	}
	return "user"
}

// flag is the manager flag of both tools, which every argv of this package
// carries as its second word.
func (s Scope) flag() string {
	if s.system {
		return "--system"
	}
	return "--user"
}

// showProperties is the property list of one inspection at this scope.
func (s Scope) showProperties() string {
	if s.system {
		return showPropertiesSystem
	}
	return showProperties
}

var (
	// ErrScope is returned for a call that the manager's scope does not
	// allow: [New] at system scope without root or with a runner of the other
	// scope, [Manager.InspectSystem] at user scope, and [Manager.Empty] at
	// system scope for a State that records no invocation and no control
	// group. Nothing was run for it.
	ErrScope = errors.New("systemdmgr: not allowed at this scope")
	// ErrAlias is returned by an inspection at system scope when the manager
	// lists the unit under another name, or does not list it under its own.
	ErrAlias = errors.New("systemdmgr: unit has an alias or another name")
)

// geteuid is the effective user id [New] checks at system scope. A test
// replaces it.
var geteuid = os.Geteuid

// checkName refuses a unit name that this scope does not accept, before any
// tool is run. At both scopes it is [validUnitName]. At system scope the name
// must also be a syntactically well-formed managed name, as internal/unitid
// parses it: a legacy name, upper-case hex, a wrong length and an unknown
// purpose are refused. The parse proves syntax only.
func (s Scope) checkName(name string) error {
	if err := validUnitName(name); err != nil {
		return err
	}
	if !s.system {
		return nil
	}
	if _, _, err := unitid.ParseName(name); err != nil {
		return fmt.Errorf("%w: unit name %q is not a managed unit name: %w", leadunit.ErrInvalidSpec, name, err)
	}
	return nil
}

// SystemFields are the properties an inspection at system scope reads in
// addition to those of the user scope, parsed by shape only. This package
// judges none of the values beyond the rules at [Manager.InspectSystem]:
// whether FragmentPath is empty, the slice is the instance's or the user is
// the project's is the caller's check.
type SystemFields struct {
	// Names are the names the manager lists for the unit: the unit alone, or
	// none for a unit that is not loaded.
	Names []string
	// FragmentPath and SourcePath are empty or one absolute path.
	FragmentPath, SourcePath string
	// DropInPaths are absolute paths, possibly none.
	DropInPaths []string
	// Slice is empty or a name ending in ".slice".
	Slice string
	// User is empty or printable ASCII without a space.
	User string
	// Transient is true for a loaded unit whose Transient property is "yes"
	// (a unit made by StartTransientUnit, not by a unit file). It is false for
	// a unit that is not loaded. [stateFromProperties] has already refused any
	// other value of the property.
	Transient bool
}

// withSystemFields copies the system fields of an inspection into its State:
// the names, the transient mark, the fragment and source paths, the drop-ins,
// the slice and the user. Every inspection at system scope, the one that
// [Manager.Start] makes after an accepted job included, returns its State
// through it, so that a State of the system scope is always whole for
// [leadunit.MatchBound]: a State whose Names are empty was not read, and
// MatchBound refuses it. It is the one copy of these fields: the launcher's
// production Units return the manager's State as it is. The slices are copies.
func withSystemFields(st leadunit.State, f SystemFields) leadunit.State {
	st.Names = append([]string(nil), f.Names...)
	st.Transient = f.Transient
	st.FragmentPath = f.FragmentPath
	st.SourcePath = f.SourcePath
	st.DropInPaths = append([]string(nil), f.DropInPaths...)
	st.Slice = f.Slice
	st.User = f.User
	return st
}

// maxSliceName is the longest slice name, as for [leadunit.ValidateUnitName].
const maxSliceName = 255

// parseSystemFields reads the six extended properties of an answer for unit,
// and the Transient property that stateFromProperties has already checked.
// loaded is the State's. Anything that does not fit its rule is an error, never
// a value; an alias is an error wrapping [ErrAlias].
func parseSystemFields(unit string, loaded bool, p map[string]string) (SystemFields, error) {
	for _, k := range []string{"Names", "FragmentPath", "SourcePath", "DropInPaths", "Slice", "User"} {
		if i := strings.IndexFunc(p[k], isControl); i >= 0 {
			return SystemFields{}, fmt.Errorf("%s holds a control byte", k)
		}
	}
	f := SystemFields{Transient: loaded && p["Transient"] == "yes"}
	var err error
	if f.Names, err = splitList("Names", p["Names"]); err != nil {
		return SystemFields{}, err
	}
	switch {
	case loaded && (len(f.Names) != 1 || f.Names[0] != unit):
		return SystemFields{}, fmt.Errorf("%w: Names of a loaded unit is %q, not the unit alone", ErrAlias, snippet(p["Names"]))
	case !loaded && len(f.Names) > 0 && (len(f.Names) != 1 || f.Names[0] != unit):
		return SystemFields{}, fmt.Errorf("%w: Names of a unit that is not loaded is %q", ErrAlias, snippet(p["Names"]))
	}
	for _, one := range []struct {
		key string
		dst *string
	}{{"FragmentPath", &f.FragmentPath}, {"SourcePath", &f.SourcePath}} {
		if v := p[one.key]; v != "" {
			if !absPath(v) {
				return SystemFields{}, fmt.Errorf("%s is not one absolute path: %q", one.key, snippet(v))
			}
			*one.dst = v
		}
	}
	if f.DropInPaths, err = splitList("DropInPaths", p["DropInPaths"]); err != nil {
		return SystemFields{}, err
	}
	for _, d := range f.DropInPaths {
		if !absPath(d) {
			return SystemFields{}, fmt.Errorf("DropInPaths has an entry that is not an absolute path: %q", snippet(d))
		}
	}
	if v := p["Slice"]; v != "" {
		if !sliceName(v) {
			return SystemFields{}, fmt.Errorf("Slice is not a slice name: %q", snippet(v))
		}
		f.Slice = v
	}
	if v := p["User"]; v != "" {
		if strings.IndexFunc(v, func(r rune) bool { return r < 0x21 || r > 0x7e }) >= 0 {
			return SystemFields{}, fmt.Errorf("User is not printable ASCII without a space: %q", snippet(v))
		}
		f.User = v
	}
	return f, nil
}

func isControl(r rune) bool { return r < 0x20 || r == 0x7f }

// splitList splits a list the manager prints as single-space separated words.
// An empty value is no entry; an empty word (a leading, trailing or doubled
// space) is an error.
func splitList(key, v string) ([]string, error) {
	if v == "" {
		return nil, nil
	}
	l := strings.Split(v, " ")
	for _, w := range l {
		if w == "" {
			return nil, fmt.Errorf("%s has an empty entry: %q", key, snippet(v))
		}
	}
	return l, nil
}

// absPath reports whether v is one absolute path. A space is refused: the
// manager prints a list of paths separated by spaces, so a path with one is
// not told apart from two.
func absPath(v string) bool {
	return v != "" && v[0] == '/' && !strings.ContainsFunc(v, func(r rune) bool { return r <= 0x20 || r == 0x7f })
}

// sliceName reports whether v is a name ending in ".slice" of the characters
// a unit name may have.
func sliceName(v string) bool {
	name, ok := strings.CutSuffix(v, ".slice")
	if !ok || name == "" || len(v) > maxSliceName {
		return false
	}
	return strings.IndexFunc(v, func(r rune) bool {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return false
		}
		return !strings.ContainsRune(":_.@-", r)
	}) < 0
}
