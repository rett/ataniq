// Package sandboxnet derives the network inputs of the lead sandbox: the
// resolv.conf the holder writes for the sandbox ([Derive], [DeriveFromFS]), the
// argument list of the pasta network wrapper ([PastaArgs]), and the closed set
// of named network policies ([Policy], [LookupPolicy]); the lead-hosting
// design, section 3.2.
//
// The package is pure. Functions take file content as bytes, or read through
// the small [FS] interface that tests replace with a fake. Nothing here starts
// a process, creates a namespace or writes a file, and input that a host or a
// lead could write is bounded before any of it is kept.
//
// [PolicyOpen] does not narrow outbound traffic: its arguments ([PastaArgs])
// give outbound NAT with no port forwarding, and the host's non-loopback
// addresses and the LAN stay reachable. Its resolv.conf is derived from the
// host's. [PolicyDropLocal] adds the words that turn IPv6 off and forward DNS
// to the host's stub resolver, and has one fixed resolver line in place of the
// derived file. Its deny lists are data for the workload unit's address filter:
// this package enforces nothing.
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
