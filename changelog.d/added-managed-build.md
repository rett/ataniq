- `make managed-build` builds the six managed executables of a release with no
  build tag into `build/managed/`, each under its release name (`ataniqd`,
  `ataniq-holder`, `ataniq-launcher`, `ataniq-home`, and `ataniq-probe` and
  `ataniq-hook` static for Linux/amd64): the executables whose SHA-256 the
  managed activation record names. It runs doctor and starts nothing, and no CI
  job uses it yet.
