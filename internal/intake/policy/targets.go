package policy

import (
	"fmt"
	"strings"
)

// headsPrefix starts every ref a target may be.
const headsPrefix = "refs/heads/"

// longBranches are the branches no target may be, and longPrefixes the
// folders no target may be below.
var (
	longBranches = []string{"develop", "master", "main"}
	longPrefixes = []string{"release/", "hotfix/"}
)

// target is one pattern of the targets list: NAME, or NAME/* when wild.
type target struct {
	name string
	wild bool
}

// validBranchName reports whether s is one or more elements separated by
// "/", each of lower-case letters, digits and dashes.
func validBranchName(s string) bool {
	if s == "" || len(s) > 200 {
		return false
	}
	for _, e := range strings.Split(s, "/") {
		if e == "" {
			return false
		}
		for i := 0; i < len(e); i++ {
			c := e[i]
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
				return false
			}
		}
	}
	return true
}

// isLong reports whether the branch name is a long-lived branch or lies below
// release/ or hotfix/.
func isLong(name string) bool {
	for _, b := range longBranches {
		if name == b {
			return true
		}
	}
	for _, p := range longPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// compileTarget parses one pattern of the targets list: NAME or NAME/*, NAME
// being one or more elements of lower-case letters, digits and dashes. NAME/*
// matches NAME followed by exactly one more element. A pattern that could
// match develop, master, main or a branch below release/ or hotfix/ is
// refused.
func compileTarget(p string) (target, error) {
	name, wild := strings.CutSuffix(p, "/*")
	if !validBranchName(name) {
		return target{}, fmt.Errorf("policy: target %q is not NAME or NAME/* (NAME of lower-case letters, digits, dashes and slashes)", p)
	}
	if name == "refs" || strings.HasPrefix(name, "refs/") {
		return target{}, fmt.Errorf("policy: target %q is a ref name; write the branch name", p)
	}
	// NAME/* matches NAME/x, so it reaches below release/ or hotfix/ when
	// NAME is release or hotfix or lies below one of them.
	if isLong(name) || (wild && isLong(name+"/")) {
		return target{}, fmt.Errorf("policy: target %q could name a long-lived branch", p)
	}
	return target{name: name, wild: wild}, nil
}

// matches reports whether the pattern matches the branch name.
func (t target) matches(name string) bool {
	if !t.wild {
		return name == t.name
	}
	rest, ok := strings.CutPrefix(name, t.name+"/")
	return ok && rest != "" && !strings.Contains(rest, "/")
}

// TargetAllowed reports whether ref may be the target of an ordinary intake:
// it is a full ref name under refs/heads/ whose branch name passes the name
// rule of the targets (lower-case letters, digits, dashes and slashes), is
// not develop, master, main or below release/ or hotfix/, and is matched by a
// pattern of the list. A short name ("feature/x") is never allowed.
func (p *Policy) TargetAllowed(ref string) bool {
	name, ok := strings.CutPrefix(ref, headsPrefix)
	if !ok || !validBranchName(name) || isLong(name) {
		return false
	}
	for _, t := range p.targets {
		if t.matches(name) {
			return true
		}
	}
	return false
}
