- A managed start on a host whose `net.vsock.child_ns_mode` is not `local` no
  longer uses up the owner's approval. The daemon now reads the value before it
  asks for a start card, and again before it binds the launch. It refuses any
  other value, and a value it cannot read, with the new reason `vsock-mode`. When
  no card was asked for yet, the reason is in the daemon's log, in the line with
  `start plan of ROLE: refused vsock-mode`. The launcher's own check stays.
