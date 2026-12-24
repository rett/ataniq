- Every managed lead's network now reaches only the provider's listed hosts,
  through the host's egress proxy on loopback; names do not resolve inside, and
  a start is refused before any card when the proxy does not answer with its
  signature. A lead started before this change keeps its network until it stops.
