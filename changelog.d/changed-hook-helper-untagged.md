- The sandbox hook helper `ataniq-hook` no longer needs the `ataniq_canary`
  build tag: ordinary builds and `make test` now include it. Its behaviour is
  unchanged: it reports one bounded hook observation for its row and exits
  silently, including when the hook port is unavailable. `make canary-build`
  still builds it into `build/canary/ataniq-hook`.
