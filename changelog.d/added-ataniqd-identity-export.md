- `ataniqd identity export [--state-dir DIR]` prints the daemon's public
  identity as one JSON line: version, authority, store incarnation, the fixed
  store `ataniqd` and the Ed25519 public key in hexadecimal. It prints no
  private byte. A home reads it to pin the daemon without ever reading the
  daemon's state root.
