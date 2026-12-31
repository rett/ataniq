package assert

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"
	"syscall"
	"testing"

	"ataniq/internal/leadsandbox/profile"
)

func TestOpenDescriptors(t *testing.T) {
	add := func(more ...Descriptor) func(f *fakeSys) {
		return func(f *fakeSys) { f.descriptors = append(f.descriptors, more...) }
	}
	fails := func(err error) func(f *fakeSys) { return func(f *fakeSys) { f.descriptorsErr = err } }
	for _, tc := range []struct {
		name   string
		edit   func(f *fakeSys)
		want   Status
		detail string
	}{
		{"the listed ones", nil, StatusOK, "; no descriptor above 2 is open but the listed [4 5]"},
		{"fewer than listed", func(f *fakeSys) { f.descriptors = f.descriptors[:4] }, StatusOK, "the listed [4 5]"},
		{"the runtime's poller", add(Descriptor{6, true, "anon_inode:[eventpoll]"}, Descriptor{7, true, "anon_inode:[eventfd]"}), StatusOK, "the listed [4 5]"},
		{"a leaked socket", add(Descriptor{9, false, "socket:[4242]"}), StatusFailed, `descriptor 9 is open and is not one of the listed [4 5]: "socket:[4242]"`},
		{"a leaked folder", add(Descriptor{3, false, "/run/example"}), StatusFailed, `descriptor 3 is open and is not one of the listed [4 5]: "/run/example"`},
		{"one that is close-on-exec", add(Descriptor{9, true, "socket:[4242]"}), StatusFailed, "descriptor 9 is open"},
		{"a leaked poller", add(Descriptor{9, false, "anon_inode:[eventpoll]"}), StatusFailed, "descriptor 9 is open"},
		{"a leaked event descriptor", add(Descriptor{9, false, "anon_inode:[eventfd]"}), StatusFailed, "descriptor 9 is open"},
		{"another anonymous kind", add(Descriptor{9, true, "anon_inode:[io_uring]"}), StatusFailed, "descriptor 9 is open"},
		{"a high number", add(Descriptor{4096, false, "socket:[4242]"}), StatusFailed, "descriptor 4096 is open"},
		{"a target with a control character", add(Descriptor{9, false, "/tmp/a\nb"}), StatusFailed, "descriptor 9 is open"},
		{"too many", fails(fmt.Errorf("list: %w", ErrTooLarge)), StatusFailed, "more than 256 descriptors are open"},
		{"a list that cannot be read", fails(syscall.EACCES), StatusNotChecked, "the open descriptors cannot be listed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := only(t, 1, tc.edit)
			if r.Status != tc.want || !strings.Contains(r.Detail, tc.detail) {
				t.Errorf("%s %q, want %s with %q", r.Status, r.Detail, tc.want, tc.detail)
			}
		})
	}
	s := socketSpec(t)
	f := goodSystem(s)
	want(t, RunInside(s, egressOnly{f, f}), 1, StatusNotChecked, "cannot list the open descriptors")
}

// A leaked descriptor is named first, whatever else assertion 1 finds.
func TestLeakedDescriptorIsNeverHidden(t *testing.T) {
	s := socketSpec(t)
	f := goodSystem(s)
	f.descriptors = append(f.descriptors, Descriptor{9, false, "socket:[4242]"})
	for _, p := range s.HolderPaths {
		f.setFile(p, "")
	}
	f.setMount(s.OwnerPaths[0], true)
	if r := find(t, RunInside(s, f), 1); r.Status != StatusFailed || !strings.HasPrefix(r.Detail, "descriptor 9 ") {
		t.Errorf("%s %q", r.Status, r.Detail)
	}
}

// The other policies neither list the descriptors nor have the field.
func TestOtherPoliciesHaveNoDescriptorList(t *testing.T) {
	for _, s := range []Spec{testSpec(profile.Runtimes()[0]), limitedSpec(), proxySpec(t)} {
		f := goodSystem(s)
		f.descriptorsErr = errors.New("a list the test did not expect")
		if r := find(t, RunInside(s, f), 1); r.Status != StatusOK || strings.Contains(r.Detail, "descriptor") {
			t.Errorf("%s: %+v", s.NetworkPolicy, r)
		}
		if data, err := EncodeSpec(s); err != nil || bytes.Contains(data, []byte("open_descriptors")) {
			t.Errorf("%s: the spec names the field: %v", s.NetworkPolicy, err)
		}
		s.OpenDescriptors = []int{4}
		if r := refusalOf(t, s.Validate()); r.Field != "open_descriptors" {
			t.Errorf("%s: %v", s.NetworkPolicy, r)
		}
	}
}

func TestSpecOpenDescriptors(t *testing.T) {
	s := socketSpec(t)
	data, err := EncodeSpec(s)
	if err != nil {
		t.Fatal(err)
	}
	if back, err := DecodeSpecBytes(data); err != nil || !slices.Equal(back.OpenDescriptors, []int{4, 5}) {
		t.Errorf("%v, %v", back.OpenDescriptors, err)
	}
	var many []int
	for n := 3; n < 3+MaxOpenDescriptors+1; n++ {
		many = append(many, n)
	}
	for _, tc := range []struct {
		list  []int
		field string
	}{
		{nil, "open_descriptors"},
		{many, "open_descriptors"},
		{[]int{2, 4}, "open_descriptors[0]"},
		{[]int{-1}, "open_descriptors[0]"},
		{[]int{1024}, "open_descriptors[0]"},
		{[]int{4, 4}, "open_descriptors[1]"},
		{[]int{5, 4}, "open_descriptors[1]"},
	} {
		s.OpenDescriptors = tc.list
		if r := refusalOf(t, s.Validate()); r.Field != tc.field {
			t.Errorf("%v: refused %s, want %s", tc.list, r.Field, tc.field)
		}
	}
	for _, list := range [][]int{{3}, {1023}, many[:MaxOpenDescriptors]} {
		s.OpenDescriptors = list
		if err := s.Validate(); err != nil {
			t.Errorf("%v: %v", list, err)
		}
	}
}

// socketInputs are profileInputs for the policy without a network device.
func socketInputs() profile.Inputs {
	in := profileInputs(profile.Runtimes()[0])
	in.Network = "provider-socket/1"
	in.EgressSocketDir = "/run/user/1000/ataniq/egress/sample"
	in.SeccompFile, in.SeccompSHA256 = "/srv/owned/seccomp/filter.bpf", strings.Repeat("ab", 32)
	return in
}

// socketFacts are the facts of a host for socketInputs.
func socketFacts(t *testing.T) HostFacts {
	return HostFacts{
		HolderPaths: []string{"/run/example/holder.sock"}, LoopbackTCP: "127.0.0.1:40123",
		AbstractSocket: "example-canary-1", ProviderHost: socketPolicy(t).TunnelHosts()[0], ManagedMarker: "m",
		OpenDescriptors: []int{5, 4},
	}
}

func TestNewSpecSocketPolicy(t *testing.T) {
	in, facts := socketInputs(), socketFacts(t)
	s, err := NewSpec(in, insideEnv(t, in), facts)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.OpenDescriptors, []int{4, 5}) || !slices.Equal(facts.OpenDescriptors, []int{5, 4}) {
		t.Errorf("descriptors %v from %v", s.OpenDescriptors, facts.OpenDescriptors)
	}
	if !s.SeccompExpected || s.NetworkAllowed != "" || !slices.Equal(s.NetworkDenied, policySentinels(socketPolicy(t))) {
		t.Errorf("filter %v, denied %q, allowed %q", s.SeccompExpected, s.NetworkDenied, s.NetworkAllowed)
	}
	in.SeccompFile, in.SeccompSHA256 = "", ""
	if _, err := NewSpec(in, insideEnv(t, in), facts); err == nil || refusalOf(t, err).Field != "seccomp_expected" {
		t.Errorf("a profile without a filter: %v", err)
	}
}
