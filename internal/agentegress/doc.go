// Package agentegress gives an agent without a network device its one way
// out: tunnels to a fixed list of host names on port 443.
//
// The [Dialer] opens the upstream connections. It asks the host's ordinary
// resolver and connects only to public addresses.
package agentegress
