package policy

import (
	"errors"
	"fmt"
	"strings"

	"ataniq/internal/intake"
	"ataniq/internal/intake/execconfig"
)

// wholePath is one pattern of the ordinary list: its elements, matched byte
// for byte against all the elements of a path. Every pattern of the list is
// anchored at the repository root.
type wholePath struct{ elems []string }

// compileOrdinary parses one pattern of the ordinary list. It has the element
// syntax of package execconfig and is first checked with execconfig's own
// With, on a set of its own, so that a bracket, a backslash, an empty, "." or
// ".." element and the rest are refused exactly as there. On top of that the
// list refuses a folder rule (a trailing "/") and a pattern that is not
// anchored by a leading "/": such a pattern would hold at any depth, so a
// folder nobody named would get ordinary paths.
func compileOrdinary(p string) (wholePath, error) {
	if _, err := (execconfig.Set{}).With([]string{p}); err != nil {
		return wholePath{}, err
	}
	if strings.HasSuffix(p, "/") {
		return wholePath{}, fmt.Errorf("policy: ordinary pattern %q is a folder rule; the list names files", p)
	}
	body, ok := strings.CutPrefix(p, "/")
	if !ok {
		return wholePath{}, fmt.Errorf("policy: ordinary pattern %q is not anchored with a leading \"/\"", p)
	}
	if body == "" {
		return wholePath{}, errors.New("policy: an ordinary pattern names no element")
	}
	return wholePath{elems: strings.Split(body, "/")}, nil
}

// matches reports whether the pattern matches the whole path: as many
// elements, each matched by its own with [execconfig.MatchElement]. Neither
// side is folded first, so the list tells case apart.
func (w wholePath) matches(elems []string) bool {
	if len(elems) != len(w.elems) {
		return false
	}
	for i, pe := range w.elems {
		if !execconfig.MatchElement(pe, elems[i]) {
			return false
		}
	}
	return true
}

// ordinaryPath reports whether path is on the list: one pattern matches the
// whole path. A path that [intake.OddPath] has a reason for, or that is
// empty or has an empty, "." or ".." element (a leading or trailing "/"
// included), is never ordinary. Bytes are compared as they are: no case is
// folded and no dot or blank is trimmed.
func ordinaryPath(list []wholePath, path string) bool {
	if path == "" || intake.OddPath(path) != "" {
		return false
	}
	elems := strings.Split(path, "/")
	for _, e := range elems {
		if e == "" || e == "." || e == ".." {
			return false
		}
	}
	for _, w := range list {
		if w.matches(elems) {
			return true
		}
	}
	return false
}
