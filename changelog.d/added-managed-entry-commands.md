- `ataniqd run --managed CONFIG`, the entry of the managed daemon, which no
  build runs yet: every build refuses it before it reads any file, with
  `managed-not-ready` (exit 10), and at exit 2 in a build with the
  `ataniq_canary` or `ataniq_ownerchannel` tag or with any other flag of
  `run`. The daemon stays read-only. Two read-only commands of the managed
  activation record: `ataniqd activation draft` prints the unsigned record of
  this host (the exact file bytes, RFC 8785 and one LF) from the managed
  configuration and the hashes of the six executables, every other input a
  required flag; `ataniqd activation check` prints `activation ok epoch N
  sha256 HEX digest WORDS`, or the record's `off` or `invalid` reason (exit 3
  or 4).
