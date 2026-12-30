//go:build linux && (amd64 || arm64)

package netproof

import (
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The lists of a workload unit, written out: the denied prefixes of the network
// policy drop-local/1 with one address of the host after them, and its one
// allowed prefix.
const (
	listDeny = "0.0.0.0/8 10.0.0.0/8 100.64.0.0/10 168.63.129.16/32 169.254.0.0/16 172.16.0.0/12 192.0.0.0/24 " +
		"192.168.0.0/16 198.18.0.0/15 224.0.0.0/4 240.0.0.0/4 ::/0 203.0.113.7/32"
	listAllow = "::1/128"

	listUnit  = "ataniq-m2-0123456789abcdef0123456789abcdef-workload.service"
	listSlice = "ataniq-0123456789abcdef.slice"
	listCg    = "/ataniq.slice/" + listSlice + "/" + listUnit
)

func prefixesOf(list string) []netip.Prefix {
	var out []netip.Prefix
	for _, f := range strings.Fields(list) {
		out = append(out, netip.MustParsePrefix(f))
	}
	return out
}

func wantLists() Lists { return Lists{Deny: prefixesOf(listDeny), Allow: prefixesOf(listAllow)} }

// listShow is the show output of a workload unit that passes.
func listShow() map[string]string {
	p := goodShow()
	p["Id"], p["Slice"], p["ControlGroup"] = listUnit, listSlice, listCg
	p["IPAddressDeny"], p["IPAddressAllow"] = listDeny, listAllow
	return p
}

// listSource is a host whose workload unit passes: its slices are those of a
// managed unit, up to the root slice.
func listSource() *fakeSource {
	src := newSource()
	src.shows = []string{render(listShow())}
	src.slices = map[string]string{
		listSlice:      renderSlice(goodSlice(listSlice, "ataniq.slice")),
		"ataniq.slice": renderSlice(goodSlice("ataniq.slice", RootSlice)),
		RootSlice:      renderSlice(goodSlice(RootSlice, "")),
	}
	src.proc = "0::" + listCg + "\n"
	return src
}

func reversed(list string) string {
	f := strings.Fields(list)
	for i, j := 0, len(f)-1; i < j; i, j = i+1, j-1 {
		f[i], f[j] = f[j], f[i]
	}
	return strings.Join(f, " ")
}

func TestNetproofListsPass(t *testing.T) {
	src := listSource()
	got, err := ProveLists(src, listUnit, wantLists())
	if err != nil {
		t.Fatal(err)
	}
	if want := (Proof{InvocationID: testInv, ControlGroup: listCg, Ingress: 1, Egress: 1}); got != want {
		t.Errorf("proof %+v, want %+v", got, want)
	}
	slices := []string{"slice " + listSlice, "slice ataniq.slice", "slice " + RootSlice}
	want := append(append(append([]string{"show " + listUnit}, slices...), "proc", "query", "show "+listUnit), slices...)
	if strings.Join(src.calls, ",") != strings.Join(want, ",") {
		t.Errorf("reads %q, want %q", src.calls, want)
	}
	if src.queried != listCg {
		t.Errorf("queried %q", src.queried)
	}

	// Any order of the shown list and of the wanted one, and several programs.
	src = listSource()
	p := listShow()
	p["IPAddressDeny"] = reversed(listDeny)
	src.shows = []string{render(p)}
	src.cgroup.Egress.Programs = append(src.cgroup.Egress.Programs, Program{ID: 43, Type: progTypeCgroupSKB})
	if got, err := ProveLists(src, listUnit, wantLists()); err != nil || got.Ingress != 1 || got.Egress != 2 {
		t.Errorf("shown in reverse: %+v %v", got, err)
	}
	if _, err := ProveLists(listSource(), listUnit, Lists{Deny: prefixesOf(reversed(listDeny)), Allow: prefixesOf(listAllow)}); err != nil {
		t.Errorf("wanted in reverse: %v", err)
	}
}

func TestNetproofListsRefuseTheLists(t *testing.T) {
	without := func(list, p string) string {
		return strings.TrimSpace(strings.Replace(" "+list+" ", " "+p+" ", " ", 1))
	}
	cases := []struct {
		name, key, value string
		reason           string
	}{
		{"missing deny", "IPAddressDeny", without(listDeny, "10.0.0.0/8"), "IPAddressDeny: 1 missing, 0 unexpected; missing 10.0.0.0/8"},
		{"missing host address", "IPAddressDeny", without(listDeny, "203.0.113.7/32"), "IPAddressDeny: 1 missing, 0 unexpected; missing 203.0.113.7/32"},
		{"missing IPv6", "IPAddressDeny", without(listDeny, "::/0"), "IPAddressDeny: 1 missing, 0 unexpected; missing ::/0"},
		{"extra deny", "IPAddressDeny", listDeny + " 192.0.2.0/24", "IPAddressDeny: 0 missing, 1 unexpected; unexpected 192.0.2.0/24"},
		{"changed deny", "IPAddressDeny", strings.Replace(listDeny, "10.0.0.0/8", "10.0.0.0/9", 1), "IPAddressDeny: 1 missing, 1 unexpected; missing 10.0.0.0/8; unexpected 10.0.0.0/9"},
		{"deny any", "IPAddressDeny", "any", "IPAddressDeny: 12 missing, 1 unexpected; missing 0.0.0.0/8 10.0.0.0/8 100.64.0.0/10 and 9 more; unexpected 0.0.0.0/0"},
		{"deny any as a set", "IPAddressDeny", "0.0.0.0/0 ::/0", "IPAddressDeny: 12 missing, 1 unexpected"},
		// The whole list is missing: the counts and the first few come first.
		{"empty deny", "IPAddressDeny", "", "IPAddressDeny: 13 missing, 0 unexpected; missing 0.0.0.0/8 10.0.0.0/8 100.64.0.0/10 and 10 more"},
		{"all missing and one extra", "IPAddressDeny", "192.0.2.0/24", "IPAddressDeny: 13 missing, 1 unexpected; missing 0.0.0.0/8 10.0.0.0/8 100.64.0.0/10 and 10 more; unexpected 192.0.2.0/24"},
		{"deny repeated", "IPAddressDeny", listDeny + " ::/0", "not a list of prefixes"},
		{"deny not a list", "IPAddressDeny", "every thing", `IPAddressDeny is "every thing", not a list of prefixes`},
		{"missing allow", "IPAddressAllow", "", "IPAddressAllow: 1 missing, 0 unexpected; missing ::1/128"},
		{"extra allow", "IPAddressAllow", "::1/128 192.0.2.4/32", "IPAddressAllow: 0 missing, 1 unexpected; unexpected 192.0.2.4/32"},
		{"allow any", "IPAddressAllow", "any", "IPAddressAllow is any, not a list of prefixes"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := listShow()
			p[c.key] = c.value
			src := listSource()
			src.shows = []string{render(p)}
			got, err := ProveLists(src, listUnit, wantLists())
			if !errors.Is(err, ErrRefused) || got != (Proof{}) || !strings.Contains(err.Error(), c.reason) {
				t.Fatalf("%+v %v, want a refusal with %q", got, err, c.reason)
			}
			// A refusal of two lists that differ, without the text every one
			// starts with, is short enough to reach the reader whole.
			if n := len(err.Error()) - len(ErrRefused.Error()); strings.Contains(c.reason, " missing, ") && n > 160 {
				t.Errorf("the refusal is %d bytes: %v", n, err)
			}
			if src.queried != "" {
				t.Error("the kernel was queried after a failed settings check")
			}
			// The same list after the query is refused too.
			src = listSource()
			src.shows = []string{render(listShow()), render(p)}
			if _, err := ProveLists(src, listUnit, wantLists()); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), c.reason) {
				t.Errorf("after the query: %v", err)
			}
		})
	}
}

func TestNetproofListsRefuseTheSlices(t *testing.T) {
	parents := map[string]string{listSlice: "ataniq.slice", "ataniq.slice": RootSlice, RootSlice: ""}
	for slice, parent := range parents {
		for key, value := range map[string]string{
			"IPAddressDeny": "10.0.0.0/8", "IPAddressAllow": "192.0.2.4/32", "IPIngressFilterPath": "/sys/fs/bpf/x",
			"IPEgressFilterPath": "/sys/fs/bpf/y", "BPFProgram": "egress:/sys/fs/bpf/z", "IPAccounting": "yes",
		} {
			src := listSource()
			p := goodSlice(slice, parent)
			p[key] = value
			src.slices[slice] = renderSlice(p)
			_, err := ProveLists(src, listUnit, wantLists())
			if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "the parent slice "+slice) || !strings.Contains(err.Error(), key) {
				t.Errorf("%s on %s: %v", key, slice, err)
			}
			if src.queried != "" {
				t.Errorf("%s on %s: the kernel was queried", key, slice)
			}
		}
	}
	// The unit's own settings are held to the same rules as Prove's.
	for key, value := range map[string]string{
		"IPAccounting": "yes", "IPIngressFilterPath": "/sys/fs/bpf/x", "BPFProgram": "egress:/sys/fs/bpf/z",
		"RestrictNetworkInterfaces": "eth0", "ControlGroup": "/system.slice/" + listUnit, "MainPID": "0",
	} {
		p := listShow()
		p[key] = value
		src := listSource()
		src.shows = []string{render(p)}
		if _, err := ProveLists(src, listUnit, wantLists()); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), key) {
			t.Errorf("%s=%s: %v", key, value, err)
		}
	}
}

func TestNetproofListsRefuseTheKernel(t *testing.T) {
	cases := map[string]struct {
		setup  func(*fakeSource)
		reason string
	}{
		"no program":            {func(f *fakeSource) { f.cgroup = Cgroup{} }, "ingress (a count of 0)"},
		"ingress only":          {func(f *fakeSource) { f.cgroup.Egress.Programs = nil }, "egress (a count of 0)"},
		"egress only":           {func(f *fakeSource) { f.cgroup.Ingress.Programs = nil }, "ingress (a count of 0)"},
		"another program type":  {func(f *fakeSource) { f.cgroup.Egress.Programs[0].Type = 9 }, "not cgroup_skb"},
		"process elsewhere":     {func(f *fakeSource) { f.proc = "0::/system.slice/x.service\n" }, "not in the unit's ControlGroup"},
		"query fails":           {func(f *fakeSource) { f.queryErr = errors.New("planted") }, "planted"},
		"new invocation after":  {func(f *fakeSource) { f.shows = after("InvocationID", "1e1ffb1883f54e7d8ccef49ef5887b40") }, "changed during the query"},
		"new main process":      {func(f *fakeSource) { f.shows = after("MainPID", "4243") }, "changed during the query"},
		"list narrowed after":   {func(f *fakeSource) { f.shows = after("IPAddressDeny", "::/0") }, "12 missing"},
		"accounting on after":   {func(f *fakeSource) { f.shows = after("IPAccounting", "yes") }, "IPAccounting"},
		"slice loosened after":  {func(f *fakeSource) { f.slicesAfter = looseAfter() }, "sets IPAddressAllow"},
		"output cut after":      {func(f *fakeSource) { f.shows = []string{render(listShow()), "garbage\n"} }, "after the query"},
		"the slice is not read": {func(f *fakeSource) { f.sliceErr = errors.New("planted") }, "the slice " + listSlice},
	}
	for name, c := range cases {
		src := listSource()
		c.setup(src)
		if got, err := ProveLists(src, listUnit, wantLists()); !errors.Is(err, ErrRefused) || got != (Proof{}) || !strings.Contains(err.Error(), c.reason) {
			t.Errorf("%s: %+v %v, want a refusal with %q", name, got, err, c.reason)
		}
	}
}

// after is a unit that passes before the query and has another value after it.
func after(key, value string) []string {
	p := listShow()
	p[key] = value
	return []string{render(listShow()), render(p)}
}

// looseAfter is the slices of listSource with an allowed prefix on one.
func looseAfter() map[string]string {
	m := listSource().slices
	p := goodSlice("ataniq.slice", RootSlice)
	p["IPAddressAllow"] = "10.0.0.0/8"
	m["ataniq.slice"] = renderSlice(p)
	return m
}

func TestNetproofListsRefuseArguments(t *testing.T) {
	good := wantLists()
	refused := func(what, unit string, want Lists, reason string) {
		t.Helper()
		src := listSource()
		if got, err := ProveLists(src, unit, want); !errors.Is(err, ErrRefused) || got != (Proof{}) || !strings.Contains(err.Error(), reason) || len(src.calls) != 0 {
			t.Errorf("%s: %+v %v after %q", what, got, err, src.calls)
		}
	}
	for _, u := range []string{"", "-x.service", "a b.service", "x.slice", "a/b.service"} {
		refused("unit "+strconv.Quote(u), u, good, "not a plain service name")
	}
	bad := map[string]struct {
		list   []netip.Prefix
		reason string
	}{
		"nil":      {nil, "is empty"},
		"empty":    {[]netip.Prefix{}, "is empty"},
		"invalid":  {[]netip.Prefix{{}}, "not one masked"},
		"unmasked": {[]netip.Prefix{netip.MustParsePrefix("10.0.0.1/8")}, "holds 10.0.0.1/8, which is not one masked"},
		"mapped":   {[]netip.Prefix{netip.PrefixFrom(netip.MustParseAddr("::ffff:10.0.0.0"), 128)}, "not one masked"},
		"repeated": {prefixesOf("10.0.0.0/8 ::/0 10.0.0.0/8"), "repeats 10.0.0.0/8"},
	}
	for name, c := range bad {
		refused("deny "+name, listUnit, Lists{Deny: c.list, Allow: good.Allow}, "wanted deny list")
		refused("deny "+name, listUnit, Lists{Deny: c.list, Allow: good.Allow}, c.reason)
		refused("allow "+name, listUnit, Lists{Deny: good.Deny, Allow: c.list}, "wanted allow list")
	}
}

// deadlineSource is the running host with a stub for systemctl; the test moves
// the clock after a number of slices read.
type deadlineSource struct {
	System
	reads int
	then  func(read int)
}

func (d *deadlineSource) ShowSlice(slice string) (string, error) {
	out, err := d.System.ShowSlice(slice)
	d.reads++
	d.then(d.reads)
	return out, err
}

// TestNetproofSystemDeadline: a deadline that has passed is an error before a
// program runs and before the kernel query begins, whether it passed before the
// first read or between two; without one nothing changes.
func TestNetproofSystemDeadline(t *testing.T) {
	dir := t.TempDir()
	stub, record := filepath.Join(dir, "stub"), filepath.Join(dir, "record")
	// The stub answers for the unit and its slices from files of the test.
	script := "#!/bin/sh\nfor a; do u=$a; done\nprintf '%s\\n' \"$u\" >> '" + record + "'\nwhile IFS= read -r l; do printf '%s\\n' \"$l\"; done < '" + dir + "'/show.\"$u\"\n"
	if err := os.WriteFile(stub, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	answers := listSource().slices
	answers[listUnit] = render(listShow())
	for name, text := range answers {
		if err := os.WriteFile(filepath.Join(dir, "show."+name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ran := func() []string {
		b, err := os.ReadFile(record)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		os.Remove(record)
		return strings.Fields(string(b))
	}

	start := time.Now()
	clock := start
	now = func() time.Time { return clock }
	t.Cleanup(func() { now = time.Now })
	sys := System{Systemctl: stub, Deadline: start.Add(time.Minute)}

	// Not passed: the call runs.
	if out, err := sys.Show(listUnit); err != nil || out != render(listShow()) {
		t.Fatalf("%q %v", out, err)
	}
	if got := ran(); len(got) != 1 {
		t.Fatalf("ran %q", got)
	}

	// Exactly reached, and passed, before the first read.
	for _, at := range []time.Duration{time.Minute, time.Hour} {
		clock = start.Add(at)
		if _, err := ProveLists(sys, listUnit, wantLists()); !errors.Is(err, ErrRefused) || !errors.Is(err, errDeadline) {
			t.Errorf("the proof after the deadline: %v", err)
		}
		if _, err := sys.ShowSlice(listSlice); !errors.Is(err, errDeadline) {
			t.Errorf("ShowSlice after the deadline: %v", err)
		}
		if _, err := sys.Query(listCg); !errors.Is(err, errDeadline) {
			t.Errorf("Query after the deadline: %v", err)
		}
		if got := ran(); len(got) != 0 {
			t.Errorf("ran %q after the deadline", got)
		}
	}

	// Passed between two reads: the third slice is not read.
	clock = start
	src := &deadlineSource{System: sys, then: func(read int) {
		if read == 2 {
			clock = start.Add(time.Hour)
		}
	}}
	if _, err := ProveLists(src, listUnit, wantLists()); !errors.Is(err, ErrRefused) || !errors.Is(err, errDeadline) {
		t.Errorf("a deadline between two reads: %v", err)
	}
	if got := strings.Join(ran(), " "); got != listUnit+" "+listSlice+" ataniq.slice" {
		t.Errorf("ran %q", got)
	}

	// Without a deadline the clock refuses nothing.
	clock = start.Add(time.Hour)
	if _, err := (System{Systemctl: stub}).Show(listUnit); err != nil {
		t.Errorf("without a deadline: %v", err)
	}
}
