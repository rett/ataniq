// Package agentegress gives an agent without a network device its one way
// out: tunnels to a fixed list of host names on port 443, or with
// Config.AnyName to any public host name on that port, with Config.APIKey the
// provider route, and with Config.Ask the route of its questions.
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
// The question route takes what the agent's client wants to ask its user: a POST
// to /ask with a JSON body of at most 256 KiB, one for each connection. It hands
// the body to Config.Ask as it came and waits up to 12 hours and 5 minutes. The
// answer is the JSON of a yes or a no, or the empty object, which leaves the
// decision to the client. The connection is the question's life: when the client
// closes its side, the question is withdrawn. What it sends after the body is
// dropped. The journal has the line "ask end=END seconds=N", where END is allowed,
// refused, no-decision or gone, and "refused reason=WORD" for a request that is no
// question.
//
// An agent can have 20 questions open beside 64 tunnels and requests of the
// provider route. One question more gets no decision, one tunnel more a 502 with
// the reason dial. Without Config.Ask the proxy alone counts the 64, and refuses
// one more with a 503.
//
// A [WaitClock] keeps the time in which a question is open, in a file of the
// helper outside the sandbox, and [Waited] reads it: a limit on the time of a run
// does not count it. The agent decides when it asks, so it can hold such a limit up
// for as long as its user lets a question wait.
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
