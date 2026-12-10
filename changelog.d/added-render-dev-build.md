- `make devlaunch-build` now also builds the dev render broker,
  `ataniq-render-devlaunch`, and the dev render witness,
  `ataniq-render-witness-devlaunch`. The dev deploy kit installs eleven
  executables instead of nine, pins their hashes in the launcher's digests and
  the dev waiver's `builds`, reports six unit lines and restarts the two render
  units only when they were already running, the witness first. The dev
  command `ataniqd activation set-builds` takes the two new flags
  `--ataniq-render` and `--ataniq-render-witness`, and a waiver from before
  them gains both at its next deploy. The dev agent kit adds
  `sources.render_gate_dir` to every inputs file it renders.
