package profile

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/netip"
	"sort"
)

// Version is the profile version. It is part of the digest: change it when
// the profile's data changes in a way the digest must show.
//
//	1  first version
//	2  the digest carries the values of the variables the profile defines,
//	   the digest of the managed-settings file, the pasta arguments and the
//	   optional flag of a row, and lists the extra placeholders sorted
//	3  the three read-only .git rows take their sources from the Ataniq-owned
//	   git metadata folder (source role git-meta, not tree-git): no source of
//	   the table lies in a folder the lead can write
//	4  the layout of the lead-hosting design, revision 4: every table has the
//	   rows /ataniq/requests, /ataniq/mailbox, /ataniq/mail and /coord and
//	   the row of the Qargi records, and the git identity is bound as its
//	   folder, at /ataniq/git
//	5  the digest names the network policy, its address lists, its fixed
//	   resolver line and its sentinels
const Version = 5

const (
	digestMagic   = "ataniq-lead-sandbox-profile"
	projectToken  = "<project>"
	ownerUIDToken = "<owner-uid>"
	ownerGIDToken = "<owner-gid>"
	seccompAbsent = "none"
)

// definition is what defines the profile independent of the host and of the
// lead: no state root, role, project or host path, no owner ids and no
// environment value that comes from a host or a lead.
type definition struct {
	Version        int
	Runtime        Runtime
	RuntimeVersion string
	Identity       IdentityMode
	Flags          []string
	Binds          []Bind
	// EnvNames is every name the profile defines, sorted. EnvValues holds
	// the names and values of the variables whose value the profile defines
	// (the lead identity by its naming rule), sorted by name. Host terminal
	// values and the user name in owner mode are left out.
	EnvNames  []string
	EnvValues []EnvVar
	Seccomp   string
	// ManagedSettings is the SHA-256 of the managed-settings file the
	// caller gave. Network is the argument vector for pasta.
	ManagedSettings string
	Network         []string
	// The rest of the network policy: its resolved name (never empty), its
	// address lists, its fixed resolv.conf content, and its sentinels with
	// their port. What a policy does not have is an empty list, the empty
	// string or 0. The card text of the policy and its revision are not here:
	// the digest of the managed inputs file covers them. The proxy variables
	// of a policy with an egress proxy are profile names (EnvNames) with
	// profile values (EnvValues), so the port inside is covered.
	Policy          string
	DenyIPv4        []string
	DenyIPv6        []string
	Allow           []string
	ResolvConf      string
	DeniedSentinels []string
	IPv6Sentinel    string
	AllowedSentinel string
	SentinelPort    int
	// Passwd and Group are the content of the sandbox's own passwd and group
	// file, empty for an identity mode that shows the host's. They are encoded
	// for IdentityUser only, so the encoding of the other modes is what it was
	// before that mode existed; Identity, encoded earlier, tells them apart.
	Passwd string
	Group  string
	// MachineIDRule names the rule that makes the lead's machine id, encoded
	// for IdentityUser only, like the two files. The id itself is not here: it
	// differs by host and by workspace, and the digest is the same for both.
	MachineIDRule string
	// Workspace is the kind of the work tree, empty for a clone. It is encoded
	// for WorkspacePlain only, so the encoding for a clone is what it was before
	// the kind existed.
	Workspace WorkspaceKind
	// NoDevice says that the sandbox has no network device, and SocketDir and
	// SocketName are the place of the egress proxy's socket inside. They are
	// encoded last, and only for a policy that has one of them, so the encoding
	// under every other policy is what it was before.
	NoDevice   bool
	SocketDir  string
	SocketName string
}

// addrText is the address as text, and "" for the zero Addr, which prints as
// words.
func addrText(a netip.Addr) string {
	if !a.IsValid() {
		return ""
	}
	return a.String()
}

func textsOf[T fmt.Stringer](list []T) []string {
	out := make([]string, len(list))
	for i, v := range list {
		out[i] = v.String()
	}
	return out
}

// definition builds the host-independent definition of the profile. The
// inputs must have passed Validate.
func (in Inputs) definition() definition {
	// The placeholders are sorted by target, so the digest does not depend on
	// the order the caller lists them in (they cannot overlap).
	in.ExtraPlaceholders = append([]Placeholder(nil), in.ExtraPlaceholders...)
	sort.Slice(in.ExtraPlaceholders, func(i, j int) bool { return in.ExtraPlaceholders[i].Rel < in.ExtraPlaceholders[j].Rel })
	t := in.table(TreeInside(projectToken), MirrorInside(projectToken))
	// A host path is replaced by its source role.
	for i := range t {
		t[i].Source = ""
	}
	seccomp := seccompAbsent
	if in.SeccompEnabled() {
		seccomp = in.SeccompSHA256
	}
	// The error is Validate's to report: it has passed.
	network, _ := in.NetworkPolicy()
	passwd, group, _ := in.Identity.UserFiles()
	idRule := ""
	if in.Identity.UserPlaces() {
		idRule = MachineIDRule
	}
	workspace := WorkspaceKind("")
	if in.PlainWorkspace() {
		workspace = in.Workspace
	}
	return definition{
		Version:         Version,
		Runtime:         in.Runtime,
		RuntimeVersion:  in.RuntimeVersion,
		Identity:        in.Identity,
		Flags:           in.flags(ownerUIDToken, ownerGIDToken),
		Binds:           t,
		EnvNames:        in.EnvNames(),
		EnvValues:       in.profileEnvValues(),
		Seccomp:         seccomp,
		ManagedSettings: in.ManagedSettingsSHA256,
		Network:         network.PastaArgs(),
		Policy:          string(network.Name()),
		DenyIPv4:        textsOf(network.DenyIPv4()),
		DenyIPv6:        textsOf(network.DenyIPv6()),
		Allow:           textsOf(network.Allow()),
		ResolvConf:      network.ResolvConf(),
		DeniedSentinels: textsOf(network.DeniedSentinels()),
		IPv6Sentinel:    addrText(network.DeniedIPv6Sentinel()),
		AllowedSentinel: addrText(network.AllowedSentinel()),
		SentinelPort:    int(network.SentinelPort()),
		Passwd:          passwd,
		Group:           group,
		MachineIDRule:   idRule,
		Workspace:       workspace,
		NoDevice:        network.NoDevice(),
		SocketDir:       network.ProxySocketDir(),
		SocketName:      network.ProxySocketName(),
	}
}

// encode is the canonical encoding: a magic string, then every field in a
// fixed order, each string as a length (uvarint) and its bytes, each list as a
// count and its items, each flag as one byte.
func (d definition) encode() []byte {
	var b []byte
	str := func(s string) {
		b = binary.AppendUvarint(b, uint64(len(s)))
		b = append(b, s...)
	}
	num := func(n int) { b = binary.AppendUvarint(b, uint64(n)) }
	strs := func(list []string) {
		num(len(list))
		for _, s := range list {
			str(s)
		}
	}
	flag := func(v bool) {
		if v {
			b = append(b, 1)
		} else {
			b = append(b, 0)
		}
	}
	str(digestMagic)
	num(d.Version)
	str(string(d.Runtime))
	str(d.RuntimeVersion)
	str(string(d.Identity))
	num(len(d.Flags))
	for _, f := range d.Flags {
		str(f)
	}
	num(len(d.Binds))
	for _, bind := range d.Binds {
		str(string(bind.Kind))
		str(bind.Inside)
		str(bind.SourceRole)
		str(bind.Target)
		flag(bind.IsDir)
		flag(bind.LeadWritable)
		str(bind.Within)
		flag(bind.Optional)
	}
	num(len(d.EnvNames))
	for _, n := range d.EnvNames {
		str(n)
	}
	num(len(d.EnvValues))
	for _, e := range d.EnvValues {
		str(e.Name)
		str(e.Value)
	}
	str(d.Seccomp)
	str(d.ManagedSettings)
	strs(d.Network)
	str(d.Policy)
	strs(d.DenyIPv4)
	strs(d.DenyIPv6)
	strs(d.Allow)
	str(d.ResolvConf)
	strs(d.DeniedSentinels)
	str(d.IPv6Sentinel)
	str(d.AllowedSentinel)
	num(d.SentinelPort)
	if d.Identity == IdentityUser {
		str(d.Passwd)
		str(d.Group)
		str(d.MachineIDRule)
	}
	if d.Workspace != "" {
		str(string(d.Workspace))
	}
	if d.NoDevice || d.SocketDir != "" {
		flag(d.NoDevice)
		str(d.SocketDir)
		str(d.SocketName)
	}
	return b
}

// digest is the SHA-256 of the encoding, in lower-case hex.
func (d definition) digest() string {
	sum := sha256.Sum256(d.encode())
	return hex.EncodeToString(sum[:])
}

// Digest validates the inputs and returns the SHA-256 (lower-case hex) of a
// canonical, versioned encoding of what defines the profile: the profile
// version, the runtime, the pinned version, the identity mode, the flag set,
// the bind table with source roles in place of host paths, every environment
// name, the value of every variable whose value the profile defines (the
// fixed values, PATH, SHELL, the config variable, the git and Go variables,
// every extra variable), the seccomp file digest (or "none"), the digest of
// the managed-settings file, and the network policy: its pasta arguments, its
// name, its address lists, its fixed resolver line and its sentinels with
// their port, and for a policy without a network device that fact and the place
// of the egress proxy's socket inside. In the user mode the content of the
// sandbox's own passwd and group file is in it too, and the name of the rule that makes the lead's
// machine id (MachineIDRule). The id itself is not in it, because it differs by
// host and by workspace: the digest says that the file is shown and how its
// content is made, and the assertions inside hold the content to the value the
// starter worked out. An empty policy name counts as open. The card text of
// the policy is not in it; the digest of the managed inputs file covers that. The state
// root, the role, the project and every host path are not in it, nor are the
// values the host terminal or the lead gives (TERM, COLORTERM, LANG, TZ,
// and USER and LOGNAME in owner mode, which are in it by name
// only) or the owner's ids, so the same profile on two hosts, for two roles
// or for two projects gives the same digest, and a changed flag, bind, name,
// profile-defined value or seccomp digest changes it. QARGI_LEAD is encoded
// by its naming rule and a declared QARGI_ACTOR by its input label. A plain
// folder as the workspace is in it by its kind, not by its place.
func (in Inputs) Digest() (string, error) {
	if err := in.Validate(); err != nil {
		return "", err
	}
	return in.definition().digest(), nil
}
