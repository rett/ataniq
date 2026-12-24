- `ataniq-render egress` is the CONNECT proxy for managed leads. It tunnels TLS,
  without decrypting it, only to a fixed list of host names on port 443,
  refuses every other request before any name is resolved, and signs each
  answer with the `Ataniq-Egress` header. It serves only the managed network
  policy's list, and refuses to serve while that policy has no egress proxy. It
  counts its connection limit and its refusal lines for each local account, so
  one lead cannot take the connections of another.
