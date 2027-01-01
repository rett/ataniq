// Package agentegress gives an agent without a network device its one way
// out: tunnels to a fixed list of host names on port 443, or with
// Config.AnyName to any public host name on that port.
//
// Listen makes one Unix socket and one egressproxy.Server for one agent, so
// the host list, the limits and the journal lines are that agent's alone. The
// socket is egress.sock in a folder of the agent's own. Give the sandbox the
// folder and not the socket: after a restart the name stands for a new
// socket, which a mount of the old one does not show.
//
// The agent runs as the same user as the proxy. The folder's mode and the
// check of the peer's user keep other users out, not that user's own
// processes.
//
// The [Dialer] opens the upstream connections. It asks the host's ordinary
// resolver and connects only to public addresses. With AnyName the agent
// chooses the names, and a name can resolve to any address, so the Dialer alone
// keeps the agent off the host and its private networks.
//
// The Dialer also refuses the public addresses in the networks of the host's
// interfaces, for IPv6 the whole /48 around each. It sees neither
// the public address of the user's router in front of a private IPv4 network nor
// the public addresses that a route leads to, through a VPN or in an office
// network. Those pass.
package agentegress
