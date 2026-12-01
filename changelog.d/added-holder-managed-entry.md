- The holder takes the managed command line the root launcher builds,
  `ataniq-holder --managed --launch-dir DIR`, and refuses it in every build
  with `managed-not-ready` (exit 2), starting nothing: there is no release path
  yet. A build with the `ataniq_canary` tag refuses it with `managed-tag`
  before it reads anything.
