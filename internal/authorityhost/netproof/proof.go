//go:build linux

// Package netproof proves from the kernel that address filters are attached to
// a unit's control group, and that systemd was asked for exactly the address
// lists the caller names. It has two callers:
//
//   - the authority host's switch (cmd/ah-switch) runs [Prove] on the fetch
//     unit before the fetch client starts: everything is denied but the one
//     address the fetch may reach. The fetch client starts only after a proof.
//   - the root launcher of managed leads (internal/launcher) runs [ProveLists]
//     on a lead's workload unit after its start: the lists are those of the
//     launcher's network policy, today provider-only/1, which denies
//     everything but loopback; the host's own addresses are added only where
//     the policy leaves an address range open. The daemon gets no OK for the
//     workload without a proof.
//
// Both run the same reads in the same order and differ in the check of the two
// address lists alone. Each rests on the settings check for what the attached
// programs filter (below), and the launcher's also on systemd compiling both
// lists into the one program of each direction. Neither sees an address the
// host gets later.
//
// What the proof shows. Prove reads the unit's settings with systemctl show
// and requires: IPAccounting=no, so no accounting program is attached; empty
// IPIngressFilterPath and IPEgressFilterPath, and an empty BPFProgram, so
// systemd attaches no program of the owner's own (BPFProgram= attaches
// pinned programs of any cgroup type, cgroup_skb ingress and egress
// included); IPAddressDeny equal to any (systemctl prints it as the
// set 0.0.0.0/0 ::/0); IPAddressAllow equal, as a whole set, to the one given
// address with its full prefix; an unset RestrictNetworkInterfaces, so systemd
// attaches no interface filter (a cgroup_skb program too, which would count as
// an address filter); a running main process whose cgroup, read from
// /proc/MAINPID/cgroup, is the unit's ControlGroup. It walks the unit's
// parent slices, from its Slice up to -.slice, with systemctl show of each,
// and requires that none of them sets IPAddressAllow, IPAddressDeny,
// IPIngressFilterPath, IPEgressFilterPath or BPFProgram, or has IPAccounting
// other than no, and that the slices are, from the top down, the folders of the unit's
// ControlGroup. It then asks the kernel,
// with BPF_PROG_QUERY on that cgroup2 directory, which programs are attached
// there for BPF_CGROUP_INET_INGRESS and BPF_CGROUP_INET_EGRESS, and requires at
// least one in each direction, each of type BPF_PROG_TYPE_CGROUP_SKB. It reads
// the settings again after the query and requires the same invocation, main
// process and cgroup, so the query was of the unit that was checked.
// ProveLists requires the same, but that IPAddressDeny and IPAddressAllow are
// each equal, as a whole set, to the list it was given.
//
// What the proof cannot show. The kernel says that cgroup_skb programs are
// attached to the unit's cgroup in both directions, with their ids, tags and
// names. It does not say who attached them or what they filter: that they are
// systemd's firewall programs and that they let through only the given
// address, or refuse the given lists, rests on the settings check (with
// accounting, custom filters and BPFProgram off and no interface restriction,
// systemd attaches nothing else of that type to the unit's cgroup), not on the
// kernel. The query is of programs
// attached to that cgroup itself (flags 0), not of programs inherited from
// parent cgroups. The allow list of a parent slice is added by systemd to the
// unit's program, and
// systemctl show of the unit does not print it: that is why no parent slice
// may set one, nor any other address setting. A process with CAP_BPF or
// CAP_SYS_ADMIN, that is root, can attach, detach or replace programs at any
// time; the proof is a fact about the instant of the query. The real kernel
// call is proved only by the owner's qualification run; the tests of this
// package feed fakes.
package netproof

import (
	"errors"
	"fmt"
	"net/netip"
	"path"
	"regexp"
	"strconv"
	"strings"

	"ataniq/internal/peercred"
	"ataniq/internal/systemd"
)

// ErrRefused is wrapped by every error of the proof: the proof did not pass,
// and the fetch client must not start (or the workload is not taken as
// started).
var ErrRefused = errors.New("netproof refused")

// ShowProperties is the list of properties the proof asks systemctl show for,
// as one --property= argument. The output must hold exactly these, once each,
// but for those of showOptional, which it may leave out.
const ShowProperties = "Id,InvocationID,MainPID,ControlGroup,Slice,IPAccounting,IPIngressFilterPath,IPEgressFilterPath,BPFProgram,IPAddressDeny,IPAddressAllow,RestrictNetworkInterfaces"

// SliceProperties is the list of properties the proof asks systemctl show
// for of each parent slice, as one --property= argument. The output must
// hold exactly these, once each, but for those of sliceOptional, which it
// may leave out.
const SliceProperties = "Id,Slice,IPAccounting,IPIngressFilterPath,IPEgressFilterPath,BPFProgram,IPAddressDeny,IPAddressAllow"

// The properties systemctl show may leave out, as systemd 262 prints them
// (read on a real host): it prints no BPFProgram line when the list is
// empty, of a unit or a slice, and a service whose RestrictNetworkInterfaces
// is unset prints it as "~" (a line that a later version might also leave
// out). A line left out is read as empty; one that is there is checked like
// any other, and still at most once.
var (
	showOptional  = []string{"BPFProgram", "RestrictNetworkInterfaces"}
	sliceOptional = []string{"BPFProgram"}
)

// RootSlice is the slice at the top of every unit's slices.
const RootSlice = "-.slice"

// maxSlices bounds the parent slices the proof walks.
const maxSlices = 32

// MaxShow bounds the systemctl show output the proof parses.
const MaxShow = 16 << 10

// The program type the proof requires (BPF_PROG_TYPE_CGROUP_SKB, the type of
// systemd's address firewall) and the flags the query reports, as in the
// kernel's uapi header include/uapi/linux/bpf.h (enum bpf_prog_type, and
// BPF_F_ALLOW_OVERRIDE and BPF_F_ALLOW_MULTI). The query file pins them
// against golang.org/x/sys/unix.
const (
	progTypeCgroupSKB = 8
	flagAllowOverride = 1
	flagAllowMulti    = 2
)

// Program is one program the kernel reports attached to the cgroup.
type Program struct {
	ID   uint32
	Type uint32
	Tag  [8]byte
	Name string
}

// Attached is what the kernel reports for one attach type: the attach flags
// of the cgroup for that type and the programs attached to it directly.
type Attached struct {
	Flags    uint32
	Programs []Program
}

// Cgroup is the kernel's answer for the unit's cgroup, in both directions.
type Cgroup struct {
	Ingress Attached
	Egress  Attached
}

// Source is what the proof reads of the host. Each method is one read; tests
// feed fakes, and System is the running host.
type Source interface {
	// Show returns the output of systemctl show --property=ShowProperties
	// for the unit.
	Show(unit string) (string, error)
	// ShowSlice returns the output of systemctl show
	// --property=SliceProperties for the slice.
	ShowSlice(slice string) (string, error)
	// ProcCgroup returns the text of /proc/PID/cgroup.
	ProcCgroup(pid int) (string, error)
	// Query asks the kernel which programs are attached to the cgroup2
	// directory of the control group (a ControlGroup as systemd prints it,
	// under the cgroup2 mount), for ingress and egress.
	Query(controlGroup string) (Cgroup, error)
}

// unitName is the shape of a unit name the proof accepts: a service whose
// name needs no escape and cannot be read as an option.
var unitName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9:_.@-]{0,240}\.service$`)

// sliceName is the shape of a slice name the proof accepts: the root slice,
// or a slice whose name needs no escape and cannot be read as an option.
var sliceName = regexp.MustCompile(`^(-|[A-Za-z0-9_][A-Za-z0-9:_.-]{0,240})\.slice$`)

// invocationID is the shape of an invocation id as systemctl show prints it.
var invocationID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// unit is the part of the settings the proof compares across the query.
type unit struct {
	invocation string
	pid        int
	cgroup     string
	slice      string // the unit's Slice
	// slices are the unit's parent slices, from its own up to RootSlice,
	// joined by spaces.
	slices string
}

// Prove runs the proof for the unit with the one allowed address and returns
// a short report, every field of it escaped. On any failure it returns an
// error that wraps ErrRefused, and no report.
func Prove(src Source, unitID string, allow netip.Addr) (string, error) {
	if !unitName.MatchString(unitID) {
		return "", refuse("the unit name %s is not a plain service name", field(unitID))
	}
	if !allow.IsValid() || allow.Zone() != "" || allow.Is4In6() || allow.IsUnspecified() {
		return "", refuse("the allowed address %s is not one plain IPv4 or IPv6 address", field(allow.String()))
	}
	want := netip.PrefixFrom(allow, allow.BitLen())
	before, got, err := prove(src, unitID, onlyAddress(want))
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "netproof ok: unit %s invocation %s cgroup %s allow %s\n", field(unitID), before.invocation, field(before.cgroup), want)
	var slices []string
	for _, sl := range strings.Fields(before.slices) {
		slices = append(slices, field(sl))
	}
	fmt.Fprintf(&b, "netproof slices: %s; none sets an address list, a filter path, a BPF program or accounting\n", strings.Join(slices, " "))
	writeDirection(&b, "ingress", got.Ingress)
	writeDirection(&b, "egress", got.Egress)
	b.WriteString("netproof not shown: that these programs are systemd's and pass only that address; that rests on the settings check\n")
	return b.String(), nil
}

// listCheck checks the two address lists of the unit's settings. It is the one
// step in which the callers of prove differ.
type listCheck func(show map[string]string) error

// prove is the body of Prove and ProveLists: it reads the settings, the main
// process's cgroup, the kernel's programs and the settings again, and returns
// the unit and the programs of a full proof. The unit's name has been checked.
func prove(src Source, unitID string, lists listCheck) (unit, Cgroup, error) {
	before, err := settings(src, unitID, lists, "before the query")
	if err != nil {
		return unit{}, Cgroup{}, err
	}
	text, err := src.ProcCgroup(before.pid)
	if err != nil {
		return unit{}, Cgroup{}, fmt.Errorf("%w: reading /proc/%d/cgroup: %w", ErrRefused, before.pid, err)
	}
	cg, err := peercred.ParseCgroup(text)
	if err != nil {
		return unit{}, Cgroup{}, refuse("/proc/%d/cgroup names no live cgroup2 path", before.pid)
	}
	if cg != before.cgroup {
		return unit{}, Cgroup{}, refuse("the main process %d is in %s, not in the unit's ControlGroup %s", before.pid, field(cg), field(before.cgroup))
	}
	got, err := src.Query(before.cgroup)
	if err != nil {
		if errors.Is(err, ErrRefused) {
			return unit{}, Cgroup{}, err
		}
		return unit{}, Cgroup{}, fmt.Errorf("%w: %w", ErrRefused, err)
	}
	if err := checkDirection("ingress", got.Ingress); err != nil {
		return unit{}, Cgroup{}, err
	}
	if err := checkDirection("egress", got.Egress); err != nil {
		return unit{}, Cgroup{}, err
	}
	after, err := settings(src, unitID, lists, "after the query")
	if err != nil {
		return unit{}, Cgroup{}, err
	}
	if after != before {
		return unit{}, Cgroup{}, refuse("the unit changed during the query (invocation %s, main process %d, cgroup %s, slices %s before; %s, %d, %s, %s after)",
			field(before.invocation), before.pid, field(before.cgroup), field(before.slices), field(after.invocation), after.pid, field(after.cgroup), field(after.slices))
	}
	return before, got, nil
}

// settings reads and checks the unit's settings once, and those of its
// parent slices.
func settings(src Source, unitID string, lists listCheck, when string) (unit, error) {
	out, err := src.Show(unitID)
	if err != nil {
		return unit{}, fmt.Errorf("%w: systemctl show %s: %w", ErrRefused, when, err)
	}
	u, err := checkShow(out, unitID, lists, when)
	if err != nil {
		return unit{}, err
	}
	chain, err := parentSlices(src, u.slice, when)
	if err != nil {
		return unit{}, err
	}
	// The slices, from the top down without the root, are the folders of
	// the unit's ControlGroup: the slices checked are the cgroups above the
	// one queried.
	var cg strings.Builder
	for i := len(chain) - 2; i >= 0; i-- {
		cg.WriteString("/" + chain[i])
	}
	cg.WriteString("/" + unitID)
	if cg.String() != u.cgroup {
		return unit{}, refuse("the ControlGroup %s is not %s, the path of the unit's slices", field(u.cgroup), field(cg.String()))
	}
	u.slices = strings.Join(chain, " ")
	return u, nil
}

// parentSlices walks the slices from slice up to RootSlice, reading each with
// ShowSlice, and returns them in that order. Each must name itself, parse as
// a whole, and set no address list, no filter path, no BPF program and no
// accounting: systemd adds a parent's allow and deny lists to the unit's own
// program and attaches the parent's own programs to the parent's cgroup,
// none of which the unit's settings or the query of its cgroup shows.
func parentSlices(src Source, slice, when string) ([]string, error) {
	var chain []string
	seen := map[string]bool{}
	for {
		if len(chain) == maxSlices {
			return nil, refuse("the unit has more than %d parent slices", maxSlices)
		}
		if !sliceName.MatchString(slice) || seen[slice] {
			return nil, refuse("the slice %s is not a plain slice name, or repeats", field(slice))
		}
		seen[slice] = true
		chain = append(chain, slice)
		out, err := src.ShowSlice(slice)
		if err != nil {
			return nil, fmt.Errorf("%w: systemctl show of the slice %s %s: %w", ErrRefused, field(slice), when, err)
		}
		parent, err := checkSlice(out, slice, when)
		if err != nil {
			return nil, err
		}
		if slice == RootSlice {
			if parent != "" {
				return nil, refuse("the slice %s names the parent %s", RootSlice, field(parent))
			}
			return chain, nil
		}
		if parent == "" {
			return nil, refuse("the slice %s names no parent slice: it does not reach %s", field(slice), RootSlice)
		}
		slice = parent
	}
}

// checkSlice parses the systemctl show output of one slice as a whole,
// checks it, and returns the slice's parent ("" for none).
func checkSlice(out, slice, when string) (string, error) {
	p, err := parseShow(out, SliceProperties, sliceOptional)
	if err != nil {
		return "", refuse("systemctl show of the slice %s %s: %v", field(slice), when, err)
	}
	if p["Id"] != slice {
		return "", refuse("systemctl show of the slice %s %s names %s", field(slice), when, field(p["Id"]))
	}
	if v := p["IPAccounting"]; v != "no" {
		return "", refuse("the parent slice %s has IPAccounting %s, not no", field(slice), field(v))
	}
	for _, key := range []string{"IPAddressAllow", "IPAddressDeny", "IPIngressFilterPath", "IPEgressFilterPath", "BPFProgram"} {
		if v := p[key]; v != "" {
			return "", refuse("the parent slice %s sets %s to %s: a parent slice may set no address setting and no BPF program", field(slice), key, field(v))
		}
	}
	return p["Slice"], nil
}

// onlyAddress is the check of Prove: everything is denied and exactly the one
// address is allowed.
func onlyAddress(want netip.Prefix) listCheck {
	return func(p map[string]string) error {
		deny, ok := prefixSet(p["IPAddressDeny"], true)
		if !ok || len(deny) != 2 || !deny[netip.MustParsePrefix("0.0.0.0/0")] || !deny[netip.MustParsePrefix("::/0")] {
			return refuse("IPAddressDeny is %s, not any (0.0.0.0/0 ::/0)", field(p["IPAddressDeny"]))
		}
		allowed, ok := prefixSet(p["IPAddressAllow"], false)
		if !ok || len(allowed) != 1 || !allowed[want] {
			return refuse("IPAddressAllow is %s, not exactly %s", field(p["IPAddressAllow"]), want)
		}
		return nil
	}
}

// checkShow parses the systemctl show output as a whole and checks it, the
// two address lists with lists.
func checkShow(out, unitID string, lists listCheck, when string) (unit, error) {
	p, err := parseShow(out, ShowProperties, showOptional)
	if err != nil {
		return unit{}, refuse("systemctl show %s: %v", when, err)
	}
	if p["Id"] != unitID {
		return unit{}, refuse("systemctl show %s names the unit %s, not %s", when, field(p["Id"]), field(unitID))
	}
	// Unset is a line left out, an empty value or "~" (an empty deny
	// list), as systemctl prints an unset one; anything else names
	// interfaces.
	if v := p["RestrictNetworkInterfaces"]; v != "" && v != "~" {
		return unit{}, refuse("RestrictNetworkInterfaces is %s, not unset: its interface filter would count as an address filter", field(v))
	}
	if v := p["IPAccounting"]; v != "no" {
		return unit{}, refuse("IPAccounting is %s, not no: accounting programs would count as filters", field(v))
	}
	for _, key := range []string{"IPIngressFilterPath", "IPEgressFilterPath", "BPFProgram"} {
		if v := p[key]; v != "" {
			return unit{}, refuse("%s is %s, not empty: a program of its own would count as a filter", key, field(v))
		}
	}
	if err := lists(p); err != nil {
		return unit{}, err
	}
	inv := p["InvocationID"]
	if !invocationID.MatchString(inv) {
		return unit{}, refuse("the InvocationID %s is not an invocation id", field(inv))
	}
	pid, err := strconv.Atoi(p["MainPID"])
	if err != nil || pid <= 0 || strconv.Itoa(pid) != p["MainPID"] {
		return unit{}, refuse("the MainPID %s is not a running main process", field(p["MainPID"]))
	}
	cg := p["ControlGroup"]
	if !cleanCgroup(cg) {
		return unit{}, refuse("the ControlGroup %s is not a plain cgroup path", field(cg))
	}
	return unit{invocation: inv, pid: pid, cgroup: cg, slice: p["Slice"]}, nil
}

// parseShow parses the systemctl show output out as a whole: one key=value
// line for each property of list, once, and nothing else, but that a
// property of optional may be left out, which reads as empty (see
// showOptional). Every other refusal is ParseProperties's: a repeated key,
// a key not asked for, a line without =, a blank line, output over MaxShow.
func parseShow(out, list string, optional []string) (map[string]string, error) {
	left := map[string]bool{}
	for _, key := range optional {
		left[key] = !strings.HasPrefix(out, key+"=") && !strings.Contains(out, "\n"+key+"=")
	}
	var keys []string
	for _, key := range strings.Split(list, ",") {
		if !left[key] {
			keys = append(keys, key)
		}
	}
	p, err := systemd.ParseProperties(out, strings.Join(keys, ","), MaxShow)
	if err != nil {
		return nil, err
	}
	// ParseProperties matches a key against the list as text, so a key that
	// holds a comma could pass beside the real ones; the count closes that.
	if len(p) != len(keys) {
		return nil, errors.New("unexpected show property")
	}
	return p, nil
}

// prefixSet parses a list of address prefixes as systemctl show prints it:
// single spaces between canonical prefixes, none repeated. With any, the word
// any stands for 0.0.0.0/0 and ::/0. An empty value is the empty set.
func prefixSet(v string, any bool) (map[netip.Prefix]bool, bool) {
	set := map[netip.Prefix]bool{}
	if v == "" {
		return set, true
	}
	for _, f := range strings.Split(v, " ") {
		var add []netip.Prefix
		if any && f == "any" {
			add = []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0"), netip.MustParsePrefix("::/0")}
		} else {
			p, err := netip.ParsePrefix(f)
			if err != nil || p != p.Masked() || p.String() != f || p.Addr().Zone() != "" || p.Addr().Is4In6() {
				return nil, false
			}
			add = []netip.Prefix{p}
		}
		for _, p := range add {
			if set[p] {
				return nil, false
			}
			set[p] = true
		}
	}
	return set, true
}

// cleanCgroup reports whether cg is a cgroup path the proof may open under
// the cgroup2 mount: absolute, clean, below the root, and printable.
func cleanCgroup(cg string) bool {
	if cg == "" || cg == "/" || cg[0] != '/' || path.Clean(cg) != cg || len(cg) > 4096 {
		return false
	}
	for i := 0; i < len(cg); i++ {
		if c := cg[i]; c <= ' ' || c >= 0x7f || c == '\\' {
			return false
		}
	}
	return true
}

// checkDirection requires at least one program in a direction, each of type
// cgroup_skb with a non-zero id, no id twice. The query layer runs it on the
// kernel's answer, and Prove again on what its Source returned.
func checkDirection(dir string, a Attached) error {
	if len(a.Programs) == 0 {
		return refuse("no program is attached for %s (a count of 0): the address filter is not in place", dir)
	}
	seen := map[uint32]bool{}
	for _, p := range a.Programs {
		if p.ID == 0 || seen[p.ID] {
			return refuse("the %s programs repeat an id or hold id 0", dir)
		}
		seen[p.ID] = true
		if p.Type != progTypeCgroupSKB {
			return refuse("the %s program %d is of type %d, not cgroup_skb (%d)", dir, p.ID, p.Type, progTypeCgroupSKB)
		}
	}
	return nil
}

// writeDirection writes one line per program of a direction.
func writeDirection(b *strings.Builder, dir string, a Attached) {
	flags := "none"
	switch a.Flags {
	case flagAllowOverride:
		flags = "override"
	case flagAllowMulti:
		flags = "multi"
	default:
		if a.Flags != 0 {
			flags = "0x" + strconv.FormatUint(uint64(a.Flags), 16)
		}
	}
	for _, p := range a.Programs {
		fmt.Fprintf(b, "netproof %s: flags %s id %d tag %x name %s\n", dir, flags, p.ID, p.Tag, field(p.Name))
	}
}

// refuse returns an error that wraps ErrRefused.
func refuse(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrRefused, fmt.Sprintf(format, args...))
}

// maxField bounds one value the proof shows.
const maxField = 160

// field returns s fit for one field of a line: bounded to maxField bytes
// ("..." follows when cut) and, when it is empty or holds anything but
// printable ASCII other than a space, a quote or a backslash, quoted with Go's
// escapes, so a value can neither forge a line nor carry a control sequence.
func field(s string) string {
	cut := len(s) > maxField
	if cut {
		s = s[:maxField]
	}
	quote := s == ""
	for i := 0; i < len(s) && !quote; i++ {
		if c := s[i]; c <= ' ' || c >= 0x7f || c == '"' || c == '\\' {
			quote = true
		}
	}
	if quote {
		s = strconv.QuoteToASCII(s)
	}
	if cut {
		s += "..."
	}
	return s
}
