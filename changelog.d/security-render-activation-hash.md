- The release activation draft includes the render broker and witness hashes
  when both executables are present. Both services and the anchor relay now
  verify their running executable against the signed record (the waiver on
  scratch) before opening state, keys or sockets.
  On upgrade, a host with a six-hash record or no record cannot start either
  render service or the relay until the owner drafts and signs a new record
  with both render hashes and has it installed. A diagnostic now names the
  cause before `refused: activation-render-hash`.
  On scratch, even a running broker's witness needs a live waiver to restart.
  Renew an expired waiver before restarting. The dev sunset also applies.
  When both render executables are absent, `ataniqd activation draft` writes
  the six-hash record and prints its render startup restriction on stderr.
