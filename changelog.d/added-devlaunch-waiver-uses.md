- `ataniq-launcher devlaunch uses` (the dev launch build only, never a release
  build, and root only) prints the waiver-uses record the dev launcher keeps:
  every dev waiver it accepted, every start with its card and build hashes,
  each stop (once per unit and signal), every refused start and the waiver's
  expiry, as hash-chained lines
  with the chain's verdict and the run anchor's. It reads only. The dev launcher
  also checks the production markers when it starts and before each start, and
  refuses a start whose clock is behind the record's last line.
