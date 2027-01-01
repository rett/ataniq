// Package agentegress gives an agent without a network device its one way
// out: tunnels to a fixed list of host names on port 443, or with
// Config.AnyName to any public host name on that port, and with Config.APIKey
// the provider route.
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
// The provider route lets the agent use an API key that it never sees. On the
// same socket it serves plain HTTP/1.1, one request for each connection: GET,
// HEAD and POST below /provider/v1/. It sends the request over TLS to the same
// path of Config.APIHost without the prefix, with the key as x-api-key in place
// of every sign-in of the client, and passes the answer on as it comes. The key
// goes to that host alone: no part of a request names another one, and no
// redirect is followed. An answer of the route itself is a short JSON error with
// the Ataniq-Egress signature; an answer of the provider never has that header.
// The route takes the key out of an answer's header and body, unless the
// provider compresses the body although it is asked not to. The agent can do
// with the key whatever the API allows below /v1/. The journal has one line for
// each request, without its path, header or body. Those that got no answer from
// the provider share the budget of the refusal lines.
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
