// Package agentegress gives an agent without a network device its one way
// out: tunnels to a fixed list of host names on port 443.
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
// resolver and connects only to public addresses.
package agentegress
