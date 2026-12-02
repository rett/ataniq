- `ataniqd activation set-builds` (the dev launch build only, never a release
  build) reads an activation record on its standard input and writes it back to
  standard output with the six executable hashes given as flags (`--ataniqd`,
  `--ataniq-holder`, `--ataniq-launcher`, `--ataniq-probe`, `--ataniq-hook` and
  `--ataniq-home`, each 64 lower hex digits) and its activation epoch raised by
  one. It writes no file, refuses to run as root and installs nothing.
