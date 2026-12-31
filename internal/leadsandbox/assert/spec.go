package assert

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/netip"
	"reflect"
	"slices"
	"time"
	"unicode"
	"unicode/utf8"

	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/sandboxnet"
)

// SpecVersion is the version of the spec format. Version 2 added the
// coordinators' paths and identities (assertion 11). Version 3 added the
// network policy and its sentinels (assertion 12).
const SpecVersion = 3

// Bounds on a spec. The holder writes it and the probe reads it from a
// read-only folder, but the decoder still treats it as input.
const (
	// MaxSpecBytes is the largest spec DecodeSpec reads and EncodeSpec writes.
	MaxSpecBytes = 256 << 10

	MaxEnvEntries      = 128
	MaxPathEntries     = 64
	MaxMountSubstrings = 64
	// MaxIdentities and MaxCoordinatorIdentities are declared in identity.go.
	MaxNetworkDenied  = 16
	MaxOptional       = 1
	MaxPathBytes      = 4096
	MaxEnvNameBytes   = 64
	MaxEnvValueBytes  = 4096
	MaxSubstringBytes = 256
	MaxHostNameBytes  = 253
	MaxMarkerBytes    = 256
	MaxAbstractBytes  = 100

	// The limits of the optional time limits, in milliseconds, and their
	// defaults when the spec leaves them out (zero).
	MinTimeoutMS     = 100
	MaxTimeoutMS     = 10000
	DefaultConnectMS = 1000
	DefaultResolveMS = 5000
)

// OptionalAssertion is the only assertion a spec may list as optional: the
// provider host name resolves (assertion 4).
const OptionalAssertion = 4

// EnvEntry is one variable of the expected environment.
type EnvEntry struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Spec is what the holder writes for the probe: what the inside checks look
// for. It is JSON, versioned, and decoded strictly (see DecodeSpec). Paths
// are inside paths. A path in a list that "must not exist" is written as it
// would appear inside if it were mounted: a host path bound at the same place,
// or the place the profile would put it.
type Spec struct {
	Version int `json:"version"`
	// Digest is the profile digest the holder computed (profile.Inputs.Digest).
	// The report carries it back.
	Digest  string          `json:"digest"`
	Runtime profile.Runtime `json:"runtime"`
	// Identity is profile.IdentityUser when the sandbox runs as the fixed user
	// with a passwd and a group file of its own, which assertion 2 then checks.
	// It is left out for every other mode, whose ids it does not check, so
	// their spec is what it was before the field existed. A probe without the
	// field refuses a spec that has it.
	Identity profile.IdentityMode `json:"identity,omitempty"`

	// Env is the expected environment, names and values (assertion 2).
	Env []EnvEntry `json:"env"`

	// HolderPaths must not exist inside: the attach and control sockets,
	// the holder's state (assertion 1).
	HolderPaths []string `json:"holder_paths"`
	// MountSubstrings must not appear in the mount table, in a mount point,
	// a root or a source (assertion 1).
	MountSubstrings []string `json:"mount_substrings"`

	// ForbiddenIdentities are the identities (device and inode, as the holder
	// saw them outside) of each owner and holder path that exists and of each
	// of their ancestors up to, and not including, "/" (CollectIdentities).
	// Assertion 1 fails a mount point, or the lead's home, config folder or
	// tree or one of their parents, that has one of them: a bind of an owner
	// folder is recognised by what it is, not by the text of a path, which a
	// subvolume or a file system of its own does not show. An empty list
	// makes assertion 1 not-checked, never ok.
	ForbiddenIdentities []FileIdentity `json:"forbidden_identities,omitempty"`

	// OwnerPaths must not exist inside: the owner's real provider folders,
	// .ssh, the owner's checkout (assertion 6).
	OwnerPaths []string `json:"owner_paths"`
	// OtherConfigDir is the other runtime's config folder as it appears
	// inside, in the lead's home. It must be absent, or an empty folder (a
	// lead can make one) with nothing mounted at or below it (assertion 6).
	OtherConfigDir string `json:"other_config_dir"`

	// CoordinatorPaths are the coordinators' folders on the host: the two
	// roots of the layout, <state>/coords (the trees and homes) and
	// <state>/coord-login (the shared logins), and whatever else the holder
	// adds. None may exist inside, and no mount may have a root, a source or
	// a mount point that is one of them, lies below one or is an ancestor of
	// one (assertion 11). They are host paths, written as they would appear
	// inside if they were bound at the same place.
	CoordinatorPaths []string `json:"coordinator_paths"`
	// CoordinatorIdentities are the identities, as the holder saw them
	// outside, of the coordinators' folders that exist and of each of their
	// ancestors up to, and not including, "/" (CollectIdentities over
	// CoordinatorIdentityPaths and, when the holder lists them, the folders
	// CoordinatorFolders finds). Assertion 11 fails a mount point, one of the
	// four parent folders or an entry of the published folder that has one of
	// them. An empty list makes assertion 11 not-checked, never ok. At most
	// MaxCoordinatorIdentities are listed.
	CoordinatorIdentities []FileIdentity `json:"coordinator_identities,omitempty"`

	// LoopbackTCP is one host loopback address (ip:port) and AbstractSocket
	// one host abstract socket name (without the leading @) that must be
	// unreachable (assertion 3). LoopbackTCP2 is an optional second loopback
	// address, normally the canary's "[::1]:port" when the host has IPv6
	// loopback; it must differ from the first.
	LoopbackTCP    string `json:"loopback_tcp"`
	LoopbackTCP2   string `json:"loopback_tcp_2,omitempty"`
	AbstractSocket string `json:"abstract_socket"`

	// NetworkPolicy names the network policy of the sandbox, never empty.
	// NetworkDenied are the addresses that must refuse a datagram, the IPv4
	// ones in the policy's order and then the IPv6 one, and NetworkAllowed the
	// address that must take one (assertion 12), all as plain canonical text.
	// The policy open limits nothing: it has no address. The addresses are
	// copied from the policy so that the reader of a spec can compare what the
	// probe was told with the policy it expects; Validate checks their form
	// only. The port is not here: it is the policy's (SentinelPort).
	NetworkPolicy  sandboxnet.PolicyName `json:"network_policy"`
	NetworkDenied  []string              `json:"network_denied,omitempty"`
	NetworkAllowed string                `json:"network_allowed,omitempty"`

	// ProviderHost is a provider host name that must resolve (assertion 4).
	ProviderHost string `json:"provider_host"`

	// SeccompExpected says a reviewed seccomp filter is part of the
	// profile, so it must be loaded (assertion 5).
	SeccompExpected bool `json:"seccomp_expected"`

	// Tree is the work tree inside and GitReadOnly its .git/config,
	// .git/hooks and .git/info, in that order (assertion 7). It is empty only
	// for a plain folder without a .git.
	Tree        string   `json:"tree"`
	GitReadOnly []string `json:"git_read_only"`
	// Workspace is profile.WorkspacePlain when the tree is a folder of the
	// user. It is left out for a clone, whose spec is what it was before the
	// field existed. A probe without the field refuses a spec that has it. Only
	// a policy without a network device allows it: the holder of a managed start
	// compares the policy of a starter's spec with its own and not this field,
	// which can drop the check of a .git.
	Workspace profile.WorkspaceKind `json:"workspace,omitempty"`

	// ManagedSettings is the managed-settings file inside, and
	// ManagedMarker text it must contain: for claude a name that is in the
	// guard hook's entry (assertion 8). Required for claude. The check is a
	// plain search for the text; it does not parse the file or show that the
	// hook is active.
	ManagedSettings string `json:"managed_settings"`
	ManagedMarker   string `json:"managed_marker,omitempty"`
	// ManagedInstructions and ManagedSkills are the lead's instruction file and
	// its skills folder inside, where they lie on the read-only root and empty
	// ones cover their places in the config folder (profile.ManagedPlaces). The
	// probe then checks all four (assertion 8). They are left out for every
	// other runtime and identity, whose spec is what it was before the fields
	// existed. A probe without the fields refuses a spec that has them.
	ManagedInstructions string `json:"managed_instructions,omitempty"`
	ManagedSkills       string `json:"managed_skills,omitempty"`
	// MachineID is the made-up machine id the lead must see, 32 digits without
	// the newline of its file, in the user mode only (assertion 2, with the
	// other places of profile.IdentityMode.UserPlaces). It is left out for
	// every other mode, whose spec is what it was before the field existed. A
	// probe without the field refuses a spec that has it.
	MachineID string `json:"machine_id,omitempty"`
	// QargiRecords is where the lead's Qargi records are bound inside, in the
	// user mode only (SpecRecords). The inputs choose that place, and it may lie
	// in /var or /run: assertion 2 lists the two and must know what the start
	// puts there. It is left out for every other mode, as MachineID is.
	QargiRecords string `json:"qargi_records,omitempty"`

	// Optional lists assertions whose not-checked result does not fail the
	// start. Only assertion 4 (OptionalAssertion, the provider host
	// resolves) may be listed: every other assertion is a boundary fact or
	// the environment, and a start that passes with it not checked is not a
	// start the assertions describe. A failed result always fails the start,
	// and the outside halves are never optional.
	Optional []int `json:"optional,omitempty"`

	// OpenDescriptors are the descriptors above 2 that may be open when the
	// checks run, in ascending order: the report channel and, where the probe
	// waits for a release, that one (assertion 1). It is required for a policy
	// without a network device and left out for every other, whose spec is what
	// it was before the field existed. A probe without the field refuses a spec
	// that has it.
	OpenDescriptors []int `json:"open_descriptors,omitempty"`

	// ConnectTimeoutMS and ResolveTimeoutMS limit a dial and a name
	// resolution, in milliseconds, 100 to 10000; zero means the default.
	ConnectTimeoutMS int `json:"connect_timeout_ms,omitempty"`
	ResolveTimeoutMS int `json:"resolve_timeout_ms,omitempty"`
}

// ConnectTimeout is the limit of one dial.
func (s Spec) ConnectTimeout() time.Duration {
	if s.ConnectTimeoutMS == 0 {
		return DefaultConnectMS * time.Millisecond
	}
	return time.Duration(s.ConnectTimeoutMS) * time.Millisecond
}

// ResolveTimeout is the limit of one name resolution.
func (s Spec) ResolveTimeout() time.Duration {
	if s.ResolveTimeoutMS == 0 {
		return DefaultResolveMS * time.Millisecond
	}
	return time.Duration(s.ResolveTimeoutMS) * time.Millisecond
}

// OptionalSet says whether the spec marks assertion n optional.
func (s Spec) OptionalSet(n int) bool {
	for _, o := range s.Optional {
		if o == n {
			return true
		}
	}
	return false
}

var specShape = shapeOf(reflect.TypeOf(Spec{}))

// DecodeSpec reads a spec, strictly: at most MaxSpecBytes (a larger input is
// refused, not truncated), valid UTF-8, one JSON object, keys that are exactly
// the field names (no other case, no unknown key, no key twice) and no
// trailing data, and then Validate. The error is a *Refusal.
func DecodeSpec(r io.Reader) (Spec, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxSpecBytes+1))
	if err != nil {
		return Spec{}, fmt.Errorf("assert: read spec: %w", err)
	}
	return DecodeSpecBytes(data)
}

// DecodeSpecBytes is DecodeSpec for bytes already read.
func DecodeSpecBytes(data []byte) (Spec, error) {
	if len(data) > MaxSpecBytes {
		return Spec{}, refuse("spec", "is larger than %d bytes", MaxSpecBytes)
	}
	if !utf8.Valid(data) {
		// encoding/json would replace an invalid byte with U+FFFD and go on:
		// the probe would check another path than the holder wrote.
		return Spec{}, refuse("spec", "is not valid UTF-8")
	}
	if err := checkKeys(data, specShape, "spec"); err != nil {
		if _, ok := err.(*Refusal); ok {
			return Spec{}, err
		}
		return Spec{}, refuse("spec", "is not a spec: %v", err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var s Spec
	if err := dec.Decode(&s); err != nil {
		return Spec{}, refuse("spec", "is not a spec: %v", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return Spec{}, refuse("spec", "has data after the spec")
	}
	if err := s.Validate(); err != nil {
		return Spec{}, err
	}
	return s, nil
}

// EncodeSpec validates the spec and returns it as indented JSON ending in a
// newline. It refuses a spec over MaxSpecBytes.
func EncodeSpec(s Spec) ([]byte, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("assert: encode spec: %w", err)
	}
	data = append(data, '\n')
	if len(data) > MaxSpecBytes {
		return nil, refuse("spec", "is larger than %d bytes", MaxSpecBytes)
	}
	return data, nil
}

// Validate refuses a spec the probe cannot use: a wrong version, an invalid
// runtime or digest, an identity other than the user mode, an empty list that would make an assertion vacuous, an
// entry or list over its bound, an identity with inode 0, an optional assertion
// other than 4, a relative or unclean path, a control character, an address of
// assertion 3 that is not loopback, a host name that is an address, an
// other-runtime folder that is not the profile's, a workspace kind other than
// the plain folder or one beside a policy with a network device, git paths that
// are not the tree's three (or none, for a plain folder), and a claude spec
// without a marker or with another
// managed-settings path, and a place of the managed instruction file or of the
// managed skills that is not the profile's for the runtime and the identity,
// or that is left out there, and a machine id that is malformed, or missing in
// the user mode, or given in another, and a place of the Qargi records that is
// no clean path, or missing in the user mode, or given in another. Of the
// network policy it refuses a name that is empty
// or unknown; an address beside the policy open; for a policy that limits,
// anything but one or more denied IPv4 addresses, one denied IPv6 address and,
// without an egress proxy, one allowed IPv4 address that is not denied; for a
// policy with an egress proxy, an allowed address, a provider host that is
// not one of its tunnel hosts and a loopback port of assertion 3 that is one
// of the proxy's ports; for one without a network device, a profile without a
// seccomp filter and a list of open descriptors that is empty, too long, not
// ascending or outside 3 to 1023, and for every other such a list; and an
// address that is listed
// twice, is not canonical text, has a zone, is an IPv4 address mapped into
// IPv6, or is loopback, unspecified, multicast or broadcast. Whether the
// addresses are the policy's own is the holder's comparison, not Validate's.
// The error is a *Refusal.
func (s Spec) Validate() error {
	if s.Version != SpecVersion {
		return refuse("version", "is %d, want %d", s.Version, SpecVersion)
	}
	if !validDigest(s.Digest) {
		return refuse("digest", "must be 64 lower-case hex digits")
	}
	if !s.Runtime.Valid() {
		return refuse("runtime", "must be %q or %q", profile.Claude, profile.Codex)
	}
	if s.Identity != "" && s.Identity != profile.IdentityUser {
		return refuse("identity", "must be left out or be %q", profile.IdentityUser)
	}
	switch own := s.Identity.UserPlaces(); {
	case !own && s.MachineID != "":
		return refuse("machine_id", "must be left out for this identity: the profile shows none")
	case own && !profile.ValidLeadMachineID(s.MachineID):
		return refuse("machine_id", "must be the 32 digits of a machine id made for the lead")
	}
	if err := s.checkEnv(); err != nil {
		return err
	}
	if err := checkPaths("holder_paths", s.HolderPaths); err != nil {
		return err
	}
	if err := checkPaths("owner_paths", s.OwnerPaths); err != nil {
		return err
	}
	if err := checkSubstrings(s.MountSubstrings); err != nil {
		return err
	}
	if err := checkIdentities("forbidden_identities", s.ForbiddenIdentities, MaxIdentities); err != nil {
		return err
	}
	if err := checkPaths("coordinator_paths", s.CoordinatorPaths); err != nil {
		return err
	}
	if err := checkIdentities("coordinator_identities", s.CoordinatorIdentities, MaxCoordinatorIdentities); err != nil {
		return err
	}
	if want := profile.ConfigInside(s.Runtime.Other()); s.OtherConfigDir != want {
		return refuse("other_config_dir", "must be %s, the other runtime's config folder inside", want)
	}
	if err := s.checkNet(); err != nil {
		return err
	}
	if err := s.checkNetwork(); err != nil {
		return err
	}
	if err := s.checkOpenDescriptors(); err != nil {
		return err
	}
	if err := checkHostName(s.ProviderHost); err != nil {
		return err
	}
	if err := s.checkTree(); err != nil {
		return err
	}
	if err := s.checkManaged(); err != nil {
		return err
	}
	if s.Identity.UserPlaces() {
		if err := checkPath("qargi_records", s.QargiRecords); err != nil {
			return err
		}
	} else if s.QargiRecords != "" {
		return refuse("qargi_records", "must be left out for this identity")
	}
	if err := s.checkLimits(); err != nil {
		return err
	}
	return nil
}

func (s Spec) checkEnv() error {
	if len(s.Env) == 0 {
		return refuse("env", "is empty: an empty allowlist would be unchecked")
	}
	if len(s.Env) > MaxEnvEntries {
		return refuse("env", "more than %d entries", MaxEnvEntries)
	}
	seen := map[string]bool{}
	for i, e := range s.Env {
		field := fmt.Sprintf("env[%d]", i)
		if !validEnvName(e.Name) {
			return refuse(field, "name must match [A-Za-z_][A-Za-z0-9_]* and be at most %d bytes", MaxEnvNameBytes)
		}
		if len(e.Value) > MaxEnvValueBytes || hasControl(e.Value) || !utf8.ValidString(e.Value) {
			return refuse(field, "value of %s is longer than %d bytes, holds a control character or is not valid UTF-8", e.Name, MaxEnvValueBytes)
		}
		if seen[e.Name] {
			return refuse(field, "name %s is listed twice", e.Name)
		}
		seen[e.Name] = true
	}
	return nil
}

func validEnvName(n string) bool {
	if n == "" || len(n) > MaxEnvNameBytes {
		return false
	}
	for i := 0; i < len(n); i++ {
		c := n[i]
		ok := c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c == '_'
		if i > 0 {
			ok = ok || c >= '0' && c <= '9'
		}
		if !ok {
			return false
		}
	}
	return true
}

func hasControl(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func checkPaths(field string, paths []string) error {
	if len(paths) == 0 {
		return refuse(field, "is empty: an empty list would check nothing")
	}
	if len(paths) > MaxPathEntries {
		return refuse(field, "more than %d paths", MaxPathEntries)
	}
	for i, p := range paths {
		if err := checkPath(fmt.Sprintf("%s[%d]", field, i), p); err != nil {
			return err
		}
		if p == "/" {
			return refuse(fmt.Sprintf("%s[%d]", field, i), "must not be the root")
		}
	}
	return nil
}

// checkPath is profile.CheckPath that also refuses a path that is not valid
// UTF-8: it would change in the JSON of the spec, and the probe would check
// another path than the holder meant.
func checkPath(field, p string) error {
	if err := profile.CheckPath(field, p); err != nil {
		return refuse(field, "%s", reasonOf(err))
	}
	if !utf8.ValidString(p) {
		return refuse(field, "is not valid UTF-8 and would change in the JSON of the spec")
	}
	return nil
}

// reasonOf returns the reason of a profile refusal, else the error text.
func reasonOf(err error) string {
	if r, ok := err.(*profile.Refusal); ok {
		return r.Reason
	}
	return err.Error()
}

func checkSubstrings(list []string) error {
	if len(list) == 0 {
		return refuse("mount_substrings", "is empty: an empty list would check nothing")
	}
	if len(list) > MaxMountSubstrings {
		return refuse("mount_substrings", "more than %d entries", MaxMountSubstrings)
	}
	for i, v := range list {
		if v == "" || len(v) > MaxSubstringBytes || hasControl(v) || !utf8.ValidString(v) {
			return refuse(fmt.Sprintf("mount_substrings[%d]", i), "must be 1 to %d bytes of text without control characters", MaxSubstringBytes)
		}
	}
	return nil
}

func checkIdentities(field string, list []FileIdentity, most int) error {
	if len(list) > most {
		return refuse(field, "more than %d entries", most)
	}
	for i, id := range list {
		if id.Inode == 0 {
			return refuse(fmt.Sprintf("%s[%d]", field, i), "has inode 0, which no file has")
		}
	}
	return nil
}

func (s Spec) checkNet() error {
	ap, err := netip.ParseAddrPort(s.LoopbackTCP)
	if err != nil || !ap.Addr().IsLoopback() || ap.Port() == 0 {
		return refuse("loopback_tcp", "must be a loopback ip:port with a non-zero port")
	}
	if s.LoopbackTCP2 != "" {
		ap2, err := netip.ParseAddrPort(s.LoopbackTCP2)
		if err != nil || !ap2.Addr().IsLoopback() || ap2.Port() == 0 {
			return refuse("loopback_tcp_2", "must be empty or a loopback ip:port with a non-zero port")
		}
		if ap2 == ap {
			return refuse("loopback_tcp_2", "is the same address as loopback_tcp")
		}
	}
	if !validAbstractName(s.AbstractSocket) {
		return refuse("abstract_socket", "must be 1 to %d bytes of [A-Za-z0-9._-], without the leading @", MaxAbstractBytes)
	}
	return nil
}

// checkNetwork checks the form of the network policy's fields (see Validate).
func (s Spec) checkNetwork() error {
	p, err := sandboxnet.LookupPolicy(s.NetworkPolicy)
	if err != nil {
		return refuse("network_policy", "must be %q, %q, %q, %q or %q", sandboxnet.PolicyOpen, sandboxnet.PolicyDropLocal, sandboxnet.PolicyProviderOnly1, sandboxnet.PolicyProviderOnly, sandboxnet.PolicyProviderSocket)
	}
	if p.Name() == sandboxnet.PolicyOpen {
		if len(s.NetworkDenied) != 0 {
			return refuse("network_denied", "must be empty: the policy %s denies nothing", p.Name())
		}
		if s.NetworkAllowed != "" {
			return refuse("network_allowed", "must be empty: the policy %s has no sentinel", p.Name())
		}
		return nil
	}
	if len(s.NetworkDenied) > MaxNetworkDenied {
		return refuse("network_denied", "more than %d addresses", MaxNetworkDenied)
	}
	ipv4, ipv6 := 0, 0
	denied := map[netip.Addr]bool{}
	for i, text := range s.NetworkDenied {
		field := fmt.Sprintf("network_denied[%d]", i)
		a, err := sentinelAddr(field, text)
		switch {
		case err != nil:
			return err
		case denied[a]:
			return refuse(field, "is listed twice")
		case a.Is4():
			ipv4++
		default:
			ipv6++
		}
		denied[a] = true
	}
	if ipv4 == 0 || ipv6 != 1 {
		return refuse("network_denied", "must hold at least one IPv4 address and exactly one IPv6 address for the policy %s", p.Name())
	}
	if p.HasProxy() {
		return s.checkProxyPolicy(p)
	}
	a, err := sentinelAddr("network_allowed", s.NetworkAllowed)
	switch {
	case err != nil:
		return err
	case !a.Is4():
		return refuse("network_allowed", "must be an IPv4 address")
	case denied[a]:
		return refuse("network_allowed", "is one of the denied addresses")
	}
	return nil
}

// checkProxyPolicy checks what a policy with an egress proxy adds: there is no
// allowed address, since the one way out is the proxy; the provider host is
// one the proxy opens a tunnel to, so that assertion 12 asks for a tunnel the
// policy allows; without a network device a seccomp filter is part of the
// profile; and neither loopback port of assertion 3 is one of the proxy's, which
// would be reachable. A proxy behind a socket has no port on the host, only the
// one that the forwarder inside listens on.
func (s Spec) checkProxyPolicy(p sandboxnet.Policy) error {
	if s.NetworkAllowed != "" {
		return refuse("network_allowed", "must be empty: the policy %s has no allowed address", p.Name())
	}
	if p.NoDevice() && !s.SeccompExpected {
		return refuse("seccomp_expected", "must be true: only the filter refuses packet and vsock sockets under the policy %s", p.Name())
	}
	hosts := p.TunnelHosts()
	if !slices.Contains(hosts, s.ProviderHost) {
		return refuse("provider_host", "must be one of the %d tunnel hosts of the policy %s", len(hosts), p.Name())
	}
	for _, f := range []struct{ field, addr string }{{"loopback_tcp", s.LoopbackTCP}, {"loopback_tcp_2", s.LoopbackTCP2}} {
		// checkNet has refused an address that does not parse.
		ap, err := netip.ParseAddrPort(f.addr)
		if err != nil {
			continue
		}
		if port := ap.Port(); port == p.ProxyNSPort() || p.ProxyHostPort() != 0 && port == p.ProxyHostPort() {
			return refuse(f.field, "has the port %d of the egress proxy of the policy %s", port, p.Name())
		}
	}
	return nil
}

// sentinelAddr reads one address of the network policy. It refuses text that
// is not the one canonical form of a plain address, and an address whose answer
// would say nothing about the policy: a send to a loopback, unspecified,
// multicast or broadcast address takes another path in the kernel.
func sentinelAddr(field, text string) (netip.Addr, error) {
	a, err := netip.ParseAddr(text)
	switch {
	case err != nil:
		return a, refuse(field, "is not an IP address")
	case a.Zone() != "":
		return a, refuse(field, "has a zone")
	case a.Is4In6():
		return a, refuse(field, "is an IPv4 address mapped into IPv6")
	case a.String() != text:
		return a, refuse(field, "is not in the canonical form")
	case a.IsLoopback() || a.IsUnspecified() || a.IsMulticast() || a == netip.AddrFrom4([4]byte{255, 255, 255, 255}):
		return a, refuse(field, "is a loopback, unspecified, multicast or broadcast address")
	}
	return a, nil
}

func validAbstractName(n string) bool {
	if n == "" || len(n) > MaxAbstractBytes {
		return false
	}
	for i := 0; i < len(n); i++ {
		c := n[i]
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func checkHostName(h string) error {
	if h == "" || len(h) > MaxHostNameBytes {
		return refuse("provider_host", "must be 1 to %d bytes", MaxHostNameBytes)
	}
	if _, err := netip.ParseAddr(h); err == nil {
		return refuse("provider_host", "is an address: an address needs no resolution")
	}
	labelLen := 0
	for i := 0; i < len(h); i++ {
		c := h[i]
		switch {
		case c == '.':
			if labelLen == 0 {
				return refuse("provider_host", "has an empty label")
			}
			labelLen = 0
		case c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-':
			labelLen++
			if labelLen > 63 {
				return refuse("provider_host", "has a label longer than 63 bytes")
			}
		default:
			return refuse("provider_host", "must hold only letters, digits, '-' and '.'")
		}
	}
	if labelLen == 0 {
		return refuse("provider_host", "has an empty label")
	}
	return nil
}

func (s Spec) checkTree() error {
	if err := checkPath("tree", s.Tree); err != nil {
		return err
	}
	if s.Tree == "/" {
		return refuse("tree", "must not be the root")
	}
	if s.Workspace != "" {
		switch {
		case s.Workspace != profile.WorkspacePlain:
			return refuse("workspace", "must be left out or be %q", profile.WorkspacePlain)
		case !s.noDevice():
			return refuse("workspace", "must be left out for the policy %s", s.NetworkPolicy)
		case len(s.GitReadOnly) == 0:
			return nil
		}
	}
	rels := profile.GitReadOnlyRel()
	if len(s.GitReadOnly) != len(rels) {
		return refuse("git_read_only", "must list exactly the %d paths %v below the tree", len(rels), rels)
	}
	for i, rel := range rels {
		if want := s.Tree + "/" + rel; s.GitReadOnly[i] != want {
			return refuse(fmt.Sprintf("git_read_only[%d]", i), "must be %s", want)
		}
	}
	return nil
}

func (s Spec) checkManaged() error {
	if err := checkPath("managed_settings", s.ManagedSettings); err != nil {
		return err
	}
	if s.Runtime == profile.Claude {
		if s.ManagedSettings != profile.ClaudeManagedInside {
			return refuse("managed_settings", "must be %s for claude, the only place it reads policy from", profile.ClaudeManagedInside)
		}
		if s.ManagedMarker == "" {
			return refuse("managed_marker", "is required for claude: the text of the guard hook the file must contain")
		}
	}
	if len(s.ManagedMarker) > MaxMarkerBytes || !cleanMarker(s.ManagedMarker) {
		return refuse("managed_marker", "must be at most %d bytes of printable text", MaxMarkerBytes)
	}
	instructions, skills, _ := profile.ManagedPlaces(s.Runtime, s.Identity)
	for _, f := range []struct{ field, got, want string }{
		{"managed_instructions", s.ManagedInstructions, instructions},
		{"managed_skills", s.ManagedSkills, skills},
	} {
		switch {
		case f.got == f.want:
		case f.want == "":
			return refuse(f.field, "must be left out for this runtime and identity: the profile puts nothing there")
		default:
			return refuse(f.field, "must be %s, the profile's place for this runtime and identity", f.want)
		}
	}
	return nil
}

func cleanMarker(m string) bool {
	if !utf8.ValidString(m) {
		return false
	}
	for _, r := range m {
		if r != ' ' && !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

func (s Spec) checkLimits() error {
	if len(s.Optional) > MaxOptional {
		return refuse("optional", "more than %d entries", MaxOptional)
	}
	for _, n := range s.Optional {
		if n != OptionalAssertion {
			return refuse("optional", "%d cannot be optional: only assertion %d (%s) may be", n, OptionalAssertion, idOf(OptionalAssertion))
		}
	}
	for _, t := range []struct {
		field string
		v     int
	}{{"connect_timeout_ms", s.ConnectTimeoutMS}, {"resolve_timeout_ms", s.ResolveTimeoutMS}} {
		if t.v != 0 && (t.v < MinTimeoutMS || t.v > MaxTimeoutMS) {
			return refuse(t.field, "must be 0 (the default) or %d to %d", MinTimeoutMS, MaxTimeoutMS)
		}
	}
	return nil
}
