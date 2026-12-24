- `ataniq-render egress` is the CONNECT proxy for managed leads. It tunnels TLS,
  without decrypting it, only to a fixed list of host names on port 443,
  refuses every other request before any name is resolved, and signs each
  answer with the `Ataniq-Egress` header. It refuses to serve until the
  provider-only network policy is wired to it.
