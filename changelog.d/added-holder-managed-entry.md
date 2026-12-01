- The holder takes the managed command line the root launcher builds,
  `ataniq-holder --managed --launch-dir DIR`. It reads and checks, writing and
  starting nothing, the launch folder's place in the host layout, the
  installed managed activation record, the launcher's root-owned instance file
  and the launch record copy in the folder (against the home key in that file),
  the record's binding to the activation record, and the hashes of the probe
  and hook executables. It then refuses with `managed-not-ready` (exit 2) in
  every build, since no release path exists yet. A build with the
  `ataniq_canary` tag refuses `--managed` with `managed-tag` before it reads
  anything.
