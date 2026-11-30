//go:build linux

package netproof

import (
	"errors"
	"net/netip"
	"strings"
	"testing"
)

const (
	testUnit = "ah-fetch-0016-db5a2aa.service"
	testInv  = "0e1ffb1883f54e7d8ccef49ef5887b40"
	testCg   = "/system.slice/ah-fetch-0016-db5a2aa.service"
)

var testAddr = netip.MustParseAddr("192.0.2.4")

// goodShow is the systemctl show output of a unit that passes, in the order
// systemctl prints it.
func goodShow() map[string]string {
	return map[string]string{
		"Id":                  testUnit,
		"InvocationID":        testInv,
		"MainPID":             "4242",
		"ControlGroup":        testCg,
		"IPAccounting":        "no",
		"IPIngressFilterPath": "",
		"IPEgressFilterPath":  "",
		"IPAddressDeny":       "0.0.0.0/0 ::/0",
		"IPAddressAllow":      "192.0.2.4/32",
	}
}

var showOrder = strings.Split(ShowProperties, ",")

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
	shows    []string // one per call of Show; the last repeats
	showErr  error
	proc     string
	procErr  error
	cgroup   Cgroup
	queryErr error
	calls    []string
	queried  string
}

func newSource() *fakeSource {
	return &fakeSource{
		shows:  []string{render(goodShow())},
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
	want := []string{"show " + testUnit, "proc", "query", "show " + testUnit}
	if strings.Join(src.calls, ",") != strings.Join(want, ",") {
		t.Errorf("reads %q, want %q", src.calls, want)
	}
	if src.queried != testCg {
		t.Errorf("queried %q", src.queried)
	}
	wantReport := "netproof ok: unit " + testUnit + " invocation " + testInv + " cgroup " + testCg + " allow 192.0.2.4/32\n" +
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
	if strings.ContainsAny(report[:len(report)-1], "\x1b\r") || strings.Count(report, "\n") != 4 {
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
		{"missing key", func(p map[string]string) { delete(p, "IPAccounting") }, "", "missing show property"},
		{"unknown key", nil, render(goodShow()) + "IPAddressAllowExtra=x\n", "unexpected show property"},
		{"repeated key", nil, render(goodShow()) + "IPAddressAllow=192.0.2.4/32\n", "duplicate show property"},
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
		{"new cgroup", changed("ControlGroup", "/system.slice/other.service"), "changed during the query"},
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
