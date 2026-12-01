- `ataniq-home serve --config FILE --managed` serves the enrolled daemon on
  the home gate socket of the build's layout (`/run/ataniq-home/gate.sock` in
  a release build): it serves the witness link, opens the store with its
  launch log, starts the witness refresh and only then the gate, which admits
  only the pinned daemon's user ID and control group. A launch record is
  issued only on a fresh witness view and a valid activation record whose
  epoch is not below the one kept in `activation.seen` beside the binding;
  lookups and snapshots need no fresh view. SIGTERM stops the gate, then
  yields the witness session and prints `home serve managed stopped
  yielded=true`; a fenced home exits 1 with `witness-fenced` and no yield. It
  starts no unit and no process.
