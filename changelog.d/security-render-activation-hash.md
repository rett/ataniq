- The release activation draft includes the render broker and witness hashes
  when both executables are present. Both services and the anchor relay now
  verify their running executable against the signed record (the waiver on
  scratch) before opening state, keys or sockets.
  On upgrade, a host with a six-hash record or no record cannot start either
  render service or the relay until the owner drafts and signs a new record
  with both render hashes. Stop the render units, install the record,
  signature and signer pin, then start the units. A diagnostic now names the
  cause before `refused: activation-render-hash`. For an invalid record it
  includes the loader's reason code, such as `waiver-expired`.
  On scratch, even a running broker's witness needs a live waiver to restart.
  When the broker or witness is running, the dev deploy refuses before copying
  files with `refused: waiver-stale` if the waiver is absent or expired, or
  the build has reached its dev sunset. Renew an expired waiver before deploy.
  When both render executables are absent, `ataniqd activation draft` writes
  the six-hash record and prints its render startup restriction on stderr.
