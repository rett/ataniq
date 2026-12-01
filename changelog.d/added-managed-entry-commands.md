- `ataniqd run --managed CONFIG`, the entry of the managed daemon, which no
  build runs yet: every build refuses it before it reads any file, with
  `managed-not-ready` (exit 10), and at exit 2 in a build with the
  `ataniq_canary` or `ataniq_ownerchannel` tag or with any other flag of
  `run`. The daemon stays read-only.
