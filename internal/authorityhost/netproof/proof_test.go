//go:build linux

package netproof

import (
	"errors"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const (
	testUnit = "ah-fetch-0016-db5a2aa.service"
	testInv  = "0e1ffb1883f54e7d8ccef49ef5887b40"
	testCg   = "/system.slice/ah-fetch-0016-db5a2aa.service"
)

var testAddr = netip.MustParseAddr("192.0.2.4")

// goodShow is the systemctl show output of a unit that passes, as systemd
// 262 prints it for a running service (read on a real host): no BPFProgram
// line, as its list is empty, and RestrictNetworkInterfaces=~, unset.
func goodShow() map[string]string {
	return map[string]string{
		"Id":                        testUnit,
		"Slice":                     "system.slice",
		"ControlGroup":              testCg,
		"IPAccounting":              "no",
		"IPAddressAllow":            "192.0.2.4/32",
		"IPAddressDeny":             "0.0.0.0/0 ::/0",
		"IPIngressFilterPath":       "",
		"IPEgressFilterPath":        "",
		"RestrictNetworkInterfaces": "~",
		"InvocationID":              testInv,
		"MainPID":                   "4242",
	}
}

// goodSlice is the systemctl show output of a parent slice that passes, as
// systemd 262 prints it: no BPFProgram line.
func goodSlice(id, parent string) map[string]string {
	return map[string]string{
		"Id":                  id,
		"Slice":               parent,
		"IPAccounting":        "no",
		"IPAddressAllow":      "",
		"IPAddressDeny":       "",
		"IPIngressFilterPath": "",
		"IPEgressFilterPath":  "",
	}
}

// sliceOrder and showOrder are the order in which systemctl prints the
// properties (not the order of the --property= list); BPFProgram, which a
// test may set, has no line in the real output, so its place is a guess.
var sliceOrder = strings.Split("Id,Slice,IPAccounting,IPAddressAllow,IPAddressDeny,IPIngressFilterPath,IPEgressFilterPath,BPFProgram", ",")

func renderSlice(p map[string]string) string {
	var b strings.Builder
	for _, k := range sliceOrder {
		if v, ok := p[k]; ok {
			b.WriteString(k + "=" + v + "\n")
		}
	}
	return b.String()
}

// goodSlices are the parent slices of the unit, as systemctl shows them.
func goodSlices() map[string]string {
	return map[string]string{
		"system.slice": renderSlice(goodSlice("system.slice", RootSlice)),
		RootSlice:      renderSlice(goodSlice(RootSlice, "")),
	}
}

var showOrder = strings.Split("Id,Slice,ControlGroup,IPAccounting,IPAddressAllow,IPAddressDeny,IPIngressFilterPath,IPEgressFilterPath,BPFProgram,RestrictNetworkInterfaces,InvocationID,MainPID", ",")

// TestNetproofOrdersHoldEveryProperty: the print orders of the fixtures name
// every property the proof asks for, once.
func TestNetproofOrdersHoldEveryProperty(t *testing.T) {
	for _, tc := range []struct {
		order []string
		list  string
	}{{showOrder, ShowProperties}, {sliceOrder, SliceProperties}} {
		got := append([]string(nil), tc.order...)
		want := strings.Split(tc.list, ",")
		sort.Strings(got)
		sort.Strings(want)
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("order %q is not the properties %q", tc.order, tc.list)
		}
	}
}

func render(p map[string]string) string {
	var b strings.Builder
	for _, k := range showOrder {
		if v, ok := p[k]; ok {
			b.WriteString(k + "=" + v + "\n")
		}
	}
	return b.String()
}

func goodCgroup() Cgroup {
	return Cgroup{
		Ingress: Attached{Flags: flagAllowMulti, Programs: []Program{{ID: 41, Type: progTypeCgroupSKB, Tag: [8]byte{0xa1, 2, 3, 4, 5, 6, 7, 8}, Name: "sd_fw_ingress"}}},
		Egress:  Attached{Flags: flagAllowMulti, Programs: []Program{{ID: 42, Type: progTypeCgroupSKB, Tag: [8]byte{9, 10, 11, 12, 13, 14, 15, 16}, Name: "sd_fw_egress"}}},
	}
}

// fakeSource answers from fixed values and records the order of its reads.
type fakeSource struct {
	shows   []string // one per call of Show; the last repeats
	showErr error
	// slices is the output of ShowSlice for each slice; after the query
	// (when set) it is slicesAfter.
	slices      map[string]string
	slicesAfter map[string]string
	sliceErr    error
	proc        string
	procErr     error
	cgroup      Cgroup
	queryErr    error
	calls       []string
	queried     string
}

func newSource() *fakeSource {
	return &fakeSource{
		shows:  []string{render(goodShow())},
		slices: goodSlices(),
		proc:   "0::" + testCg + "\n",
		cgroup: goodCgroup(),
	}
}

func (f *fakeSource) Show(unit string) (string, error) {
	f.calls = append(f.calls, "show "+unit)
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, "show ") {
			n++
		}
	}
	if f.showErr != nil {
		return "", f.showErr
	}
	if n > len(f.shows) {
		n = len(f.shows)
	}
	return f.shows[n-1], nil
}

func (f *fakeSource) ShowSlice(slice string) (string, error) {
	f.calls = append(f.calls, "slice "+slice)
	if f.sliceErr != nil {
		return "", f.sliceErr
	}
	m := f.slices
	if f.slicesAfter != nil && f.queried != "" {
		m = f.slicesAfter
	}
	out, ok := m[slice]
	if !ok {
		return "", errors.New("no such slice")
	}
	return out, nil
}

func (f *fakeSource) ProcCgroup(pid int) (string, error) {
	f.calls = append(f.calls, "proc")
	if pid != 4242 {
		return "", errors.New("wrong pid")
	}
	return f.proc, f.procErr
}

func (f *fakeSource) Query(cg string) (Cgroup, error) {
	f.calls = append(f.calls, "query")
	f.queried = cg
	return f.cgroup, f.queryErr
}

func TestNetproofProveHappyPath(t *testing.T) {
	src := newSource()
	report, err := Prove(src, testUnit, testAddr)
	if err != nil {
		t.Fatal(err)
	}
	slices := []string{"slice system.slice", "slice " + RootSlice}
	want := append(append(append([]string{"show " + testUnit}, slices...), "proc", "query", "show "+testUnit), slices...)
	if strings.Join(src.calls, ",") != strings.Join(want, ",") {
		t.Errorf("reads %q, want %q", src.calls, want)
	}
	if src.queried != testCg {
		t.Errorf("queried %q", src.queried)
	}
	wantReport := "netproof ok: unit " + testUnit + " invocation " + testInv + " cgroup " + testCg + " allow 192.0.2.4/32\n" +
		"netproof slices: system.slice -.slice; none sets an address list, a filter path, a BPF program or accounting\n" +
		"netproof ingress: flags multi id 41 tag a102030405060708 name sd_fw_ingress\n" +
		"netproof egress: flags multi id 42 tag 090a0b0c0d0e0f10 name sd_fw_egress\n" +
		"netproof not shown: that these programs are systemd's and pass only that address; that rests on the settings check\n"
	if report != wantReport {
		t.Errorf("report\n%s\nwant\n%s", report, wantReport)
	}
}

func TestNetproofProveIPv6AndAnySpelling(t *testing.T) {
	src := newSource()
	p := goodShow()
	p["IPAddressAllow"] = "2001:db8::4/128"
	p["IPAddressDeny"] = "::/0 0.0.0.0/0"
	src.shows = []string{render(p)}
	if _, err := Prove(src, testUnit, netip.MustParseAddr("2001:db8::4")); err != nil {
		t.Fatal(err)
	}
	src = newSource()
	p = goodShow()
	p["IPAddressDeny"] = "any"
	src.shows = []string{render(p)}
	if _, err := Prove(src, testUnit, testAddr); err != nil {
		t.Errorf("deny any: %v", err)
	}
}

func TestNetproofProveReportIsEscaped(t *testing.T) {
	src := newSource()
	src.cgroup.Egress.Programs[0].Name = "x\x1b[2Jy\n"
	report, err := Prove(src, testUnit, testAddr)
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(report[:len(report)-1], "\x1b\r") || strings.Count(report, "\n") != 5 {
		t.Errorf("report carries control bytes or extra lines: %q", report)
	}
	if !strings.Contains(report, `name "x\x1b[2Jy\n"`) {
		t.Errorf("name not quoted: %q", report)
	}
}

func TestNetproofProveRefusesSettings(t *testing.T) {
	cases := []struct {
		name   string
		edit   func(map[string]string)
		raw    string // used instead of the rendered settings when set
		reason string
	}{
		{"accounting on", func(p map[string]string) { p["IPAccounting"] = "yes" }, "", "IPAccounting"},
		{"accounting empty", func(p map[string]string) { p["IPAccounting"] = "" }, "", "IPAccounting"},
		{"ingress filter path", func(p map[string]string) { p["IPIngressFilterPath"] = "/sys/fs/bpf/x" }, "", "IPIngressFilterPath"},
		{"egress filter path", func(p map[string]string) { p["IPEgressFilterPath"] = "/sys/fs/bpf/y" }, "", "IPEgressFilterPath"},
		{"a BPF program", func(p map[string]string) { p["BPFProgram"] = "egress:/sys/fs/bpf/z" }, "", "BPFProgram is egress:/sys/fs/bpf/z, not empty"},
		{"two BPF programs", func(p map[string]string) { p["BPFProgram"] = "ingress:/sys/fs/bpf/x egress:/sys/fs/bpf/y" }, "", "BPFProgram"},
		{"deny empty", func(p map[string]string) { p["IPAddressDeny"] = "" }, "", "IPAddressDeny"},
		{"deny IPv4 only", func(p map[string]string) { p["IPAddressDeny"] = "0.0.0.0/0" }, "", "IPAddressDeny"},
		{"deny IPv6 only", func(p map[string]string) { p["IPAddressDeny"] = "::/0" }, "", "IPAddressDeny"},
		{"deny narrower", func(p map[string]string) { p["IPAddressDeny"] = "0.0.0.0/1 ::/0" }, "", "IPAddressDeny"},
		{"deny extra", func(p map[string]string) { p["IPAddressDeny"] = "0.0.0.0/0 ::/0 10.0.0.0/8" }, "", "IPAddressDeny"},
		{"deny repeated", func(p map[string]string) { p["IPAddressDeny"] = "0.0.0.0/0 ::/0 ::/0" }, "", "IPAddressDeny"},
		{"deny any repeated", func(p map[string]string) { p["IPAddressDeny"] = "any 0.0.0.0/0" }, "", "IPAddressDeny"},
		{"deny double space", func(p map[string]string) { p["IPAddressDeny"] = "0.0.0.0/0  ::/0" }, "", "IPAddressDeny"},
		{"deny unknown word", func(p map[string]string) { p["IPAddressDeny"] = "everything" }, "", "IPAddressDeny"},
		{"allow empty", func(p map[string]string) { p["IPAddressAllow"] = "" }, "", "IPAddressAllow"},
		{"allow other address", func(p map[string]string) { p["IPAddressAllow"] = "192.0.2.5/32" }, "", "IPAddressAllow"},
		{"allow a second address", func(p map[string]string) { p["IPAddressAllow"] = "192.0.2.4/32 198.51.100.1/32" }, "", "IPAddressAllow"},
		{"allow repeated", func(p map[string]string) { p["IPAddressAllow"] = "192.0.2.4/32 192.0.2.4/32" }, "", "IPAddressAllow"},
		{"allow a network holding it", func(p map[string]string) { p["IPAddressAllow"] = "192.0.2.0/24" }, "", "IPAddressAllow"},
		{"allow not canonical", func(p map[string]string) { p["IPAddressAllow"] = "192.0.2.4/24" }, "", "IPAddressAllow"},
		{"allow without prefix", func(p map[string]string) { p["IPAddressAllow"] = "192.0.2.4" }, "", "IPAddressAllow"},
		{"allow any", func(p map[string]string) { p["IPAddressAllow"] = "any" }, "", "IPAddressAllow"},
		{"allow trailing space", func(p map[string]string) { p["IPAddressAllow"] = "192.0.2.4/32 " }, "", "IPAddressAllow"},
		{"allow localhost word", func(p map[string]string) { p["IPAddressAllow"] = "localhost" }, "", "IPAddressAllow"},
		{"allow mapped", func(p map[string]string) { p["IPAddressAllow"] = "::ffff:192.0.2.4/128" }, "", "IPAddressAllow"},
		{"control group empty", func(p map[string]string) { p["ControlGroup"] = "" }, "", "ControlGroup"},
		{"control group root", func(p map[string]string) { p["ControlGroup"] = "/" }, "", "ControlGroup"},
		{"control group relative", func(p map[string]string) { p["ControlGroup"] = "system.slice/x.service" }, "", "ControlGroup"},
		{"control group unclean", func(p map[string]string) { p["ControlGroup"] = "/system.slice/../x.service" }, "", "ControlGroup"},
		{"control group escape", func(p map[string]string) { p["ControlGroup"] = "/system.slice/a\\x2db.service" }, "", "ControlGroup"},
		{"main pid 0", func(p map[string]string) { p["MainPID"] = "0" }, "", "MainPID"},
		{"main pid signed", func(p map[string]string) { p["MainPID"] = "+4242" }, "", "MainPID"},
		{"main pid empty", func(p map[string]string) { p["MainPID"] = "" }, "", "MainPID"},
		{"invocation empty", func(p map[string]string) { p["InvocationID"] = "" }, "", "InvocationID"},
		{"invocation upper case", func(p map[string]string) { p["InvocationID"] = strings.ToUpper(testInv) }, "", "InvocationID"},
		{"another unit", func(p map[string]string) { p["Id"] = "other.service" }, "", "names the unit"},
		{"interfaces restricted", func(p map[string]string) { p["RestrictNetworkInterfaces"] = "eth0" }, "", "RestrictNetworkInterfaces"},
		{"interfaces denied", func(p map[string]string) { p["RestrictNetworkInterfaces"] = "~lo" }, "", "RestrictNetworkInterfaces"},
		{"interfaces denied with a space", func(p map[string]string) { p["RestrictNetworkInterfaces"] = "~ lo" }, "", "RestrictNetworkInterfaces"},
		{"interfaces two tildes", func(p map[string]string) { p["RestrictNetworkInterfaces"] = "~~" }, "", "RestrictNetworkInterfaces"},
		{"interfaces a space", func(p map[string]string) { p["RestrictNetworkInterfaces"] = " " }, "", "RestrictNetworkInterfaces"},
		{"no slice", func(p map[string]string) { p["Slice"] = "" }, "", "not a plain slice name"},
		{"slice not a slice", func(p map[string]string) { p["Slice"] = "system.service" }, "", "not a plain slice name"},
		{"slice escaped", func(p map[string]string) { p["Slice"] = "system-a\\x2db.slice" }, "", "not a plain slice name"},
		{"slice as an option", func(p map[string]string) { p["Slice"] = "--x.slice" }, "", "not a plain slice name"},
		{"control group not below the slice", func(p map[string]string) { p["ControlGroup"] = "/user.slice/" + testUnit }, "", "the path of the unit's slices"},
		{"control group of another unit", func(p map[string]string) { p["ControlGroup"] = "/system.slice/other.service" }, "", "the path of the unit's slices"},
		{"missing key", func(p map[string]string) { delete(p, "IPAccounting") }, "", "missing show property"},
		{"missing filter path", func(p map[string]string) { delete(p, "IPEgressFilterPath") }, "", "missing show property"},
		{"unknown key", nil, render(goodShow()) + "IPAddressAllowExtra=x\n", "unexpected show property"},
		{"repeated key", nil, render(goodShow()) + "IPAddressAllow=192.0.2.4/32\n", "duplicate show property"},
		{"repeated empty BPFProgram", nil, render(goodShow()) + "BPFProgram=\nBPFProgram=\n", "duplicate show property"},
		{"BPFProgram after an empty one", nil, render(goodShow()) + "BPFProgram=\nBPFProgram=egress:/sys/fs/bpf/z\n", "duplicate show property"},
		{"repeated interfaces", nil, render(goodShow()) + "RestrictNetworkInterfaces=~\n", "duplicate show property"},
		{"BPFProgram with a comma key", nil, render(goodShow()) + "BPFProgram,IPAccounting=x\n", "unexpected show property"},
		{"key with a comma", nil, render(goodShow()) + "IPAddressDeny,IPAddressAllow=x\n", "unexpected show property"},
		{"blank line", nil, render(goodShow()) + "\n", "malformed show output"},
		{"line without =", nil, render(goodShow()) + "IPAccounting\n", "malformed show output"},
		{"empty output", nil, "\n", "malformed show output"},
		{"two units", nil, render(goodShow()) + "\n" + render(goodShow()), "show output"},
		{"output over the bound", nil, render(goodShow()) + "Id=" + strings.Repeat("x", MaxShow) + "\n", "excessive"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			src := newSource()
			if c.raw != "" {
				src.shows = []string{c.raw}
			} else {
				p := goodShow()
				c.edit(p)
				src.shows = []string{render(p)}
			}
			report, err := Prove(src, testUnit, testAddr)
			if err == nil || report != "" {
				t.Fatalf("proof passed: %q", report)
			}
			if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), c.reason) {
				t.Errorf("error %q, want a refusal naming %q", err, c.reason)
			}
			for _, call := range src.calls {
				if call == "query" {
					t.Error("the kernel was queried after a failed settings check")
				}
			}
		})
	}
}

func TestNetproofProveRefusesAcrossTheQuery(t *testing.T) {
	changed := func(key, value string) []string {
		p := goodShow()
		p[key] = value
		return []string{render(goodShow()), render(p)}
	}
	cases := []struct {
		name   string
		shows  []string
		reason string
	}{
		{"new invocation", changed("InvocationID", "1e1ffb1883f54e7d8ccef49ef5887b40"), "changed during the query"},
		{"new main process", changed("MainPID", "4243"), "changed during the query"},
		{"new cgroup", changed("ControlGroup", "/system.slice/other.service"), "the path of the unit's slices"},
		{"allow widened after", changed("IPAddressAllow", "0.0.0.0/0"), "IPAddressAllow"},
		{"accounting on after", changed("IPAccounting", "yes"), "IPAccounting"},
		{"output broken after", []string{render(goodShow()), "garbage\n"}, "after the query"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			src := newSource()
			src.shows = c.shows
			_, err := Prove(src, testUnit, testAddr)
			if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), c.reason) {
				t.Errorf("error %v, want a refusal naming %q", err, c.reason)
			}
		})
	}
}

func TestNetproofProveRefusesProcAndKernel(t *testing.T) {
	failure := errors.New("planted failure")
	cases := []struct {
		name   string
		setup  func(*fakeSource)
		reason string
		wraps  error
	}{
		{"show fails", func(f *fakeSource) { f.showErr = failure }, "systemctl show", failure},
		{"proc fails", func(f *fakeSource) { f.procErr = failure }, "/proc/4242/cgroup", failure},
		{"proc names another cgroup", func(f *fakeSource) { f.proc = "0::/user.slice/x.scope\n" }, "not in the unit's ControlGroup", nil},
		{"proc cgroup deleted", func(f *fakeSource) { f.proc = "0::" + testCg + " (deleted)\n" }, "no live cgroup2", nil},
		{"proc cgroup v1 only", func(f *fakeSource) { f.proc = "1:name=systemd:" + testCg + "\n" }, "no live cgroup2", nil},
		{"query fails", func(f *fakeSource) { f.queryErr = failure }, "planted failure", failure},
		{"query refuses", func(f *fakeSource) { f.queryErr = refuse("the ingress query: EPERM") }, "EPERM", nil},
		{"no ingress program", func(f *fakeSource) { f.cgroup.Ingress.Programs = nil }, "ingress (a count of 0)", nil},
		{"no egress program", func(f *fakeSource) { f.cgroup.Egress.Programs = nil }, "egress (a count of 0)", nil},
		{"program of another type", func(f *fakeSource) { f.cgroup.Egress.Programs[0].Type = 9 }, "not cgroup_skb", nil},
		{"program id 0", func(f *fakeSource) { f.cgroup.Ingress.Programs[0].ID = 0 }, "id 0", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			src := newSource()
			c.setup(src)
			_, err := Prove(src, testUnit, testAddr)
			if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), c.reason) {
				t.Errorf("error %v, want a refusal naming %q", err, c.reason)
			}
			if c.wraps != nil && !errors.Is(err, c.wraps) {
				t.Errorf("error %v does not wrap the cause", err)
			}
			if err != nil && strings.Count(err.Error(), ErrRefused.Error()) != 1 {
				t.Errorf("error %q names the refusal more than once", err)
			}
		})
	}
}

// TestNetproofProveNestedSlice: a unit in a slice below system.slice passes
// when every slice is clean and the ControlGroup is the path of its slices.
func TestNetproofProveNestedSlice(t *testing.T) {
	src := newSource()
	p := goodShow()
	p["Slice"] = "system-fetch.slice"
	p["ControlGroup"] = "/system.slice/system-fetch.slice/" + testUnit
	src.shows = []string{render(p)}
	src.slices["system-fetch.slice"] = renderSlice(goodSlice("system-fetch.slice", "system.slice"))
	src.proc = "0::" + p["ControlGroup"] + "\n"
	report, err := Prove(src, testUnit, testAddr)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(report, "netproof slices: system-fetch.slice system.slice -.slice;") {
		t.Errorf("report %q", report)
	}
}

// TestNetproofProveRefusesParentSlices: a parent slice, at any level, that
// sets an address list, a filter path or accounting is refused before the
// kernel is queried, and so is a walk that does not end at -.slice or whose
// output is not exactly the slice's properties.
func TestNetproofProveRefusesParentSlices(t *testing.T) {
	type edit func(map[string]string)
	set := func(key, value string) edit { return func(p map[string]string) { p[key] = value } }
	cases := []struct {
		name   string
		slice  string // the slice edited
		edit   edit
		raw    string // used instead of the rendered slice when set
		reason string
	}{
		{"allow on system.slice", "system.slice", set("IPAddressAllow", "192.0.2.4/32"), "", "sets IPAddressAllow"},
		{"allow any on the root", RootSlice, set("IPAddressAllow", "any"), "", "sets IPAddressAllow"},
		{"deny on system.slice", "system.slice", set("IPAddressDeny", "0.0.0.0/0 ::/0"), "", "sets IPAddressDeny"},
		{"deny on the root", RootSlice, set("IPAddressDeny", "10.0.0.0/8"), "", "sets IPAddressDeny"},
		{"ingress filter on system.slice", "system.slice", set("IPIngressFilterPath", "/sys/fs/bpf/x"), "", "sets IPIngressFilterPath"},
		{"egress filter on the root", RootSlice, set("IPEgressFilterPath", "/sys/fs/bpf/y"), "", "sets IPEgressFilterPath"},
		{"a BPF program on system.slice", "system.slice", set("BPFProgram", "ingress:/sys/fs/bpf/x"), "", "sets BPFProgram"},
		{"a BPF program on the root", RootSlice, set("BPFProgram", "egress:/sys/fs/bpf/y"), "", "sets BPFProgram"},
		{"accounting on system.slice", "system.slice", set("IPAccounting", "yes"), "", "IPAccounting yes"},
		{"accounting on the root", RootSlice, set("IPAccounting", "yes"), "", "IPAccounting yes"},
		{"accounting unknown", "system.slice", set("IPAccounting", ""), "", "IPAccounting"},
		{"another slice answers", "system.slice", set("Id", "user.slice"), "", "names user.slice"},
		{"no parent", "system.slice", set("Slice", ""), "", "does not reach -.slice"},
		{"a loop", "system.slice", set("Slice", "system.slice"), "", "or repeats"},
		{"a parent of the root", RootSlice, set("Slice", "system.slice"), "", "names the parent"},
		{"parent name not plain", "system.slice", set("Slice", "a b.slice"), "", "not a plain slice name"},
		{"missing key", "system.slice", func(p map[string]string) { delete(p, "IPAddressDeny") }, "", "missing show property"},
		{"repeated empty BPFProgram", "system.slice", nil, renderSlice(goodSlice("system.slice", RootSlice)) + "BPFProgram=\nBPFProgram=\n", "duplicate show property"},
		{"interfaces line on a slice", "system.slice", nil, renderSlice(goodSlice("system.slice", RootSlice)) + "RestrictNetworkInterfaces=~\n", "unexpected show property"},
		{"unit key", "system.slice", nil, renderSlice(goodSlice("system.slice", RootSlice)) + "MainPID=1\n", "unexpected show property"},
		{"repeated key", RootSlice, nil, renderSlice(goodSlice(RootSlice, "")) + "Slice=\n", "duplicate show property"},
		{"key with a comma", RootSlice, nil, renderSlice(goodSlice(RootSlice, "")) + "Id,Slice=x\n", "unexpected show property"},
		{"blank line", "system.slice", nil, renderSlice(goodSlice("system.slice", RootSlice)) + "\n", "malformed show output"},
		{"two slices", "system.slice", nil, renderSlice(goodSlice("system.slice", RootSlice)) + "\n" + renderSlice(goodSlice("system.slice", RootSlice)), "show output"},
		{"output over the bound", "system.slice", nil, renderSlice(goodSlice("system.slice", RootSlice)) + "Id=" + strings.Repeat("x", MaxShow) + "\n", "excessive"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			src := newSource()
			if c.raw != "" {
				src.slices[c.slice] = c.raw
			} else {
				parent := RootSlice
				if c.slice == RootSlice {
					parent = ""
				}
				p := goodSlice(c.slice, parent)
				c.edit(p)
				src.slices[c.slice] = renderSlice(p)
			}
			report, err := Prove(src, testUnit, testAddr)
			if err == nil || report != "" {
				t.Fatalf("proof passed: %q", report)
			}
			if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), c.reason) {
				t.Errorf("error %q, want a refusal naming %q", err, c.reason)
			}
			for _, call := range src.calls {
				if call == "query" {
					t.Error("the kernel was queried after a failed slice check")
				}
			}
		})
	}
	t.Run("too deep", func(t *testing.T) {
		src := newSource()
		p := goodShow()
		p["Slice"] = "s0.slice"
		src.shows = []string{render(p)}
		for i := 0; i <= maxSlices; i++ {
			name := "s" + strconv.Itoa(i) + ".slice"
			src.slices[name] = renderSlice(goodSlice(name, "s"+strconv.Itoa(i+1)+".slice"))
		}
		if _, err := Prove(src, testUnit, testAddr); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "more than 32 parent slices") {
			t.Errorf("error %v", err)
		}
	})
	t.Run("show of a slice fails", func(t *testing.T) {
		src := newSource()
		failure := errors.New("planted failure")
		src.sliceErr = failure
		if _, err := Prove(src, testUnit, testAddr); !errors.Is(err, ErrRefused) || !errors.Is(err, failure) || !strings.Contains(err.Error(), "the slice system.slice") {
			t.Errorf("error %v", err)
		}
	})
	t.Run("a slice changed during the query", func(t *testing.T) {
		src := newSource()
		src.slicesAfter = goodSlices()
		p := goodSlice("system.slice", RootSlice)
		p["IPAddressAllow"] = "0.0.0.0/0"
		src.slicesAfter["system.slice"] = renderSlice(p)
		if _, err := Prove(src, testUnit, testAddr); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "sets IPAddressAllow") {
			t.Errorf("error %v", err)
		}
	})
}

func TestNetproofProveRefusesArguments(t *testing.T) {
	for _, u := range []string{"", "-x.service", "a b.service", "ah-fetch", "a\\x2db.service", "a/b.service", "a.socket", "a\n.service"} {
		src := newSource()
		if _, err := Prove(src, u, testAddr); !errors.Is(err, ErrRefused) || len(src.calls) != 0 {
			t.Errorf("unit %q: %v after %q", u, err, src.calls)
		}
	}
	for _, a := range []netip.Addr{{}, netip.MustParseAddr("0.0.0.0"), netip.MustParseAddr("::"), netip.MustParseAddr("::ffff:192.0.2.4"), netip.MustParseAddr("fe80::1%eth0")} {
		src := newSource()
		if _, err := Prove(src, testUnit, a); !errors.Is(err, ErrRefused) || len(src.calls) != 0 {
			t.Errorf("address %v: %v after %q", a, err, src.calls)
		}
	}
}

func TestNetproofFieldEscapes(t *testing.T) {
	cases := map[string]string{
		"plain":                   "plain",
		"":                        `""`,
		"a b":                     `"a b"`,
		"\x1b[31m":                `"\x1b[31m"`,
		"\u00e9":                  `"\u00e9"`,
		strings.Repeat("a", 200):  strings.Repeat("a", maxField) + "...",
		strings.Repeat("\n", 200): `"` + strings.Repeat(`\n`, maxField) + `"...`,
	}
	for in, want := range cases {
		if got := field(in); got != want {
			t.Errorf("field(%q) = %q, want %q", in, got, want)
		}
	}
}

// The real output of systemctl --system show --property=ShowProperties of a
// running fetch unit, and of --property=SliceProperties of its slices, in
// the shape systemd 262 prints (read on a real host): no BPFProgram line,
// RestrictNetworkInterfaces=~ for the service, and neither of those for a
// slice.
const (
	realUnitShow = "Id=" + testUnit + "\n" +
		"Slice=system.slice\n" +
		"ControlGroup=" + testCg + "\n" +
		"IPAccounting=no\n" +
		"IPAddressAllow=192.0.2.4/32\n" +
		"IPAddressDeny=0.0.0.0/0 ::/0\n" +
		"IPIngressFilterPath=\n" +
		"IPEgressFilterPath=\n" +
		"RestrictNetworkInterfaces=~\n" +
		"InvocationID=" + testInv + "\n" +
		"MainPID=4242\n"
	realSystemSlice = "Id=system.slice\n" +
		"Slice=-.slice\n" +
		"IPAccounting=no\n" +
		"IPAddressAllow=\n" +
		"IPAddressDeny=\n" +
		"IPIngressFilterPath=\n" +
		"IPEgressFilterPath=\n"
	realRootSlice = "Id=-.slice\n" +
		"Slice=\n" +
		"IPAccounting=no\n" +
		"IPAddressAllow=\n" +
		"IPAddressDeny=\n" +
		"IPIngressFilterPath=\n" +
		"IPEgressFilterPath=\n"
)

// TestNetproofProveRealShape: the output real systemd prints for a fetch
// unit that is what it must be passes the proof, and so do the other forms
// of an unset value: an empty BPFProgram line, an empty or missing
// RestrictNetworkInterfaces line, and an empty BPFProgram line of a slice.
func TestNetproofProveRealShape(t *testing.T) {
	src := newSource()
	src.shows = []string{realUnitShow}
	src.slices = map[string]string{"system.slice": realSystemSlice, RootSlice: realRootSlice}
	if got := render(goodShow()); got != realUnitShow {
		t.Errorf("the unit fixture is not the real shape:\n%s\nwant\n%s", got, realUnitShow)
	}
	if got := renderSlice(goodSlice("system.slice", RootSlice)); got != realSystemSlice {
		t.Errorf("the slice fixture is not the real shape:\n%s\nwant\n%s", got, realSystemSlice)
	}
	if _, err := Prove(src, testUnit, testAddr); err != nil {
		t.Fatalf("the real shape is refused: %v", err)
	}
	for name, edit := range map[string]func(map[string]string){
		"empty BPFProgram line":           func(p map[string]string) { p["BPFProgram"] = "" },
		"empty RestrictNetworkInterfaces": func(p map[string]string) { p["RestrictNetworkInterfaces"] = "" },
		"no RestrictNetworkInterfaces":    func(p map[string]string) { delete(p, "RestrictNetworkInterfaces") },
	} {
		src := newSource()
		p := goodShow()
		edit(p)
		src.shows = []string{render(p)}
		if _, err := Prove(src, testUnit, testAddr); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	src = newSource()
	p := goodSlice(RootSlice, "")
	p["BPFProgram"] = ""
	src.slices[RootSlice] = renderSlice(p)
	if _, err := Prove(src, testUnit, testAddr); err != nil {
		t.Errorf("an empty BPFProgram line of a slice: %v", err)
	}
}
