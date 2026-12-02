- `ataniq-probe`'s inside mode takes an optional
  `--release-expect EPOCH:INTENT:DIGEST` beside `--release-fd M`. With it,
  `M` must be a connected unix stream socket that is the report descriptor's
  own (the gate connection), a spec whose digest is not `DIGEST` is refused
  with no report (exit 98), and the agent starts only after one complete
  version 2 release frame (`assert.BoundReleaseFrame`) that binds the role
  epoch, the intent and the digest from the command line and the SHA-256 of
  the probe's own report line. End of file, a partial frame or another binding
  is exit 95 and starts nothing. Without the option nothing changes (a socket
  is still refused). Nothing passes the option outside tests yet.
