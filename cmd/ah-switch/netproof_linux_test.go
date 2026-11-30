//go:build linux && (amd64 || arm64)

package main

import (
	"errors"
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
// unless edited, and a record of every read.
type fakeHost struct {
	unit  map[string]string
	slice map[string]map[string]string
	reads []string
}

func newFakeHost() *fakeHost {
	return &fakeHost{
		unit: map[string]string{
			"Id": npUnit, "InvocationID": "0e1ffb1883f54e7d8ccef49ef5887b40", "MainPID": "4242",
			"ControlGroup": npCg, "Slice": "system.slice", "IPAccounting": "no",
			"IPIngressFilterPath": "", "IPEgressFilterPath": "",
			"IPAddressDeny": "0.0.0.0/0 ::/0", "IPAddressAllow": "192.0.2.4/32",
			"RestrictNetworkInterfaces": "",
		},
		slice: map[string]map[string]string{
			"system.slice":     {"Id": "system.slice", "Slice": netproof.RootSlice},
			netproof.RootSlice: {"Id": netproof.RootSlice, "Slice": ""},
		},
	}
}

func renderProps(list string, p map[string]string) string {
	var b strings.Builder
	for _, k := range strings.Split(list, ",") {
		b.WriteString(k + "=" + p[k] + "\n")
	}
	return b.String()
}

func (h *fakeHost) Show(unit string) (string, error) {
	h.reads = append(h.reads, "show "+unit)
	return renderProps(netproof.ShowProperties, h.unit), nil
}

func (h *fakeHost) ShowSlice(slice string) (string, error) {
	h.reads = append(h.reads, "slice "+slice)
	p, ok := h.slice[slice]
	if !ok {
		return "", errors.New("no such slice")
	}
	full := map[string]string{"IPAccounting": "no"}
	for k, v := range p {
		full[k] = v
	}
	return renderProps(netproof.SliceProperties, full), nil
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
