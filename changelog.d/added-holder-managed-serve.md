- The managed holder (`ataniq-holder --managed --launch-dir DIR`) now also
  reads, before it ends in `managed-not-ready`, the launcher's projects file,
  its own unit, root's sandbox inputs for its role (lead roles only), the
  launch's hook folder and its state folder, with the new refusals
  `projects-file`, `sandbox-inputs`, `agent-digest`, `hook-folder` and
  `state-folder` (exit 2); it first makes itself non-dumpable
  (`launch-handoff` when it cannot). Every build still starts nothing.
