package launcher

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"reflect"
	"testing"

	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/leadsandbox/sandboxnet"
	"ataniq/internal/leadunit"
)

// tHostAddr is the rig's one host address: a private one that the policy
// denies, so the started limit is the policy's lists alone.
const tHostAddr = "10.0.0.9"

// hostAddrs returns a Config.HostAddrs that answers with the addresses.
func hostAddrs(list ...string) func() ([]netip.Addr, error) {
	out := make([]netip.Addr, len(list))
	for i, s := range list {
		out[i] = netip.MustParseAddr(s)
	}
	return func() ([]netip.Addr, error) { return out, nil }
}

// setAddrs changes what the rig's HostAddrs answers.
func (rg *rig) setAddrs(f func() ([]netip.Addr, error)) {
	rg.mu.Lock()
	defer rg.mu.Unlock()
	rg.addrs = f
}

// manyAddrs returns n public addresses, in order.
func manyAddrs(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("203.0.113.%d", i+1)
	}
	return out
}

// manyPrefixes are the same addresses as /32.
func manyPrefixes(n int) []string {
	out := manyAddrs(n)
	for i := range out {
		out[i] += "/32"
	}
	return out
}

// hostAddrCases are the addresses of a host and the prefixes, written out, that
// they add to a policy that leaves the public IPv4 addresses open.
var hostAddrCases = []struct {
	name  string
	addrs []string
	added []string
}{
	{"a private address", []string{"10.0.0.9"}, nil},
	{"one of each denied range", []string{"192.168.0.9", "172.16.0.9", "100.64.0.9", "169.254.0.9", "198.18.0.9"}, nil},
	{"a public address", []string{"203.0.113.7"}, []string{"203.0.113.7/32"}},
	{"two public ones, sorted and once", []string{"203.0.113.7", "198.51.100.4", "10.0.0.9", "203.0.113.7"}, []string{"198.51.100.4/32", "203.0.113.7/32"}},
	{"numbers and not text are sorted", []string{"203.0.113.10", "203.0.113.9"}, []string{"203.0.113.9/32", "203.0.113.10/32"}},
	{"loopback", []string{"127.0.0.1", "127.5.0.1", "::1"}, nil},
	{"IPv6", []string{"2001:db8::7", "fe80::1", "fe80::1%eth0"}, nil},
	{"IPv4 in IPv6", []string{"::ffff:203.0.113.7", "203.0.113.7", "::ffff:127.0.0.1", "::ffff:10.0.0.9"}, []string{"203.0.113.7/32"}},
	{"the most addresses", append(manyAddrs(64), "10.0.0.9", "203.0.113.1"), manyPrefixes(64)},
}

// The limit is the policy's lists and those of the host's own public IPv4
// addresses that the policy does not deny already, each once, as /32 and
// sorted, 64 at most. drop-local/1 leaves public addresses open, so it shows
// each rule; provider-only/1 denies all of IPv4, so it gets none of them, and
// no host has too many.
func TestWorkloadNetworkOfAPolicy(t *testing.T) {
	addrs := func(list []string) []netip.Addr {
		out, _ := hostAddrs(list...)()
		return out
	}
	open, closed := lookupPolicy(sandboxnet.PolicyDropLocal), lookupPolicy(sandboxnet.PolicyProviderOnly)
	for _, c := range hostAddrCases {
		for _, p := range []struct {
			policy sandboxnet.Policy
			added  []string
		}{{open, c.added}, {closed, nil}} {
			got, n, err := workloadNetwork(p.policy, addrs(c.addrs))
			if want := networkOf(p.policy, p.added...); err != nil || n != len(p.added) || !reflect.DeepEqual(got, want) {
				t.Errorf("%s, %s: %d added, %v\n got  %+v\n want %+v", p.policy.Name(), c.name, n, err, got, want)
			}
		}
	}
	many := addrs(manyAddrs(65))
	if got, n, err := workloadNetwork(open, many); got != nil || n != 0 || err == nil || err.Error() != "the host has more than 64 addresses to deny" {
		t.Errorf("%s, 65 addresses: %+v, %d added, %v", open.Name(), got, n, err)
	}
	if got, n, err := workloadNetwork(closed, many); err != nil || n != 0 || !reflect.DeepEqual(got, networkOf(closed)) {
		t.Errorf("%s, 65 addresses: %+v, %d added, %v", closed.Name(), got, n, err)
	}
}

// managedNetwork is the limit of a workload under the launcher's own policy on
// a host with these addresses, and how many of them it adds.
// TestWorkloadNetworkOfAPolicy holds the function it takes them from.
func managedNetwork(t *testing.T, list ...string) (*leadunit.Network, int) {
	t.Helper()
	host, _ := hostAddrs(list...)()
	n, added, err := workloadNetwork(launcherPolicy(), host)
	if err != nil {
		t.Fatal(err)
	}
	return n, added
}

// A started workload has the limit of the launcher's policy and of the host's
// addresses, read once and only for the workload.
func TestWorkloadNetworkLists(t *testing.T) {
	for _, c := range hostAddrCases {
		t.Run(c.name, func(t *testing.T) {
			rg := newRig(t)
			rg.setAddrs(hostAddrs(c.addrs...))
			l := rg.startLead(1, 'a')
			if rg.addrReads != 0 || rg.lastSpec().Network != nil {
				t.Errorf("the holder's start read the addresses %d times, its limit is %+v", rg.addrReads, rg.lastSpec().Network)
			}
			rg.mustOK(rg.startWorkload(l.line))
			w := rg.lastSpec()
			if want, _ := managedNetwork(t, c.addrs...); w.Unit != l.workload || !reflect.DeepEqual(w.Network, want) {
				t.Errorf("%s has the limit\n got  %+v\n want %+v", w.Unit, w.Network, want)
			}
			if rg.addrReads != 1 {
				t.Errorf("the addresses were read %d times", rg.addrReads)
			}
		})
	}
}

// Addresses that cannot be read refuse the workload as not sent: no start, no
// record, no go-file, and the slave still held, so the same launch starts its
// workload once they can be read.
func TestWorkloadNetworkUnreadable(t *testing.T) {
	list := func(a ...netip.Addr) func() ([]netip.Addr, error) {
		return func() ([]netip.Addr, error) { return a, nil }
	}
	good := netip.MustParseAddr("203.0.113.7")
	for _, c := range []struct {
		name   string
		addrs  func() ([]netip.Addr, error)
		detail string
	}{
		{"a read error", func() ([]netip.Addr, error) { return []netip.Addr{good}, errors.New("planted\nfailure") }, "the host's addresses cannot be read"},
		{"no address", list(), "the host names no address"},
		{"an address that does not parse", list(good, netip.Addr{}), "an address of the host does not parse"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rg := newRig(t)
			l := rg.startLead(1, 'a')
			slave := rg.srv.slaves[l.holder]
			rg.setAddrs(c.addrs)
			before := rg.snap()
			ok, ref := rg.startWorkload(l.line)
			rg.mustRefuse(ok, ref, brokerwire.CodeUnavailable)
			if ref.Detail != c.detail {
				t.Errorf("detail %q, want %q", ref.Detail, c.detail)
			}
			if got := rg.snap(); got != before {
				t.Errorf("starts and records %+v, were %+v", got, before)
			}
			if g := rg.goFiles(); len(g) != 0 {
				t.Errorf("go-files %v", g)
			}
			if n := rg.srv.store.st.names[l.workload]; n == nil || n.sent || n.closed != "" {
				t.Errorf("the workload's name: %+v", n)
			}
			if slave == nil || rg.srv.slaves[l.holder] != slave {
				t.Error("the slave is no longer held")
			}
			rg.setAddrs(hostAddrs("203.0.113.7"))
			rg.mustOK(rg.startWorkload(l.line))
			want, _ := managedNetwork(t, "203.0.113.7")
			if w := rg.lastSpec(); w.Unit != l.workload || !reflect.DeepEqual(w.Network, want) {
				t.Errorf("the later start: %s %+v", w.Unit, w.Network)
			}
		})
	}
}

// The refusals of a start keep their order: the addresses are read last.
func TestWorkloadNetworkIsTheLastCheck(t *testing.T) {
	rg := newRig(t)
	l := rg.startLead(1, 'a')
	rg.setAddrs(func() ([]netip.Addr, error) { return nil, errors.New("planted") })
	if err := rg.srv.cfg.GoFiles.Place(l.workload); err != nil {
		t.Fatal(err)
	}
	ok, ref := rg.startWorkload(l.line)
	rg.mustRefuse(ok, ref, brokerwire.CodeGoFilePresent)
	if err := rg.srv.cfg.GoFiles.Remove(l.workload); err != nil {
		t.Fatal(err)
	}
	if rg.addrReads != 0 {
		t.Errorf("the addresses were read %d times before the other checks passed", rg.addrReads)
	}
	ok, ref = rg.startWorkload(l.line)
	rg.mustRefuse(ok, ref, brokerwire.CodeUnavailable)
	if rg.addrReads != 1 {
		t.Errorf("the addresses were read %d times", rg.addrReads)
	}
}

// An interface address the launcher cannot read is an error and is never left
// out.
func TestInterfaceAddrs(t *testing.T) {
	n4 := &net.IPNet{IP: net.IPv4(203, 0, 113, 7), Mask: net.CIDRMask(24, 32)}
	n6 := &net.IPNet{IP: net.ParseIP("2001:db8::7"), Mask: net.CIDRMask(64, 128)}
	got, err := interfaceAddrs([]net.Addr{n4, n6})
	if err != nil || len(got) != 2 || got[0].Unmap() != netip.MustParseAddr("203.0.113.7") || got[1] != netip.MustParseAddr("2001:db8::7") {
		t.Fatalf("%v %v", got, err)
	}
	for what, bad := range map[string]net.Addr{
		"nil": nil, "a nil network": (*net.IPNet)(nil), "no address": &net.IPNet{}, "a short address": &net.IPNet{IP: net.IP{1, 2, 3}},
		"another kind": &net.UnixAddr{Name: "x", Net: "unix"},
	} {
		if got, err := interfaceAddrs([]net.Addr{n4, bad}); err == nil {
			t.Errorf("%s: %v", what, got)
		}
	}
}

// The launcher's policy is the managed policy. It is true by construction
// (networkPolicy is sandboxnet.ManagedPolicy); the test guards only a later
// hand edit that gives the launcher a policy of its own.
func TestLauncherPolicyIsTheManagedPolicy(t *testing.T) {
	if networkPolicy != sandboxnet.ManagedPolicy {
		t.Errorf("the launcher's policy is %q, the managed policy %q", networkPolicy, sandboxnet.ManagedPolicy)
	}
}
