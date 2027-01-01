// Package sandboxnet derives the network inputs of the lead sandbox: the
// resolv.conf the holder writes for the sandbox ([Derive], [DeriveFromFS]), the
// argument list of the pasta network wrapper ([PastaArgs]), and the closed set
// of named network policies ([Policy], [LookupPolicy]), with the exchange of
// the egress proxy that the probe, the launcher, the daemon and the proxy
// share ([ProxyRequest], [ReadProxyHead], [CheckSignedAnswer],
// [CheckPortFloor]); the lead-hosting design, section 3.2.
//
// The package is pure. Functions take file content as bytes, or read through
// the small [FS] interface that tests replace with a fake, or through an
// [io.Reader] the caller owns. Nothing here starts a process, opens a
// connection, creates a namespace or writes a file, and input that a host or
// a lead could write is bounded before any of it is kept.
//
// [PolicyOpen] does not narrow outbound traffic: its arguments ([PastaArgs])
// give outbound NAT with no port forwarding, and the host's non-loopback
// addresses and the LAN stay reachable. Its resolv.conf is derived from the
// host's. [PolicyDropLocal], an earlier policy of managed starts, adds the
// words that turn IPv6 off and forward DNS to the host's stub resolver, and has
// one fixed resolver line in place of the derived file. Its deny lists are data
// for the workload unit's address filter: this package enforces nothing.
//
// [PolicyProviderOnly] (provider-only/2) limits a lead to the provider's
// servers. It is the policy of every managed start ([ManagedPolicy]). Its first
// form, [PolicyProviderOnly1] (provider-only/1), stays known, but no start uses
// it: pasta refuses its -T word (below). Its network has this shape.
// The workload unit's filter denies every IPv4 and IPv6 address but loopback
// (127.0.0.1 and ::1), so no direct route out is let through, and IPv6 is off
// (-4). There is no DNS:
// resolv.conf names a documentation address that nothing forwards or
// answers, with one short try. The one way out is a single TCP forward:
// pasta binds NSPORT ([EgressNSPort]) in the namespace, where the workload
// reaches it at 127.0.0.1, and, for each connection, connects to
// 127.0.0.1:HOSTPORT ([EgressHostPort]) on the host's loopback, where the
// egress proxy listens. pasta binds only NSPORT and connects to HOSTPORT; it
// binds nothing on the host. The workload's HTTPS clients name the proxy ([Policy.ProxyURL]) and
// ask it for a CONNECT tunnel ([ProxyRequest]); the proxy resolves and opens
// only the hosts of the policy's list ([Policy.TunnelHosts]) at port 443, and
// signs every answer with an Ataniq-Egress line ([Policy.EgressSignature]).
// A check at start reads that line ([ReadProxyHead], [CheckSignedAnswer]),
// and a start fails closed without it. The signed answer shows that the
// forward reaches a listener that serves this list. The signature is the
// policy's name and a digest of public values, so any listener could give
// it: the check finds a misconfiguration (no proxy, a proxy of another list,
// a forward that goes elsewhere), not an impostor. What keeps unprivileged
// accounts off the proxy's port is that HOSTPORT is below 1024 and the
// host's ip_unprivileged_port_start must be above it ([CheckPortFloor]), so
// no unprivileged account can bind it, even while the proxy's socket unit is
// down. The policy is ready ([Policy.Ready]) and its values are frozen; a
// list with a placeholder, a host under .invalid, would not be ready. What
// each listed host is for, and what the list does not stop, is said beside
// the list in provider_hosts.go.
//
// [PolicyProviderSocket] (provider-socket/1) has the same list of hosts and no
// network device ([Policy.NoDevice]): the namespace has loopback only and no
// pasta runs, so there are no pasta words. The proxy listens on a Unix socket
// ([EgressSocketName]) whose folder is bound read-only at
// [EgressSocketDirInside]. A forwarder inside listens on 127.0.0.1:NSPORT
// ([EgressNSPort]) and connects each connection to that socket, so the
// workload's HTTPS clients name the same [Policy.ProxyURL]. It has no port on
// the host, so [CheckPortFloor] refuses it. Who can reach the socket on the
// host is a matter of the folder's permissions, which this package does not
// set or check. This package only says what the policy is: it starts no
// forwarder and no proxy. Only a start of the one-machine mode selects it.
//
// The -T word follows passt(1) of pasta 2026_10_02.cba3570:
//
//	-T, --tcp-ns spec
//	    Configure TCP port forwarding from target namespace to init
//	    namespace. spec is as described above for TCP.
//
// The spec form "[address[%interface]/]ports ..." has the entry
// "first[-last][:[toaddr/]tofirst[-tolast]]":
//
//	Include range. Forward port numbers between first and last (inclusive)
//	to ports between tofirst and tolast to address toaddr. If toaddr is
//	omitted, automatically determine the guest or namespace address. If
//	tofirst and tolast are omitted, assume the same as first and last.
//
// with the example
//
//	-t 22:23  Forward local port 22 to port 23 on the guest or namespace
//
// Of local traffic it says: "pasta creates a socket in the destination
// namespace, with matching Layer-4 protocol, and uses it to forward local
// data. For TCP, data is forwarded between the originating socket and the
// new socket using the splice(2) system call". Of low ports: "Binding to low
// numbered ports (well-known or system ports, up to 1023): If the port
// forwarding configuration requires binding to ports with numbers lower than
// 1024, passt and pasta will try to bind to them, but will fail, unless,
// either: the sys.net.ipv4.ip_unprivileged_port_start sysctl is set to the
// number of the lowest port passt and pasta need ... or the
// CAP_NET_BIND_SERVICE Linux capability is granted". NSPORT is not below 1024,
// so the forward needs neither. Of --no-map-gw: "Don't remap TCP connections
// and untracked UDP traffic, with the gateway address as destination, to the
// host."
//
// The manual describes one spec for -t and -T, but that version of pasta takes
// no listening address with -T. It ends at once with "Listening address not
// allowed for -T" and the word. An address after the colon, toaddr, is
// allowed. So the word of [PolicyProviderOnly] is
// "NSPORT:127.0.0.1/HOSTPORT", with no address before NSPORT. The word of
// [PolicyProviderOnly1] has one, so no start under it ever got past pasta. The
// manual does not say on which address of the namespace pasta binds NSPORT
// then, nor that toaddr is honoured for -T. The check at start is what shows
// that a connection to 127.0.0.1:NSPORT inside reaches the proxy.
//
// Two limits of the resolv.conf derivation are stated here and not detected:
//
//   - A nameserver that is one of the host's own addresses (for example a
//     resolver listening on the host's LAN address) is accepted. Inside the
//     namespace that pasta configures the address belongs to the namespace, so
//     it is local there and the queries go nowhere. This package does not
//     know the host's addresses, so it cannot tell.
//   - Deriving from the upstream list, and dropping loopback servers, bypasses
//     the policy of the host's own resolver: DNS over TLS, split DNS (per-link
//     routing domains such as a VPN) and filtering. Names may go to the listed
//     servers in clear, and names meant for an internal server may go to a
//     public one.
//
// This package is a proposal and is unqualified. It says what is generated and
// checked, not that the resulting sandbox is safe or supported; qualification
// is a separate, opt-in step.
package sandboxnet
