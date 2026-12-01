//go:build linux && (amd64 || arm64)

package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"ataniq/internal/authorityhost/netproof"
	"ataniq/internal/authorityhost/switcher"
)

const (
	npUnit = "ah-fetch-0016-db5a2aa.service"
	npCg   = "/system.slice/" + npUnit
)

// fakeHost is a running host for netproof: a unit that passes the proof,
// unless edited, and a record of every read. Its output has the shape
// systemd 262 prints (read on a real host): no BPFProgram line, as the list
// is empty, RestrictNetworkInterfaces=~ for the service, and neither for a
// slice; a property is printed only when its map holds it.
type fakeHost struct {
	unit  map[string]string
	slice map[string]map[string]string
	reads []string
}

func newFakeHost() *fakeHost {
	return &fakeHost{
		unit: map[string]string{
			"Id": npUnit, "Slice": "system.slice", "ControlGroup": npCg, "IPAccounting": "no",
			"IPAddressAllow": "192.0.2.4/32", "IPAddressDeny": "0.0.0.0/0 ::/0",
			"IPIngressFilterPath": "", "IPEgressFilterPath": "",
			"RestrictNetworkInterfaces": "~",
			"InvocationID":              "0e1ffb1883f54e7d8ccef49ef5887b40", "MainPID": "4242",
		},
		slice: map[string]map[string]string{
			"system.slice":     {"Id": "system.slice", "Slice": netproof.RootSlice},
			netproof.RootSlice: {"Id": netproof.RootSlice, "Slice": ""},
		},
	}
}

// The order in which systemctl prints the properties of a unit and of a
// slice; BPFProgram, which a test may set, has no line in the real output.
const (
	npUnitOrder  = "Id,Slice,ControlGroup,IPAccounting,IPAddressAllow,IPAddressDeny,IPIngressFilterPath,IPEgressFilterPath,BPFProgram,RestrictNetworkInterfaces,InvocationID,MainPID"
	npSliceOrder = "Id,Slice,IPAccounting,IPAddressAllow,IPAddressDeny,IPIngressFilterPath,IPEgressFilterPath,BPFProgram"
)

// renderProps prints each property of order that p holds, in that order.
func renderProps(order string, p map[string]string) string {
	var b strings.Builder
	for _, k := range strings.Split(order, ",") {
		if v, ok := p[k]; ok {
			b.WriteString(k + "=" + v + "\n")
		}
	}
	return b.String()
}

func (h *fakeHost) Show(unit string) (string, error) {
	h.reads = append(h.reads, "show "+unit)
	return renderProps(npUnitOrder, h.unit), nil
}

func (h *fakeHost) ShowSlice(slice string) (string, error) {
	h.reads = append(h.reads, "slice "+slice)
	p, ok := h.slice[slice]
	if !ok {
		return "", errors.New("no such slice")
	}
	full := map[string]string{"IPAccounting": "no", "IPAddressAllow": "", "IPAddressDeny": "", "IPIngressFilterPath": "", "IPEgressFilterPath": ""}
	for k, v := range p {
		full[k] = v
	}
	return renderProps(npSliceOrder, full), nil
}

func (h *fakeHost) ProcCgroup(pid int) (string, error) {
	h.reads = append(h.reads, "proc")
	return "0::" + npCg + "\n", nil
}

func (h *fakeHost) Query(cg string) (netproof.Cgroup, error) {
	h.reads = append(h.reads, "query")
	prog := func(id uint32, name string) netproof.Attached {
		return netproof.Attached{Flags: 2, Programs: []netproof.Program{{ID: id, Type: 8, Name: name}}}
	}
	return netproof.Cgroup{Ingress: prog(41, "sd_fw_ingress"), Egress: prog(42, "sd_fw_egress")}, nil
}

// useFakeHost makes netproof read h, as root.
func useFakeHost(t *testing.T, h *fakeHost, euid int) {
	t.Helper()
	savedSource, savedEuid := netproofSource, geteuid
	netproofSource, geteuid = h, func() int { return euid }
	t.Cleanup(func() { netproofSource, geteuid = savedSource, savedEuid })
}

// TestNetproofUsage: what netproof refuses before it reads anything: not
// root, --root, a missing or second unit, a missing or bad --allow, any
// other flag; and --allow given to another verb. Each is a usage error that
// reads nothing of the host.
func TestNetproofUsage(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct {
		euid   int
		args   []string
		reason string
	}{
		{1000, []string{"netproof", npUnit, "--allow", "192.0.2.4"}, "only as root"},
		{0, []string{"--root", "/", "netproof", npUnit, "--allow", "192.0.2.4"}, "takes no --root"},
		{0, []string{"--root", root, "netproof", npUnit, "--allow", "192.0.2.4"}, "takes no --root"},
		{0, []string{"netproof", "--allow", "192.0.2.4"}, "takes one unit"},
		{0, []string{"netproof", npUnit, "other.service", "--allow", "192.0.2.4"}, "takes one unit"},
		{0, []string{"netproof", npUnit}, "needs --allow ADDR"},
		{0, []string{"netproof", npUnit, "--allow", ""}, "needs --allow ADDR"},
		{0, []string{"netproof", npUnit, "--allow", "192.0.2.4/32"}, "is not an IP address"},
		{0, []string{"netproof", npUnit, "--allow", "ai-host"}, "is not an IP address"},
		{0, []string{"netproof", npUnit, "--allow", "192.0.2.4\x1b[2J"}, "is not an IP address"},
		{0, []string{"netproof", npUnit, "--allow", "192.0.2.4", "--dry"}, "takes only UNIT and --allow ADDR"},
		{0, []string{"netproof", npUnit, "--allow", "192.0.2.4", "--from", "/x"}, "takes only UNIT and --allow ADDR"},
		{0, []string{"netproof", npUnit, "--allow", "192.0.2.4", "--counter-jump", "9"}, "takes only UNIT and --allow ADDR"},
		{0, []string{"netproof", npUnit, "--allow", "192.0.2.4", "--second-builder-digest", anyDigest}, "only for stage"},
		{0, []string{"--root", root, "status", "--allow", "192.0.2.4"}, "only for netproof"},
		{0, []string{"--root", root, "--allow-exec", "--allow", "192.0.2.4", "0001-aaaaaaa"}, "only for netproof"},
		{0, []string{"--root", root, "stage", "0001-aaaaaaa", "--from", "/x", "--allow", "192.0.2.4"}, "only for netproof"},
	} {
		h := newFakeHost()
		useFakeHost(t, h, tc.euid)
		code, out, errOut := call(tc.args...)
		if code != switcher.ExitUsage || !strings.Contains(errOut, "ah-switch: ") || !strings.Contains(errOut, tc.reason) {
			t.Errorf("%q: exit %d, stderr %q, want a usage error naming %q", tc.args, code, errOut, tc.reason)
		}
		if strings.ContainsAny(out+errOut, "\x1b") {
			t.Errorf("%q: a control byte was passed on: %q", tc.args, errOut)
		}
		if len(h.reads) != 0 {
			t.Errorf("%q: the host was read: %q", tc.args, h.reads)
		}
	}
	if code, out, _ := call("--help"); code != switcher.ExitOK || !strings.Contains(out, "ah-switch netproof UNIT --allow ADDR") || !strings.Contains(out, "-allow") {
		t.Errorf("--help: exit %d, %q", code, out)
	}
}

// TestNetproofVerb: as root, netproof prints the proof's report and exits 0
// on a full proof; any refusal (here a parent slice with an allow list or a
// BPF program, the unit's RestrictNetworkInterfaces or BPFProgram, or a bad
// unit name) exits 1 with the refusal escaped and no report.
func TestNetproofVerb(t *testing.T) {
	// The fake host prints what systemd 262 prints of a good unit and its
	// slices: no BPFProgram line, and RestrictNetworkInterfaces=~.
	shape := newFakeHost()
	unitOut, _ := shape.Show(npUnit)
	sliceOut, _ := shape.ShowSlice("system.slice")
	if strings.Contains(unitOut+sliceOut, "BPFProgram") || !strings.Contains(unitOut, "\nRestrictNetworkInterfaces=~\n") || strings.Contains(sliceOut, "RestrictNetworkInterfaces") {
		t.Fatalf("the fake host is not the real shape:\n%s\n%s", unitOut, sliceOut)
	}
	h := newFakeHost()
	useFakeHost(t, h, 0)
	code, out, errOut := call("netproof", npUnit, "--allow", "192.0.2.4")
	if code != switcher.ExitOK || errOut != "" {
		t.Fatalf("exit %d\n%s%s", code, out, errOut)
	}
	for _, want := range []string{
		"netproof ok: unit " + npUnit + " invocation 0e1ffb1883f54e7d8ccef49ef5887b40 cgroup " + npCg + " allow 192.0.2.4/32\n",
		"netproof slices: system.slice -.slice; none sets",
		"netproof ingress: flags multi id 41",
		"netproof egress: flags multi id 42",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the report lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(strings.Join(h.reads, ","), "query") {
		t.Errorf("the kernel was not queried: %q", h.reads)
	}

	for _, tc := range []struct {
		name, unit, reason string
		edit               func(*fakeHost)
	}{
		{"parent slice allow list", npUnit, "sets IPAddressAllow", func(h *fakeHost) { h.slice["system.slice"]["IPAddressAllow"] = "0.0.0.0/0" }},
		{"root slice accounting", npUnit, "IPAccounting yes", func(h *fakeHost) { h.slice[netproof.RootSlice]["IPAccounting"] = "yes" }},
		{"interfaces restricted", npUnit, "RestrictNetworkInterfaces", func(h *fakeHost) { h.unit["RestrictNetworkInterfaces"] = "eth0" }},
		{"interfaces denied", npUnit, "RestrictNetworkInterfaces is ~eth0, not unset", func(h *fakeHost) { h.unit["RestrictNetworkInterfaces"] = "~eth0" }},
		{"a BPF program of the unit", npUnit, "BPFProgram is egress:/sys/fs/bpf/z, not empty", func(h *fakeHost) { h.unit["BPFProgram"] = "egress:/sys/fs/bpf/z" }},
		{"a BPF program of a parent slice", npUnit, "sets BPFProgram", func(h *fakeHost) { h.slice["system.slice"]["BPFProgram"] = "ingress:/sys/fs/bpf/x" }},
		{"planted name", npUnit, "names the unit", func(h *fakeHost) { h.unit["Id"] = "x\x1b[2J.service" }},
		{"bad unit name", "ah-fetch", "plain service name", func(*fakeHost) {}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newFakeHost()
			tc.edit(h)
			useFakeHost(t, h, 0)
			code, out, errOut := call("netproof", tc.unit, "--allow", "192.0.2.4")
			if code != switcher.ExitFailed || !strings.Contains(out, "netproof: REFUSED: ") || !strings.Contains(out, tc.reason) {
				t.Errorf("exit %d\n%s%s", code, out, errOut)
			}
			if strings.Contains(out, "netproof ok") || strings.ContainsAny(out, "\x1b") {
				t.Errorf("a refusal printed a report or a control byte:\n%q", out)
			}
			for _, r := range h.reads {
				if r == "query" {
					t.Errorf("the kernel was queried after a refusal of the settings")
				}
			}
		})
	}
}

// TestNetproofRefusalLine pins the first line of a refusal: "netproof:
// REFUSED: " once, followed directly by the reason, without the "netproof
// refused: " that the proof's ErrRefused puts before every reason. The
// cases are the negative controls of qualification/pull-deploy/qualify.sh
// step 2, whose judges match the start of this line; a real host printed
// the prefix twice and failed them.
func TestNetproofRefusalLine(t *testing.T) {
	for _, tc := range []struct {
		name, first string
		edit        func(*fakeHost)
	}{
		{"no IPAddress lines", `netproof: REFUSED: IPAddressDeny is "", not any (0.0.0.0/0 ::/0)`,
			func(h *fakeHost) { h.unit["IPAddressDeny"], h.unit["IPAddressAllow"] = "", "" }},
		{"IPAccounting only", "netproof: REFUSED: IPAccounting is yes, not no: accounting programs would count as filters",
			func(h *fakeHost) { h.unit["IPAccounting"] = "yes" }},
		{"a parent slice with an allow list", "netproof: REFUSED: the parent slice system.slice sets IPAddressAllow to 192.0.2.20/32: a parent slice may set no address setting and no BPF program",
			func(h *fakeHost) { h.slice["system.slice"]["IPAddressAllow"] = "192.0.2.20/32" }},
		{"RestrictNetworkInterfaces", "netproof: REFUSED: RestrictNetworkInterfaces is lo, not unset: its interface filter would count as an address filter",
			func(h *fakeHost) { h.unit["RestrictNetworkInterfaces"] = "lo" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newFakeHost()
			tc.edit(h)
			useFakeHost(t, h, 0)
			code, out, errOut := call("netproof", npUnit, "--allow", "192.0.2.4")
			first, _, _ := strings.Cut(out, "\n")
			if code != switcher.ExitFailed || errOut != "" || first != tc.first {
				t.Errorf("exit %d, stderr %q, first line\n%q, want\n%q", code, errOut, first, tc.first)
			}
			if strings.Count(out, "REFUSED") != 1 || strings.Contains(out, netproof.ErrRefused.Error()) {
				t.Errorf("the refusal is named more than once:\n%s", out)
			}
		})
	}
}

// TestRefusalReason: the reason of a refusal loses the proof's own prefix,
// and is still a refusal for errors.Is; an error that is not a refusal, or
// a refusal with nothing after the prefix, keeps its whole text.
func TestRefusalReason(t *testing.T) {
	refusal := fmt.Errorf("%w: IPAccounting is yes, not no", netproof.ErrRefused)
	if !errors.Is(refusal, netproof.ErrRefused) || refusalReason(refusal) != "IPAccounting is yes, not no" {
		t.Errorf("refusal: %q", refusalReason(refusal))
	}
	wrapped := fmt.Errorf("%w: the ingress query: EPERM: %w", netproof.ErrRefused, errors.New("operation not permitted"))
	if got := refusalReason(wrapped); got != "the ingress query: EPERM: operation not permitted" {
		t.Errorf("wrapped refusal: %q", got)
	}
	for _, err := range []error{
		errors.New("netproof refused: not a refusal by its type"),
		errors.New("some other failure"),
		fmt.Errorf("%w", netproof.ErrRefused),
	} {
		if got := refusalReason(err); got != err.Error() {
			t.Errorf("%q: %q, want the whole text", err, got)
		}
	}
}
