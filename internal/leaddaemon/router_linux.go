//go:build linux

package leaddaemon

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"ataniq/internal/leadlifecycle"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
)

// errNotALead is what the router answers for a role that is none of its
// instances'.
var errNotALead = errors.New("the role is not a lead of this daemon")

// errNoHolder is what the router answers for a role that has no holder command:
// a lead of scratch mode that is not provisioned. A holder is never started
// without the digest of the lead's profile.
var errNoHolder = errors.New("the role has no holder command")

// errNoPreflight is what the router answers for a role of its own whose seams
// give no preflight: the role is a lead of this daemon, and nothing may start
// it without a check.
var errNoPreflight = errors.New("the role has no preflight")

// errNoAuthorityTag is what the router answers to a holder launch while it has
// no valid instance authority tag.
var errNoAuthorityTag = errors.New("missing instance authority tag for holder launch")

// errTagInEnv is what the router answers when the holder's own environment
// already names the authority tag's variable: the tag has one source, the
// router.
var errTagInEnv = errors.New("the holder's environment already names the authority tag")

// roleSeams is one role's share of the lifecycle's three seams: what the
// router asks for the role. An implementation is added to a [roleRouter] under
// the role it names, and the router never calls a seam of another role.
type roleSeams interface {
	// routedRole is the role the seams answer for.
	routedRole() leadrole.Role
	// routedPreflight is the role's preflight; it is never nil in a router.
	routedPreflight() leadlifecycle.Preflight
	// routedHolder is the role's holder command, nil while it has none.
	routedHolder() leadlifecycle.HolderCommand
	// routedLimits is the role's unit limits; the router changes none of them.
	routedLimits() leadunit.Limits
}

// roleRouter is the set of roles a daemon runs, fixed when the daemon starts.
// The lifecycle's three seams, which all take the role (the preflight, the
// holder command and the limits), are answered by looking the role up, and a
// role that is not in the set is refused by each of them. There is no lock: the
// map is written before the daemon serves and only read afterwards. Every loop
// over the roles follows order.
type roleRouter[S roleSeams] struct {
	// authorityTag is derived once from the daemon identity before serving: the
	// sixteen lower-case hex digits [leadrole.ShortAuthorityTag] returns.
	authorityTag string
	byRole       map[leadrole.Role]S
	// order is the roles in the order they were added; every loop over the
	// instances (open, announce, close) follows it.
	order []leadrole.Role
	// notLead is the fixed text of the refusal of a call that names a role of
	// no instance.
	notLead string
	// refused is the sentinel the preflight's refusals wrap besides their own
	// error; nil wraps none.
	refused error
}

var (
	_ leadlifecycle.Preflight     = (*roleRouter[roleSeams])(nil)
	_ leadlifecycle.HolderCommand = (*roleRouter[roleSeams])(nil)
)

// newRoleRouter returns an empty router whose refusal of an unknown role says
// notLead and whose preflight refusals wrap refused (nil: none).
func newRoleRouter[S roleSeams](notLead string, refused error) *roleRouter[S] {
	return &roleRouter[S]{byRole: make(map[leadrole.Role]S), notLead: notLead, refused: refused}
}

// add puts a role's seams in the router, under the role they name. A role that
// is zero, a role already there and seams without a preflight are errors, and
// the router is then what it was.
func (r *roleRouter[S]) add(s S) error {
	if any(s) == nil {
		return errors.New("an instance without seams")
	}
	role := s.routedRole()
	if role.IsZero() {
		return errors.New("an instance without a role")
	}
	if _, dup := r.byRole[role]; dup {
		return errors.New("two instances have the same role")
	}
	if s.routedPreflight() == nil {
		return fmt.Errorf("the instance of %s has no preflight", role)
	}
	r.byRole[role] = s
	r.order = append(r.order, role)
	return nil
}

// setAuthority derives the authority tag from the daemon's public authority
// fingerprint. On an error, which wraps [leadrole.ErrInvalid], the tag stays as
// it was.
func (r *roleRouter[S]) setAuthority(authority string) error {
	tag, err := leadrole.ShortAuthorityTag(authority)
	if err != nil {
		return err
	}
	r.authorityTag = tag
	return nil
}

// refusal wraps the router's sentinel, when it has one, and err.
func (r *roleRouter[S]) refusal(err error) error {
	if r.refused == nil {
		return err
	}
	return fmt.Errorf("%w: %w", r.refused, err)
}

// Check is the lifecycle's preflight: the role's own preflight decides. A role
// that is not in the router, and a role of it that has no preflight, fail with
// the router's sentinel and, for the first, [errNotALead] or, for the second,
// [errNoPreflight]; no seam is asked.
func (r *roleRouter[S]) Check(ctx context.Context, role leadrole.Role, e leadregistry.Entry) error {
	s, ok := r.byRole[role]
	if !ok {
		return r.refusal(errNotALead)
	}
	p := s.routedPreflight()
	if p == nil {
		return r.refusal(errNoPreflight)
	}
	return p.Check(ctx, role, e)
}

// validTag reports whether tag is exactly sixteen lower-case hex digits.
func validTag(tag string) bool {
	if len(tag) != 16 {
		return false
	}
	for i := 0; i < len(tag); i++ {
		c := tag[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// Build is the lifecycle's holder command: the role's own builds it, and the
// router appends the authority tag to its environment, last and once. A role
// that is not in the router has none ([errNotALead]); a missing or malformed
// tag ([errNoAuthorityTag]), a role without a holder command ([errNoHolder])
// and a holder environment that names the tag's variable already
// ([errTagInEnv]) are refused, and each refusal asks no later seam. The
// holder's own slices are never written.
func (r *roleRouter[S]) Build(role leadrole.Role, e leadregistry.Entry, intent leadregistry.Intent) ([]string, string, []string, error) {
	s, ok := r.byRole[role]
	if !ok {
		return nil, "", nil, errNotALead
	}
	if !validTag(r.authorityTag) {
		return nil, "", nil, errNoAuthorityTag
	}
	h := s.routedHolder()
	if h == nil {
		return nil, "", nil, errNoHolder
	}
	argv, dir, env, err := h.Build(role, e, intent)
	if err != nil {
		return nil, "", nil, err
	}
	for _, kv := range env {
		if kv == leadrole.AuthorityTagEnv || strings.HasPrefix(kv, leadrole.AuthorityTagEnv+"=") {
			return nil, "", nil, errTagInEnv
		}
	}
	out := make([]string, 0, len(env)+1)
	out = append(out, env...)
	out = append(out, leadrole.AuthorityTagEnv+"="+r.authorityTag)
	return argv, dir, out, nil
}

// Limits is the lifecycle's limits seam: a copy of the role's own limits, and
// nil for a role that is not in the router (the preflight has refused it
// before). The router substitutes none: a seam with zero limits gets zero
// limits, which the lifecycle refuses.
func (r *roleRouter[S]) Limits(role leadrole.Role) *leadunit.Limits {
	s, ok := r.byRole[role]
	if !ok {
		return nil
	}
	l := s.routedLimits()
	return &l
}

// lookup returns the seams of the role the text names. The text is parsed and
// must read back as itself: a spelling the role grammar would turn into another
// role is no role of the router.
func (r *roleRouter[S]) lookup(text string) (S, bool) {
	var none S
	role, err := leadrole.Parse(text)
	if err != nil || role.String() != text {
		return none, false
	}
	s, ok := r.byRole[role]
	if !ok {
		return none, false
	}
	return s, true
}
