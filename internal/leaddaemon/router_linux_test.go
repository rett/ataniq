//go:build linux

package leaddaemon

import (
	"context"
	"errors"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"ataniq/internal/leadlifecycle"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
)

const (
	rtRoleOne   = "sample-one/lead"
	rtRoleTwo   = "sample-two/lead"
	rtRoleThree = "sample-three/lead"
	rtRoleOther = "sample-other/lead"
	rtTag       = "0123456789abcdef"
	rtTagEnv    = "ATANIQ_AUTHORITY_TAG=0123456789abcdef"
)

var errRtSentinel = errors.New("sample sentinel refusal")

func rtRole(t *testing.T, text string) leadrole.Role {
	t.Helper()
	r, err := leadrole.Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// rtPreflight and rtHolder count their calls.
type rtPreflight struct {
	calls []leadrole.Role
	err   error
}

func (p *rtPreflight) Check(_ context.Context, role leadrole.Role, _ leadregistry.Entry) error {
	p.calls = append(p.calls, role)
	return p.err
}

type rtHolder struct {
	calls []leadrole.Role
	argv  []string
	dir   string
	env   []string
	err   error
}

func (h *rtHolder) Build(role leadrole.Role, _ leadregistry.Entry, _ leadregistry.Intent) ([]string, string, []string, error) {
	h.calls = append(h.calls, role)
	return h.argv, h.dir, h.env, h.err
}

// rtSeams is one role's seams over the fakes; a nil pre or hold is a nil seam.
type rtSeams struct {
	role   leadrole.Role
	pre    *rtPreflight
	hold   *rtHolder
	limits leadunit.Limits
}

func (s *rtSeams) routedRole() leadrole.Role { return s.role }

func (s *rtSeams) routedPreflight() leadlifecycle.Preflight {
	if s.pre == nil {
		return nil
	}
	return s.pre
}

func (s *rtSeams) routedHolder() leadlifecycle.HolderCommand {
	if s.hold == nil {
		return nil
	}
	return s.hold
}

func (s *rtSeams) routedLimits() leadunit.Limits { return s.limits }

var _ roleSeams = (*rtSeams)(nil)

func rtGoodLimits(n uint64) leadunit.Limits {
	return leadunit.Limits{MemoryMax: leadunit.MinMemoryMax + n<<20, SwapMax: n << 20, TasksMax: leadunit.MinTasksMax + n}
}

func rtNewSeams(t *testing.T, text string, n uint64) *rtSeams {
	t.Helper()
	return &rtSeams{
		role:   rtRole(t, text),
		pre:    &rtPreflight{},
		hold:   &rtHolder{argv: []string{"/opt/sample/holder", text}, dir: "/srv/sample/" + strconv.FormatUint(n, 10), env: []string{"SAMPLE=" + text}},
		limits: rtGoodLimits(n),
	}
}

func rtNewRouter(t *testing.T, refused error, seams ...*rtSeams) *roleRouter[*rtSeams] {
	t.Helper()
	r := newRoleRouter[*rtSeams]("not here", refused)
	r.authorityTag = rtTag
	for _, s := range seams {
		if err := r.add(s); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func rtCalls(t *testing.T, seams ...*rtSeams) {
	t.Helper()
	for _, s := range seams {
		if s.pre != nil && len(s.pre.calls) != 0 {
			t.Errorf("preflight of %s was asked: %v", s.role, s.pre.calls)
		}
		if s.hold != nil && len(s.hold.calls) != 0 {
			t.Errorf("holder of %s was asked: %v", s.role, s.hold.calls)
		}
	}
}

// rtRefusesRole checks that role is refused by the three seams with no seam of
// the given instances asked.
func rtRefusesRole(t *testing.T, r *roleRouter[*rtSeams], role leadrole.Role, refused error, asked ...*rtSeams) {
	t.Helper()
	err := r.Check(context.Background(), role, leadregistry.Entry{})
	if !errors.Is(err, errNotALead) {
		t.Errorf("Check(%q) = %v, want errNotALead", role, err)
	}
	if refused != nil && !errors.Is(err, refused) {
		t.Errorf("Check(%q) = %v, want the router's sentinel", role, err)
	}
	if errors.Is(err, errNoPreflight) {
		t.Errorf("Check(%q) = %v, which is not a missing preflight", role, err)
	}
	argv, dir, env, err := r.Build(role, leadregistry.Entry{}, leadregistry.Intent{})
	if !errors.Is(err, errNotALead) || argv != nil || dir != "" || env != nil {
		t.Errorf("Build(%q) = %v %q %v %v", role, argv, dir, env, err)
	}
	if l := r.Limits(role); l != nil {
		t.Errorf("Limits(%q) = %+v, want nil", role, *l)
	}
	rtCalls(t, asked...)
}

func TestRouter(t *testing.T) {
	t.Run("UnknownRoleRefused", func(t *testing.T) {
		one, two := rtNewSeams(t, rtRoleOne, 1), rtNewSeams(t, rtRoleTwo, 2)
		r := rtNewRouter(t, errRtSentinel, one, two)
		rtRefusesRole(t, r, rtRole(t, rtRoleThree), errRtSentinel, one, two)
		// Without a sentinel the refusal is still errNotALead.
		r = rtNewRouter(t, nil, one, two)
		err := r.Check(context.Background(), rtRole(t, rtRoleThree), leadregistry.Entry{})
		if !errors.Is(err, errNotALead) || errors.Is(err, errRtSentinel) {
			t.Fatalf("Check without a sentinel = %v", err)
		}
		rtRefusesRole(t, r, rtRole(t, rtRoleThree), nil, one, two)
	})

	t.Run("ZeroRoleRefused", func(t *testing.T) {
		one := rtNewSeams(t, rtRoleOne, 1)
		r := rtNewRouter(t, errRtSentinel, one)
		if err := r.add(&rtSeams{pre: &rtPreflight{}, hold: &rtHolder{}}); err == nil {
			t.Fatal("a seam without a role was added")
		}
		if len(r.order) != 1 || len(r.byRole) != 1 {
			t.Fatalf("a refused add changed the router: %v %v", r.order, r.byRole)
		}
		rtRefusesRole(t, r, leadrole.Role{}, errRtSentinel, one)
	})

	t.Run("DuplicateRoleRefused", func(t *testing.T) {
		first, again := rtNewSeams(t, rtRoleOne, 1), rtNewSeams(t, rtRoleOne, 2)
		r := rtNewRouter(t, errRtSentinel, first)
		if err := r.add(again); err == nil {
			t.Fatal("a second seam for a present role was added")
		}
		if len(r.order) != 1 || len(r.byRole) != 1 || r.byRole[first.role] != first {
			t.Fatalf("a refused add changed the router: %v %v", r.order, r.byRole)
		}
		if err := r.Check(context.Background(), first.role, leadregistry.Entry{}); err != nil {
			t.Fatal(err)
		}
		_, dir, _, err := r.Build(first.role, leadregistry.Entry{}, leadregistry.Intent{})
		if err != nil || dir != first.hold.dir {
			t.Fatalf("Build = %q, %v", dir, err)
		}
		if len(first.pre.calls) != 1 || len(first.hold.calls) != 1 {
			t.Errorf("the first seams were asked %d and %d times", len(first.pre.calls), len(first.hold.calls))
		}
		rtCalls(t, again)
		if l := r.Limits(first.role); l == nil || *l != first.limits {
			t.Errorf("Limits = %v, want the first seam's %+v", l, first.limits)
		}
	})

	t.Run("NoPreflightRefused", func(t *testing.T) {
		r := rtNewRouter(t, errRtSentinel)
		bare := &rtSeams{role: rtRole(t, rtRoleOne), hold: &rtHolder{}, limits: rtGoodLimits(1)}
		if err := r.add(bare); err == nil {
			t.Fatal("a seam without a preflight was added")
		}
		if len(r.order) != 0 || len(r.byRole) != 0 {
			t.Fatalf("a refused add changed the router: %v %v", r.order, r.byRole)
		}
		// Seams whose preflight goes away after add: the check refuses and
		// does not panic, and the role is still a lead of the router.
		s := rtNewSeams(t, rtRoleTwo, 2)
		r = rtNewRouter(t, errRtSentinel, s)
		bare2 := rtNewRouter(t, nil, s)
		pre := s.pre
		s.pre = nil
		err := r.Check(context.Background(), s.role, leadregistry.Entry{})
		if !errors.Is(err, errRtSentinel) || !errors.Is(err, errNoPreflight) || errors.Is(err, errNotALead) {
			t.Fatalf("Check = %v", err)
		}
		if len(pre.calls) != 0 {
			t.Fatalf("the old preflight was asked: %v", pre.calls)
		}
		err = bare2.Check(context.Background(), s.role, leadregistry.Entry{})
		if !errors.Is(err, errNoPreflight) || errors.Is(err, errNotALead) {
			t.Fatalf("Check without a sentinel = %v", err)
		}
	})

	t.Run("NoHolderRefused", func(t *testing.T) {
		s := rtNewSeams(t, rtRoleOne, 1)
		s.hold = nil
		r := rtNewRouter(t, errRtSentinel, s)
		argv, dir, env, err := r.Build(s.role, leadregistry.Entry{}, leadregistry.Intent{})
		if !errors.Is(err, errNoHolder) || argv != nil || dir != "" || env != nil {
			t.Fatalf("Build = %v %q %v %v", argv, dir, env, err)
		}
	})

	t.Run("HolderErrorPassedThrough", func(t *testing.T) {
		s := rtNewSeams(t, rtRoleOne, 1)
		boom := errors.New("sample holder failure")
		s.hold.err = boom
		s.hold.env = []string{"SAMPLE=1"}
		r := rtNewRouter(t, errRtSentinel, s)
		argv, dir, env, err := r.Build(s.role, leadregistry.Entry{}, leadregistry.Intent{})
		if err != boom || argv != nil || dir != "" || env != nil {
			t.Fatalf("Build = %v %q %v %v", argv, dir, env, err)
		}
		if len(s.hold.calls) != 1 {
			t.Fatalf("the holder was asked %d times", len(s.hold.calls))
		}
	})

	t.Run("AuthorityTagEnvAppended", func(t *testing.T) {
		if leadrole.AuthorityTagEnv != "ATANIQ_AUTHORITY_TAG" {
			t.Fatalf("the variable is %q", leadrole.AuthorityTagEnv)
		}
		s := rtNewSeams(t, rtRoleOne, 1)
		// A slice with spare capacity: the router must not write past its length.
		backing := make([]string, 2, 8)
		backing[0], backing[1] = "SAMPLE=1", "OTHER=2"
		s.hold.env = backing
		r := rtNewRouter(t, errRtSentinel, s)
		argv, dir, env, err := r.Build(s.role, leadregistry.Entry{}, leadregistry.Intent{})
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(env, []string{"SAMPLE=1", "OTHER=2", rtTagEnv}) {
			t.Fatalf("env = %v", env)
		}
		if !reflect.DeepEqual(argv, s.hold.argv) || dir != s.hold.dir {
			t.Fatalf("argv, dir = %v %q", argv, dir)
		}
		if backing[:3][2] != "" {
			t.Fatalf("the holder's slice was written past its length: %v", backing[:3])
		}
		if !reflect.DeepEqual(s.hold.env, []string{"SAMPLE=1", "OTHER=2"}) {
			t.Fatalf("the holder's slice changed: %v", s.hold.env)
		}
		// A holder with no environment gets the tag alone.
		s.hold.env = nil
		_, _, env, err = r.Build(s.role, leadregistry.Entry{}, leadregistry.Intent{})
		if err != nil || !reflect.DeepEqual(env, []string{rtTagEnv}) {
			t.Fatalf("env = %v, %v", env, err)
		}
		// A holder that already names the variable is refused, whatever the
		// value, and nothing is returned.
		for _, named := range []string{"ATANIQ_AUTHORITY_TAG=x", "ATANIQ_AUTHORITY_TAG=", "ATANIQ_AUTHORITY_TAG"} {
			s.hold.env = []string{"SAMPLE=1", named}
			argv, dir, env, err := r.Build(s.role, leadregistry.Entry{}, leadregistry.Intent{})
			if !errors.Is(err, errTagInEnv) || argv != nil || dir != "" || env != nil {
				t.Errorf("Build with %q = %v %q %v %v", named, argv, dir, env, err)
			}
		}
		// A different variable that merely starts with the name is not it.
		s.hold.env = []string{"ATANIQ_AUTHORITY_TAG_X=1"}
		_, _, env, err = r.Build(s.role, leadregistry.Entry{}, leadregistry.Intent{})
		if err != nil || !reflect.DeepEqual(env, []string{"ATANIQ_AUTHORITY_TAG_X=1", rtTagEnv}) {
			t.Fatalf("env = %v, %v", env, err)
		}
	})

	t.Run("MissingTagRefused", func(t *testing.T) {
		s := rtNewSeams(t, rtRoleOne, 1)
		r := rtNewRouter(t, errRtSentinel, s)
		for _, tag := range []string{"", "0123456789abcde", "0123456789abcdef0", "0123456789ABCDEF", "0123456789abcdeg", "0123456789abcde "} {
			r.authorityTag = tag
			argv, dir, env, err := r.Build(s.role, leadregistry.Entry{}, leadregistry.Intent{})
			if !errors.Is(err, errNoAuthorityTag) || argv != nil || dir != "" || env != nil {
				t.Errorf("Build with tag %q = %v %q %v %v", tag, argv, dir, env, err)
			}
		}
		if len(s.hold.calls) != 0 {
			t.Fatalf("the holder was asked with no valid tag: %v", s.hold.calls)
		}

		r.authorityTag = ""
		good := strings.Repeat("0123456789abcdef", 4)
		if err := r.setAuthority(good); err != nil || r.authorityTag != good[:16] {
			t.Fatalf("setAuthority = %v, tag %q", err, r.authorityTag)
		}
		for _, bad := range []string{good[:63], strings.ToUpper(good), good + "0", ""} {
			before := r.authorityTag
			if err := r.setAuthority(bad); !errors.Is(err, leadrole.ErrInvalid) {
				t.Errorf("setAuthority(%q) = %v", bad, err)
			}
			if r.authorityTag != before {
				t.Errorf("setAuthority(%q) changed the tag to %q", bad, r.authorityTag)
			}
		}
		// An empty tag stays empty, so the build refuses.
		r.authorityTag = ""
		if err := r.setAuthority(good[:63]); !errors.Is(err, leadrole.ErrInvalid) || r.authorityTag != "" {
			t.Fatalf("setAuthority = %v, tag %q", err, r.authorityTag)
		}
		if _, _, _, err := r.Build(s.role, leadregistry.Entry{}, leadregistry.Intent{}); !errors.Is(err, errNoAuthorityTag) {
			t.Fatalf("Build = %v", err)
		}
	})

	t.Run("LimitsFromSeams", func(t *testing.T) {
		one, two := rtNewSeams(t, rtRoleOne, 1), rtNewSeams(t, rtRoleTwo, 2)
		r := rtNewRouter(t, errRtSentinel, one, two)
		for _, s := range []*rtSeams{one, two} {
			l := r.Limits(s.role)
			if l == nil || *l != s.limits {
				t.Fatalf("Limits(%s) = %v, want %+v", s.role, l, s.limits)
			}
			if err := l.Validate(); err != nil {
				t.Fatal(err)
			}
			l.MemoryMax, l.TasksMax = 1, 1
			if again := r.Limits(s.role); again == nil || *again != s.limits {
				t.Fatalf("a change of the answer changed the next one: %v", again)
			}
		}
		if *r.Limits(one.role) == *r.Limits(two.role) {
			t.Fatal("two roles got the same limits")
		}
		// The router invents none: zero in, zero out, and the lifecycle's own
		// validation refuses that.
		zero := rtNewSeams(t, rtRoleThree, 3)
		zero.limits = leadunit.Limits{}
		r = rtNewRouter(t, errRtSentinel, zero)
		l := r.Limits(zero.role)
		if l == nil || *l != (leadunit.Limits{}) {
			t.Fatalf("Limits = %v", l)
		}
		if err := l.Validate(); err == nil {
			t.Fatal("zero limits validate")
		}
	})

	t.Run("LookupReadsBack", func(t *testing.T) {
		one, two := rtNewSeams(t, rtRoleOne, 1), rtNewSeams(t, rtRoleTwo, 2)
		r := rtNewRouter(t, errRtSentinel, one, two)
		if s, ok := r.lookup(rtRoleTwo); !ok || s != two {
			t.Fatalf("lookup(%q) = %v, %v", rtRoleTwo, s, ok)
		}
		if s, ok := r.lookup(rtRoleOne); !ok || s != one {
			t.Fatalf("lookup(%q) = %v, %v", rtRoleOne, s, ok)
		}
		for _, text := range []string{rtRoleOther, "", rtRoleOne + " ", " " + rtRoleOne, rtRoleOne + "/", "/" + rtRoleOne, "sample-one", "not a role", "SAMPLE-ONE/lead", "sample-one/lead\n"} {
			if s, ok := r.lookup(text); ok || s != nil {
				t.Errorf("lookup(%q) = %v, %v", text, s, ok)
			}
		}
	})

	t.Run("OrderIsAddOrder", func(t *testing.T) {
		r := rtNewRouter(t, errRtSentinel)
		three, one, two := rtNewSeams(t, rtRoleThree, 3), rtNewSeams(t, rtRoleOne, 1), rtNewSeams(t, rtRoleTwo, 2)
		if err := r.add(three); err != nil {
			t.Fatal(err)
		}
		if err := r.add(&rtSeams{}); err == nil {
			t.Fatal("a seam without a role was added")
		}
		if err := r.add(one); err != nil {
			t.Fatal(err)
		}
		if err := r.add(rtNewSeams(t, rtRoleThree, 9)); err == nil {
			t.Fatal("a duplicate was added")
		}
		if err := r.add(two); err != nil {
			t.Fatal(err)
		}
		want := []leadrole.Role{three.role, one.role, two.role}
		if !reflect.DeepEqual(r.order, want) {
			t.Fatalf("order = %v, want %v", r.order, want)
		}
	})

	t.Run("NoCanaryImport", func(t *testing.T) {
		forbidden := []string{"internal/leadcanary", "internal/leadcontrol", "internal/leadchat", "internal/leadholder/canaryroot",
			"internal/leadholder/sandboxstart", "internal/approval/ownerchannel", "internal/approval/ownerjournal",
			"internal/approval/hostadapter", "internal/genesis/thread"}
		root := filepath.Join("..", "..")
		f, err := parser.ParseFile(token.NewFileSet(), "router_linux.go", nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		via := map[string]string{}
		for _, imp := range f.Imports {
			p, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(p, modulePath+"/") {
				continue
			}
			via[p] = "router_linux.go"
			for q, from := range closure(t, root, filepath.Join(root, strings.TrimPrefix(p, modulePath+"/"))) {
				if _, ok := via[q]; !ok {
					via[q] = from
				}
			}
		}
		if len(via) <= 5 {
			t.Fatalf("the closure holds %d packages, so the case read no graph: %v", len(via), via)
		}
		for p, from := range via {
			rel := strings.TrimPrefix(p, modulePath+"/")
			for _, f := range forbidden {
				if rel == f || strings.HasPrefix(rel, f+"/") {
					t.Errorf("the router reaches %s through %s", p, from)
				}
			}
		}
	})
}
