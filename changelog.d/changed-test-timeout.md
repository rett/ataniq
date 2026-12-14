- `make test` and all `test-*` targets now give each Go package 40 minutes
  by default so that `./tests/` has time to finish under load. Override the
  timeout with `TEST_TIMEOUT`, for example `make test TEST_TIMEOUT=20m`.
