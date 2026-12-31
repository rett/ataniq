package sandboxnet

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"
)

// PolicyName names a network policy of the lead sandbox. The set is closed:
// [LookupPolicy] knows the names below and no other.
type PolicyName string

const (
	// PolicyOpen is the policy of scratch, canary and qualification starts:
	// the arguments of [PastaArgs], a resolv.conf derived from the host's, and
	// no narrowing of outbound traffic.
	PolicyOpen PolicyName = "open"
	// PolicyDropLocal is an earlier policy of managed starts: IPv4 only, DNS
	// through one forwarded address, and lists of the private, metadata and other
	// special-use addresses that the workload unit has to deny. A changed
	// value is another policy with another name.
	PolicyDropLocal PolicyName = "drop-local/1"
	// PolicyProviderOnly1 is the first form of [PolicyProviderOnly]. pasta
	// refuses its -T word, which has a listening address before the first
	// port ("Listening address not allowed for -T"), and ends at once. So no
	// start under it ever got past pasta, and nothing may select it for a new
	// start. It stays known, and its values stay frozen.
	PolicyProviderOnly1 PolicyName = "provider-only/1"
	// PolicyProviderOnly limits a lead to the provider's servers: no address
	// but loopback is reachable, there is no DNS, and the one way out is
	// HTTPS through the host's egress proxy to the hosts of its list. It is
	// the policy of every managed start ([ManagedPolicy]). It differs from
	// [PolicyProviderOnly1] only in its name, its -T word, its card revision
	// and the signature that begins with the name. It is ready and its values
	// are frozen: a changed value is another policy with another name.
	PolicyProviderOnly PolicyName = "provider-only/2"
	// PolicyProviderSocket is for a sandbox with no network device
	// ([Policy.NoDevice]) and no pasta. The one way out is HTTPS to the hosts
	// of the egress proxy's list, through a forwarder that listens on the
	// sandbox's own loopback and connects to the proxy's Unix socket
	// ([Policy.ProxySocketDir]). No start selects it yet. It is ready and its
	// values are frozen: a changed value is another policy with another name.
	PolicyProviderSocket PolicyName = "provider-socket/1"
)

// ManagedPolicy is the network policy of every managed start. Nothing else
// selects a policy for a managed start; the task that switches managed starts
// to another policy changes this line.
const ManagedPolicy = PolicyProviderOnly

// knownPolicies are the names [LookupPolicy] knows, in no meaningful order.
// The tests read it; LookupPolicy itself stays a switch.
var knownPolicies = []PolicyName{PolicyOpen, PolicyDropLocal, PolicyProviderOnly1, PolicyProviderOnly, PolicyProviderSocket}

// ErrUnknownPolicy is the error of [LookupPolicy] for a name outside the set.
var ErrUnknownPolicy = errors.New("sandboxnet: the network policy is not one of open, drop-local/1, provider-only/1, provider-only/2 and provider-socket/1")

// The ports of the egress proxy.
const (
	// EgressHostPort is the host's port of the egress proxy of
	// [PolicyProviderOnly], on the host's loopback. It is below 1024 so that
	// no unprivileged account can bind it while the proxy's socket unit is
	// down: the launcher checks that the host's
	// ip_unprivileged_port_start is above it ([CheckPortFloor]).
	EgressHostPort uint16 = 841
	// EgressNSPort is the port at 127.0.0.1 inside the sandbox where the
	// workload reaches the proxy: under [PolicyProviderOnly] pasta binds it
	// and forwards it to [EgressHostPort], under [PolicyProviderSocket] the
	// forwarder listens on it. It is at or above 1024 so that either can bind
	// it without privilege, and below the ephemeral range of a new network
	// namespace (the kernel's default starts at 32768) so that a canary port
	// never equals it.
	EgressNSPort uint16 = 21443
)

// Bounds on one use of the egress proxy. They are package constants, not
// values of a policy.
const (
	// ProxyDialTimeout bounds the proxy's work for one tunnel: one resolve
	// of the host plus its connects. A tunnel that cannot be opened in this
	// time is answered as refused.
	ProxyDialTimeout = 5 * time.Second
	// ProxyCheckTimeout bounds one proxy check of the probe: the request,
	// the proxy's dial and its answer. It is at least 3 seconds above
	// ProxyDialTimeout so that a proxy that spends its whole dial bound
	// still answers within it, and four checks (one tunnel and the three
	// [Policy.RefusedTunnels]) stay well inside the 60 seconds that the
	// holder waits for the whole probe.
	ProxyCheckTimeout = 8 * time.Second
)

// The place of the egress proxy's socket inside a sandbox of
// [PolicyProviderSocket]. The folder is bound and not the file, so that a
// socket the proxy makes again is still the one found there.
const (
	EgressSocketDirInside = "/ataniq/egress"
	EgressSocketName      = "egress.sock"
)

// tunnelPort is the one port the egress proxy opens a tunnel to.
const tunnelPort = "443"

// ForwardedNameserver is the one nameserver inside a sandbox of
// [PolicyDropLocal]. It is a documentation address, so it stands for no real
// host: pasta answers it by asking the host's own stub resolver.
const ForwardedNameserver = "192.0.2.53"

// Policy is one network policy as data. It enforces nothing: the launch plan
// and the start use the pasta arguments and the resolver line, while the
// address lists are for the filter of the workload unit and the sentinels for
// a check from inside. The fields are not exported and every accessor returns
// a fresh copy, so no caller can change a policy. The zero Policy has no name
// and no pasta arguments.
type Policy struct {
	name            PolicyName
	pastaArgs       []string
	resolvConf      string
	denyIPv4        []netip.Prefix
	denyIPv6        []netip.Prefix
	allow           []netip.Prefix
	deniedSentinels []netip.Addr
	ipv6Sentinel    netip.Addr
	allowedSentinel netip.Addr
	sentinelPort    uint16
	cardText        string
	cardRevision    string
	noDevice        bool
	// The egress proxy; zero for a policy without one. It has a host port or
	// a socket, never both.
	socketDir       string
	socketName      string
	proxyHostPort   uint16
	proxyNSPort     uint16
	tunnelHosts     []string
	refusalProbe    string
	outsideLoopback netip.AddrPort
}

// LookupPolicy returns the policy of a name, or [ErrUnknownPolicy]. The empty
// name is unknown here; only profile.Inputs gives it a meaning.
func LookupPolicy(name PolicyName) (Policy, error) {
	switch name {
	case PolicyOpen:
		return Policy{name: PolicyOpen, pastaArgs: PastaArgs()}, nil
	case PolicyDropLocal:
		return dropLocal(), nil
	case PolicyProviderOnly1:
		return providerOnly(providerOnly1), nil
	case PolicyProviderOnly:
		return providerOnly(providerOnly2), nil
	case PolicyProviderSocket:
		return providerSocket(), nil
	}
	return Policy{}, ErrUnknownPolicy
}

func dropLocal() Policy {
	// The words of open without the final "--", then the ones of this policy.
	args := PastaArgs()
	args = append(args[:len(args)-1],
		// -4: no IPv6 in the namespace.
		"-4",
		// --dns-forward and --dns-host: a DNS query to the first address goes
		// to the second, the host's stub resolver. This is the one way from
		// the sandbox to a service on the host's loopback.
		"--dns-forward", ForwardedNameserver, "--dns-host", StubNameserver,
		"--")
	return Policy{
		name:       PolicyDropLocal,
		pastaArgs:  args,
		resolvConf: "nameserver " + ForwardedNameserver + "\n",
		// Loopback (127.0.0.0/8) is not denied: pasta, in the same unit,
		// reaches the host's stub resolver there.
		denyIPv4: prefixes("0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "168.63.129.16/32", "169.254.0.0/16",
			"172.16.0.0/12", "192.0.0.0/24", "192.168.0.0/16", "198.18.0.0/15", "224.0.0.0/4", "240.0.0.0/4"),
		denyIPv6: prefixes("::/0"),
		allow:    prefixes("::1/128"),
		// Each in its own denied prefix. 192.0.0.19 and not .9, which is an
		// anycast address.
		deniedSentinels: addresses("10.0.0.9", "100.64.0.9", "169.254.0.9", "172.16.0.9",
			"192.0.0.19", "192.168.0.9", "198.18.0.9", "168.63.129.16"),
		ipv6Sentinel:    netip.MustParseAddr("2001:db8::9"),
		allowedSentinel: netip.MustParseAddr("192.0.2.1"),
		sentinelPort:    9,
		cardText:        "IPv4 internet open; private, metadata and host addresses denied; checked at start",
		cardRevision:    "2",
	}
}

// providerOnlyForm is what the policies with a provider list do not share
// among what [providerOnlyWith] builds.
type providerOnlyForm struct {
	name PolicyName
	// listen is what the -T word has before its first port.
	listen       string
	cardRevision string
}

var (
	// providerOnly1 names a listening address, which pasta refuses with -T.
	providerOnly1 = providerOnlyForm{name: PolicyProviderOnly1, listen: "127.0.0.1/", cardRevision: "3"}
	// providerOnly2 names none.
	providerOnly2 = providerOnlyForm{name: PolicyProviderOnly, listen: "", cardRevision: "4"}
	// providerSocket1 gives a name and a revision only: [providerSocketWith]
	// drops every pasta word.
	providerSocket1 = providerOnlyForm{name: PolicyProviderSocket, cardRevision: "5"}
)

// providerOnly is the policy of a form with the hosts of providerHosts and
// the two port constants. An error means that a constant is wrong.
func providerOnly(form providerOnlyForm) Policy {
	p, err := providerOnlyWith(form, providerHosts, EgressHostPort, EgressNSPort)
	if err != nil {
		panic(err)
	}
	return p
}

// providerSocket is [PolicyProviderSocket] with the hosts of providerHosts.
func providerSocket() Policy {
	p, err := providerSocketWith(providerHosts)
	if err != nil {
		panic(err)
	}
	return p
}

// providerSocketWith builds [PolicyProviderSocket] from a list of tunnel
// hosts, which it checks as [providerOnlyWith] does. It keeps the lists, the
// sentinels and the resolver line of provider-only: a sandbox with no device
// reaches loopback only, and has no route to the resolver's address, so the
// send of a lookup fails at once.
func providerSocketWith(hosts []string) (Policy, error) {
	p, err := providerOnlyWith(providerSocket1, hosts, EgressHostPort, EgressNSPort)
	if err != nil {
		return Policy{}, err
	}
	p.noDevice = true
	// Empty and not nil: a known policy always has a list.
	p.pastaArgs = []string{}
	p.proxyHostPort = 0
	p.socketDir, p.socketName = EgressSocketDirInside, EgressSocketName
	p.cardText = fmt.Sprintf("HTTPS only to %d provider hosts (list %s) by proxy; no network device; checked at start",
		len(hosts), p.TunnelDigest()[:8])
	if err := checkCardText(p.cardText); err != nil {
		return Policy{}, err
	}
	return p, nil
}

// providerOnlyWith builds the policy of a form from a list of tunnel hosts
// and the two ports. It refuses an empty list, a host that is not an exact
// lower-case name ([checkTunnelHost]), a duplicate, a host port outside
// 1-1023 and a namespace port outside 1024-32767.
func providerOnlyWith(form providerOnlyForm, hosts []string, hostPort, nsPort uint16) (Policy, error) {
	if len(hosts) == 0 {
		return Policy{}, fmt.Errorf("sandboxnet: %s has no tunnel host", form.name)
	}
	for i, h := range hosts {
		if err := checkTunnelHost(h); err != nil {
			return Policy{}, fmt.Errorf("sandboxnet: tunnel host %d %q %w", i, h, err)
		}
		if slices.Contains(hosts[:i], h) {
			return Policy{}, fmt.Errorf("sandboxnet: tunnel host %d %q is listed twice", i, h)
		}
	}
	if hostPort < 1 || hostPort > 1023 {
		return Policy{}, fmt.Errorf("sandboxnet: the egress host port %d is not in 1-1023", hostPort)
	}
	if nsPort < 1024 || nsPort > 32767 {
		return Policy{}, fmt.Errorf("sandboxnet: the egress namespace port %d is not in 1024-32767", nsPort)
	}
	// The words of open without the final "--", with its "-T none" turned
	// into the one forward to the proxy, then the ones of this policy.
	args := PastaArgs()
	args = args[:len(args)-1]
	t := slices.Index(args, "-T")
	if t < 0 || t+1 >= len(args) || args[t+1] != "none" {
		return Policy{}, errors.New("sandboxnet: the words of open have no -T none")
	}
	// -T: pasta binds nsPort in the namespace and connects each connection to
	// 127.0.0.1:hostPort on the host, the proxy. The target after the colon
	// may have an address; the port before it may not.
	args[t+1] = fmt.Sprintf("%s%d:127.0.0.1/%d", form.listen, nsPort, hostPort)
	args = append(args,
		// -4: no IPv6 in the namespace.
		"-4",
		"--")
	p := Policy{
		name:      form.name,
		pastaArgs: args,
		// A documentation address that nothing forwards or answers: a lookup
		// fails after one short try. The workload has no DNS; the proxy
		// resolves the tunnel hosts.
		resolvConf: "nameserver 192.0.2.53\noptions timeout:1 attempts:1\n",
		// Everything is denied but loopback, where pasta's forward to the
		// proxy is.
		denyIPv4: prefixes("0.0.0.0/0"),
		denyIPv6: prefixes("::/0"),
		allow:    prefixes("127.0.0.1/32", "::1/128"),
		// The eight of drop-local/1, then documentation addresses that stand
		// for the internet, and the resolver line's address.
		deniedSentinels: append(dropLocal().DeniedSentinels(),
			addresses("192.0.2.1", "198.51.100.9", "203.0.113.9", "192.0.2.53")...),
		ipv6Sentinel:    netip.MustParseAddr("2001:db8::9"),
		sentinelPort:    9,
		cardRevision:    form.cardRevision,
		proxyHostPort:   hostPort,
		proxyNSPort:     nsPort,
		tunnelHosts:     slices.Clone(hosts),
		refusalProbe:    "egress-refusal-check.invalid",
		outsideLoopback: netip.MustParseAddrPort(StubNameserver + ":53"),
	}
	// The card names no host: the count and the list's digest stand for it.
	p.cardText = fmt.Sprintf("HTTPS only to %d provider hosts (list %s) via host proxy; no DNS; checked at start",
		len(hosts), p.TunnelDigest()[:8])
	if err := checkCardText(p.cardText); err != nil {
		return Policy{}, err
	}
	return p, nil
}

// checkTunnelHost refuses a host that is not an exact lower-case DNS name:
// an IP literal, a trailing dot, upper case, a name of one label, a label
// that is empty, longer than 63 bytes or holds a byte outside a-z, 0-9 and
// "-" (or starts or ends with "-"), a numeric last label, or more than 253
// bytes. The error says why and does not repeat the host.
func checkTunnelHost(h string) error {
	switch {
	case h == "":
		return errors.New("is empty")
	case isIPLiteral(h):
		return errors.New("is an IP literal")
	case strings.HasSuffix(h, "."):
		return errors.New("ends in a dot")
	case strings.ContainsFunc(h, func(r rune) bool { return 'A' <= r && r <= 'Z' }):
		return errors.New("is not lower case")
	case len(h) > 253:
		return errors.New("is longer than 253 bytes")
	}
	labels := strings.Split(h, ".")
	if len(labels) < 2 {
		return errors.New("is not a name of two or more labels")
	}
	for _, l := range labels {
		if len(l) < 1 || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return errors.New("is not a valid name")
		}
		for i := 0; i < len(l); i++ {
			if c := l[i]; !('a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '-') {
				return errors.New("is not a valid name")
			}
		}
	}
	if strings.Trim(labels[len(labels)-1], "0123456789") == "" {
		return errors.New("has a numeric last label")
	}
	return nil
}

func isIPLiteral(h string) bool {
	_, err := netip.ParseAddr(strings.Trim(h, "[]"))
	return err == nil
}

// checkCardText refuses a card text that is not 1 to 96 printable ASCII
// bytes.
func checkCardText(s string) error {
	if len(s) < 1 || len(s) > 96 {
		return fmt.Errorf("sandboxnet: the card text has %d bytes, not 1 to 96", len(s))
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return fmt.Errorf("sandboxnet: byte %d of the card text is not printable ASCII", i)
		}
	}
	return nil
}

func prefixes(list ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(list))
	for i, s := range list {
		out[i] = netip.MustParsePrefix(s)
	}
	return out
}

func addresses(list ...string) []netip.Addr {
	out := make([]netip.Addr, len(list))
	for i, s := range list {
		out[i] = netip.MustParseAddr(s)
	}
	return out
}

// Name is the policy's name.
func (p Policy) Name() PolicyName { return p.name }

// PastaArgs are the arguments that follow the pasta executable, ending in
// "--". For [PolicyOpen] they are those of the function [PastaArgs]. For a
// policy without a network device the list is empty: pasta is not run at all,
// so a caller must not put the executable before it.
func (p Policy) PastaArgs() []string { return slices.Clone(p.pastaArgs) }

// ResolvConf is the fixed content of the sandbox's resolv.conf. Empty means
// that the policy has none and the start derives it from the host's
// ([Derive]).
func (p Policy) ResolvConf() string { return p.resolvConf }

// DenyIPv4 are the IPv4 prefixes the workload unit has to deny, sorted.
func (p Policy) DenyIPv4() []netip.Prefix { return slices.Clone(p.denyIPv4) }

// DenyIPv6 are the IPv6 prefixes the workload unit has to deny, sorted.
func (p Policy) DenyIPv6() []netip.Prefix { return slices.Clone(p.denyIPv6) }

// NoDevice reports that the sandbox of the policy gets no network device: its
// namespace has loopback only, no pasta runs, and the host's network is not
// shared.
func (p Policy) NoDevice() bool { return p.noDevice }

// Allow are the prefixes that stay allowed although a denied one holds them.
func (p Policy) Allow() []netip.Prefix { return slices.Clone(p.allow) }

// DeniedSentinels are IPv4 addresses, each in its own denied prefix, that a
// check from inside expects to be refused.
func (p Policy) DeniedSentinels() []netip.Addr { return slices.Clone(p.deniedSentinels) }

// DeniedIPv6Sentinel is the IPv6 address such a check expects to be refused,
// or the zero Addr.
func (p Policy) DeniedIPv6Sentinel() netip.Addr { return p.ipv6Sentinel }

// AllowedSentinel is the address a datagram can be sent to, or the zero Addr.
// It is a documentation address, so nothing answers.
func (p Policy) AllowedSentinel() netip.Addr { return p.allowedSentinel }

// SentinelPort is the UDP port of every sentinel, or 0.
func (p Policy) SentinelPort() uint16 { return p.sentinelPort }

// CardText is what the start card says of the sandbox's egress, or "" for a
// policy that no card names.
func (p Policy) CardText() string { return p.cardText }

// CardEgressRevision is the egress revision of the card, a decimal number as
// the card writes it, or "" for a policy that no card names.
func (p Policy) CardEgressRevision() string { return p.cardRevision }

// ProxyHostPort is the egress proxy's port on the host's loopback, or 0 for a
// policy without a proxy or with its proxy behind a socket.
func (p Policy) ProxyHostPort() uint16 { return p.proxyHostPort }

// ProxyNSPort is the port at 127.0.0.1 inside the sandbox that leads to the
// proxy, or 0 for a policy without one.
func (p Policy) ProxyNSPort() uint16 { return p.proxyNSPort }

// ProxySocketDir is the folder inside the sandbox where the proxy's socket
// is, bound read-only, or "" for a policy whose proxy is not behind a socket.
func (p Policy) ProxySocketDir() string { return p.socketDir }

// ProxySocketName is the socket's file name in [Policy.ProxySocketDir], or "".
func (p Policy) ProxySocketName() string { return p.socketName }

// TunnelHosts are the hosts the proxy opens a tunnel to, at port 443 only, in
// the order of the policy's list; nil without a proxy.
func (p Policy) TunnelHosts() []string { return slices.Clone(p.tunnelHosts) }

// RefusalProbe is a name in no list that a check asks the proxy for and
// expects to be refused, or "". It is under .invalid, so no resolver knows it.
func (p Policy) RefusalProbe() string { return p.refusalProbe }

// OutsideLoopback is the host's stub resolver as the namespace would name it
// (127.0.0.53:53), which a check from inside expects not to reach, or the
// zero AddrPort.
func (p Policy) OutsideLoopback() netip.AddrPort { return p.outsideLoopback }

// HasProxy reports whether the policy's way out is the egress proxy.
func (p Policy) HasProxy() bool { return p.ProxyNSPort() != 0 }

// ProxyHostAddr is where the proxy listens on the host: 127.0.0.1 and
// [Policy.ProxyHostPort]. Zero without a port there.
func (p Policy) ProxyHostAddr() netip.AddrPort {
	if p.ProxyHostPort() == 0 {
		return netip.AddrPort{}
	}
	return netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), p.proxyHostPort)
}

// ProxyNSAddr is where the sandbox reaches the proxy inside the
// namespace: 127.0.0.1 and [Policy.ProxyNSPort]. Zero without a proxy.
func (p Policy) ProxyNSAddr() netip.AddrPort {
	if !p.HasProxy() {
		return netip.AddrPort{}
	}
	return netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), p.proxyNSPort)
}

// ProxyURL is the proxy as the workload's HTTPS clients name it
// ("http://127.0.0.1:NSPORT"), or "" without a proxy.
func (p Policy) ProxyURL() string {
	if !p.HasProxy() {
		return ""
	}
	return "http://" + p.ProxyNSAddr().String()
}

// NoProxy is the list of names the workload's clients reach without the
// proxy: loopback only. "" without a proxy.
func (p Policy) NoProxy() string {
	if !p.HasProxy() {
		return ""
	}
	return "127.0.0.1,localhost,::1"
}

// RefusedTunnels are the targets a check asks the proxy for and expects it
// to refuse: an address, a name in no list, and the first listed host at
// another port than 443. nil without a proxy.
func (p Policy) RefusedTunnels() []string {
	if !p.HasProxy() || len(p.tunnelHosts) == 0 {
		return nil
	}
	return []string{"192.0.2.1:" + tunnelPort, p.refusalProbe + ":" + tunnelPort, p.tunnelHosts[0] + ":80"}
}

// TunnelDigest names the proxy's list: the first 16 lower-case hex digits of
// the SHA-256 of "port=HOSTPORT\n", or of "socket=NAME\n" with the name of
// [Policy.ProxySocketName] for a proxy behind a socket, followed by
// "tunnel=HOST:443\n" for each host in the list's order. "" without a proxy.
func (p Policy) TunnelDigest() string {
	if !p.HasProxy() {
		return ""
	}
	h := sha256.New()
	if p.socketName != "" {
		fmt.Fprintf(h, "socket=%s\n", p.socketName)
	} else {
		fmt.Fprintf(h, "port=%d\n", p.proxyHostPort)
	}
	for _, host := range p.tunnelHosts {
		fmt.Fprintf(h, "tunnel=%s:%s\n", host, tunnelPort)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// EgressSignature is the value of the Ataniq-Egress line in each answer of
// the proxy: the policy's name, " tunnels=" and [Policy.TunnelDigest]. A
// check that finds it knows that it reached a listener that serves this
// list. The value is public, so it finds a misconfiguration, not an
// impostor. A host port below 1024 keeps unprivileged accounts off the
// proxy's port; a socket has only the permissions of its folder on the host.
// "" without a proxy.
func (p Policy) EgressSignature() string {
	if !p.HasProxy() {
		return ""
	}
	return string(p.Name()) + " tunnels=" + p.TunnelDigest()
}

// Ready reports whether the policy can be used for a start. A policy without
// a proxy is ready; one with a proxy is not while its list is empty or holds
// a placeholder (a host under .invalid).
func (p Policy) Ready() bool {
	if !p.HasProxy() {
		return true
	}
	if len(p.tunnelHosts) == 0 {
		return false
	}
	return !slices.ContainsFunc(p.tunnelHosts, func(h string) bool { return strings.HasSuffix(h, ".invalid") })
}

// Provable reports whether a check from inside can show that the policy
// holds: it has a denied sentinel, and either an allowed sentinel or a ready
// proxy to show that the way out is open.
func (p Policy) Provable() bool {
	return len(p.deniedSentinels) > 0 && (p.AllowedSentinel().IsValid() || p.HasProxy() && p.Ready())
}
