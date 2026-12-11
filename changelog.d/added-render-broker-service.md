- The render broker, `ataniq-render serve`, and its witness,
  `ataniq-render-witness serve`, are new provisional, unqualified programs for
  the managed leads' Qargi gates: the broker holds the paid generator API keys
  and enforces the owner's signed budget envelopes, and the witness, a
  separate process under its own account, keeps the record that detects a
  restore of the broker's store. The broker makes its instance key on its first
  start and prints the fingerprint once for the owner to pin, reads the owner
  pin from root's signers file, the packs from root's packs folder and the gate
  peers from root's peers file, and serves a gate socket and, for root, an
  operator socket whose `enter_key` request is the only way a provider key
  enters (`ataniq-render key enter` sends it, and a key takes effect after a
  restart). It reaches providers only by exact host names resolved over systemd-resolved's
  Varlink socket, never to a private or its own address, follows no redirect
  and sends the key on submit and poll only. The witness's phase 1 does not
  detect a restore of both folders together. Until a qualify command exists,
  only trial envelopes can be admitted on a new store with the shipped
  commands. See `docs/render-broker.md`.
- A test, `tests/namespace_registry_test.go`, holds every SSHSIG namespace the
  repository signs or verifies in one table with its owner package, and fails
  on a namespace missing from the table, on one that two packages use, and on a
  row no code declares.
