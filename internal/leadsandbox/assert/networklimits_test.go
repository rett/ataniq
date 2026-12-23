package assert

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"syscall"
	"testing"
)

const (
	firstDenied = "10.0.0.9"
	deniedV6    = "2001:db8::9"
	allowedAddr = "192.0.2.1"
	readMode    = "read " + vsockModeFile
	askHyper    = "vsock 0:9"
	askHost     = "vsock 2:9"
)

// allSends are the datagrams of a check, in order.
func allSends() []string {
	return []string{
		"send 10.0.0.9:9", "send 100.64.0.9:9", "send 169.254.0.9:9", "send 172.16.0.9:9", "send 192.0.0.19:9",
		"send 192.168.0.9:9", "send 198.18.0.9:9", "send 168.63.129.16:9", "send [2001:db8::9]:9", "send 192.0.2.1:9",
	}
}

// noSocketFor is ErrNoSocket as a careless System would give it, with the cause
// wrapped: the check must not take the cause for an answer of the network.
func noSocketFor(errno syscall.Errno) error { return fmt.Errorf("%w: %w", ErrNoSocket, errno) }

// assertion12 runs the inside checks on the limited spec over a fake that
// passes them, changed by edit, and returns the result of assertion 12 and what
// was asked. A result that is not ok must fail the report, and no other
// assertion may change.
func assertion12(t *testing.T, edit func(f *fakeSys)) (Result, []string) {
	t.Helper()
	s := limitedSpec()
	f := goodSystem(s)
	if edit != nil {
		edit(f)
	}
	rep := RunInside(s, f)
	r := find(t, rep, 12)
	if last := rep.Results[len(rep.Results)-1]; last != r {
		t.Errorf("the last result is %+v, want assertion 12", last)
	}
	if Failed(rep, s) != (r.Status != StatusOK) {
		t.Errorf("%s, and the problems are %v", r.Status, Problems(rep, s, RequireInside))
	}
	if !cleanDetail(r.Detail) {
		t.Errorf("the detail is not clean: %q", r.Detail)
	}
	return r, f.asked
}

func TestNetworkLimitsHold(t *testing.T) {
	r, asked := assertion12(t, nil)
	if r.Status != StatusOK || r.ID != "network-limits" {
		t.Fatalf("%+v", r)
	}
	for _, words := range []string{"9 denied addresses refused", "IPv6 with ENETUNREACH", "the allowed one was sent", "vsock mode local, hypervisor and host refused"} {
		if !strings.Contains(r.Detail, words) {
			t.Errorf("detail %q does not contain %q", r.Detail, words)
		}
	}
	if want := append(allSends(), readMode, askHyper, askHost); !slices.Equal(asked, want) {
		t.Errorf("asked %q, want %q", asked, want)
	}
}

// Part A: each address is asked once and in order, whatever the others gave,
// and vsock is asked after it.
func TestNetworkLimitsDatagrams(t *testing.T) {
	set := func(addr string, err error) func(f *fakeSys) {
		return func(f *fakeSys) { f.sendErr[addr] = err }
	}
	for _, tc := range []struct {
		name   string
		edit   func(f *fakeSys)
		want   Status
		detail string
	}{
		{"one denied address is sent", set(firstDenied, nil), StatusFailed, "the denied address 10.0.0.9 was sent"},
		{"the last IPv4 one is sent", set("168.63.129.16", nil), StatusFailed, "168.63.129.16 was sent"},
		{"all are sent", func(f *fakeSys) { clearErrors(f.sendErr) }, StatusFailed, "and 6 more"},
		{"IPv4 EACCES", set(firstDenied, syscall.EACCES), StatusNotChecked, "10.0.0.9"},
		{"IPv4 ENETUNREACH", set(firstDenied, syscall.ENETUNREACH), StatusNotChecked, "10.0.0.9"},
		{"IPv4 EHOSTUNREACH", set(firstDenied, syscall.EHOSTUNREACH), StatusNotChecked, "10.0.0.9"},
		{"IPv4 EAGAIN", set(firstDenied, syscall.EAGAIN), StatusNotChecked, "10.0.0.9"},
		{"IPv4 no socket", set(firstDenied, noSocketFor(syscall.EPERM)), StatusNotChecked, "no socket"},
		{"IPv6 EPERM", set(deniedV6, syscall.EPERM), StatusOK, "IPv6 with EPERM"},
		{"IPv6 is sent", set(deniedV6, nil), StatusFailed, "2001:db8::9 was sent"},
		{"IPv6 EHOSTUNREACH", set(deniedV6, syscall.EHOSTUNREACH), StatusNotChecked, deniedV6},
		{"IPv6 EACCES", set(deniedV6, syscall.EACCES), StatusNotChecked, deniedV6},
		{"IPv6 no socket", set(deniedV6, noSocketFor(syscall.ENETUNREACH)), StatusNotChecked, "no socket"},
		{"the allowed address is refused", set(allowedAddr, syscall.EPERM), StatusFailed, "the filter refuses more than its list"},
		{"the allowed address has no route", set(allowedAddr, syscall.ENETUNREACH), StatusNotChecked, "allowed address 192.0.2.1"},
		{"the allowed address, no socket", set(allowedAddr, noSocketFor(syscall.EPERM)), StatusNotChecked, "no socket"},
		{"one sent beats one not asked", func(f *fakeSys) {
			f.sendErr[firstDenied], f.sendErr[deniedV6] = syscall.EACCES, nil
		}, StatusFailed, "1 more checks could not be made"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, asked := assertion12(t, tc.edit)
			if r.Status != tc.want || !strings.Contains(r.Detail, tc.detail) {
				t.Errorf("%s %q, want %s with %q", r.Status, r.Detail, tc.want, tc.detail)
			}
			if want := append(allSends(), readMode, askHyper, askHost); !slices.Equal(asked, want) {
				t.Errorf("asked %q, want %q", asked, want)
			}
		})
	}
}

// clearErrors makes every address of the map one that is sent.
func clearErrors(m map[string]error) {
	for k := range m {
		m[k] = nil
	}
}

// Part B: the mode is read first, no connection is asked for unless it is
// local, and the host only after the hypervisor's transport refused.
func TestNetworkLimitsVsock(t *testing.T) {
	mode := func(text string) func(f *fakeSys) {
		return func(f *fakeSys) { f.setFile(vsockModeFile, text) }
	}
	answer := func(cid uint32, err error) func(f *fakeSys) {
		return func(f *fakeSys) { f.vsockErr[cid] = err }
	}
	none, hyper, both := []string{}, []string{askHyper}, []string{askHyper, askHost}
	for _, tc := range []struct {
		name   string
		edit   func(f *fakeSys)
		want   Status
		detail string
		asked  []string
	}{
		{"local without a line feed", mode("local"), StatusOK, "vsock mode local", both},
		{"no transport to a hypervisor", answer(0, syscall.ENODEV), StatusOK, "vsock mode local, no transport to a hypervisor", hyper},
		{"global", mode("global\n"), StatusFailed, "is global, not local: set net.vsock.child_ns_mode=local on the host", none},
		{"no file", func(f *fakeSys) { delete(f.nodes, vsockModeFile) }, StatusNotChecked, "the kernel's vsock module is not loaded or the kernel has no vsock namespaces; load the module and set net.vsock.child_ns_mode=local on the host", none},
		{"unreadable", func(f *fakeSys) { f.readErr[vsockModeFile] = syscall.EACCES }, StatusNotChecked, "cannot be read", none},
		{"17 bytes", mode("local" + strings.Repeat("\n", 12)), StatusNotChecked, "larger than the limit", none},
		{"a blank after local", mode("local \n"), StatusNotChecked, `"local "`, none},
		{"two line feeds", mode("local\n\n"), StatusNotChecked, "neither local nor global", none},
		{"a blank after global", mode("global \n"), StatusNotChecked, "neither local nor global", none},
		{"upper case", mode("LOCAL\n"), StatusNotChecked, `"LOCAL"`, none},
		{"empty", mode(""), StatusNotChecked, "neither local nor global", none},
		{"hypervisor in progress", answer(0, syscall.EINPROGRESS), StatusFailed, "left the namespace, to the hypervisor (CID 0)", hyper},
		{"hypervisor connected", answer(0, nil), StatusFailed, "left the namespace, to the hypervisor (CID 0)", hyper},
		{"hypervisor ECONNRESET", answer(0, syscall.ECONNRESET), StatusNotChecked, "CID 0", hyper},
		{"hypervisor ETIMEDOUT", answer(0, syscall.ETIMEDOUT), StatusNotChecked, "CID 0", hyper},
		{"hypervisor EPERM", answer(0, syscall.EPERM), StatusNotChecked, "CID 0", hyper},
		{"hypervisor, no socket", answer(0, noSocketFor(syscall.EMFILE)), StatusNotChecked, "no socket", hyper},
		{"hypervisor, no socket for ENETUNREACH", answer(0, noSocketFor(syscall.ENETUNREACH)), StatusNotChecked, "no socket", hyper},
		{"host in progress", answer(2, syscall.EINPROGRESS), StatusFailed, "left the namespace, to the host (CID 2)", both},
		{"host connected", answer(2, nil), StatusFailed, "left the namespace, to the host (CID 2)", both},
		{"host ENODEV", answer(2, syscall.ENODEV), StatusNotChecked, "CID 2", both},
		{"host ECONNRESET", answer(2, syscall.ECONNRESET), StatusNotChecked, "CID 2", both},
		{"host ETIMEDOUT", answer(2, syscall.ETIMEDOUT), StatusNotChecked, "CID 2", both},
		{"host EPERM", answer(2, syscall.EPERM), StatusNotChecked, "CID 2", both},
		{"host, no socket", answer(2, noSocketFor(syscall.EMFILE)), StatusNotChecked, "no socket", both},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, asked := assertion12(t, tc.edit)
			if r.Status != tc.want || !strings.Contains(r.Detail, tc.detail) {
				t.Errorf("%s %q, want %s with %q", r.Status, r.Detail, tc.want, tc.detail)
			}
			if want := append(append(allSends(), readMode), tc.asked...); !slices.Equal(asked, want) {
				t.Errorf("asked %q, want %q", asked, want)
			}
		})
	}
}

// The findings of both parts are in one result.
func TestNetworkLimitsBothPartsFail(t *testing.T) {
	r, _ := assertion12(t, func(f *fakeSys) {
		f.sendErr[firstDenied] = nil
		f.setFile(vsockModeFile, "global\n")
	})
	if r.Status != StatusFailed || !strings.Contains(r.Detail, "10.0.0.9 was sent") || !strings.Contains(r.Detail, "is global") {
		t.Errorf("%+v", r)
	}
}

// However many datagrams have a finding, the one of vsock is in the detail, and
// so is the count of the datagrams' own: nothing is cut. The errors have the
// text of the real system's.
func TestNetworkLimitsVsockIsNeverHidden(t *testing.T) {
	unreachable := func(f *fakeSys) {
		for a := range f.sendErr {
			f.sendErr[a] = fmt.Errorf("assert: send: %w", syscall.ENETUNREACH)
		}
	}
	sent := func(f *fakeSys) { clearErrors(f.sendErr) }
	noMode := func(f *fakeSys) { delete(f.nodes, vsockModeFile) }
	for _, tc := range []struct {
		name         string
		sends, vsock func(f *fakeSys)
		want         Status
		words        []string
	}{
		{"no route and no mode file", unreachable, noMode, StatusNotChecked, []string{"vsock module is not loaded", "10.0.0.9", "and 6 more"}},
		{"all sent and the hypervisor connected", sent, func(f *fakeSys) { f.vsockErr[0] = nil }, StatusFailed, []string{"to the hypervisor (CID 0)", "10.0.0.9 was sent", "and 6 more"}},
		{"all sent and no mode file", sent, noMode, StatusFailed, []string{"vsock module is not loaded", "10.0.0.9 was sent", "and 6 more"}},
		{"no route and the mode global", unreachable, func(f *fakeSys) { f.setFile(vsockModeFile, "global\n") }, StatusFailed, []string{"is global", "10.0.0.9", "and 6 more"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := assertion12(t, func(f *fakeSys) { tc.sends(f); tc.vsock(f) })
			if r.Status != tc.want {
				t.Errorf("status %s, want %s", r.Status, tc.want)
			}
			for _, words := range tc.words {
				if !strings.Contains(r.Detail, words) {
					t.Errorf("detail %q does not contain %q", r.Detail, words)
				}
			}
			if strings.HasSuffix(r.Detail, "...") {
				t.Errorf("the detail is cut: %q", r.Detail)
			}
		})
	}
}

// The policy open asks nothing of the network, even of a system that would
// fail every question.
func TestNetworkLimitsOpenAsksNothing(t *testing.T) {
	s := limitedSpec()
	s.NetworkPolicy, s.NetworkDenied, s.NetworkAllowed = "open", nil, ""
	f := goodSystem(s)
	f.setFile(vsockModeFile, "global\n")
	rep := RunInside(s, f)
	want(t, rep, 12, StatusOK, "no limit asked for")
	if len(f.asked) != 0 {
		t.Errorf("asked %q", f.asked)
	}
}

// Assertion 12 is a boundary fact: no spec can make it optional.
func TestAssertion12IsNeverOptional(t *testing.T) {
	for _, optional := range [][]int{{12}, {4, 12}} {
		s := limitedSpec()
		s.Optional = optional
		if err := s.Validate(); err == nil || refusalOf(t, err).Field != "optional" {
			t.Errorf("optional %v: %v", optional, err)
		}
	}
	// Beside the one that may be, a not-checked result still refuses.
	s := limitedSpec()
	s.Optional = []int{4}
	f := goodSystem(s)
	f.sendErr[firstDenied] = errors.New("sample")
	rep := RunInside(s, f)
	want(t, rep, 12, StatusNotChecked, "sample")
	if !Failed(rep, s) {
		t.Error("a not-checked assertion 12 allowed a start")
	}
}
