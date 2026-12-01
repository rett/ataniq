- `make test-dash` runs the tests of `./tests/` with their shell set to dash,
  the shell CI's `/bin/sh` is, from a host whose `/bin/sh` is bash (it
  refuses with `missing: dash` when dash is not installed; `DASH=PATH` names
  another dash, and `/bin/sh` is not changed). The shell the shell tests
  use is now `$ATANIQ_TEST_SH` (an absolute path to an executable) when set,
  else `/bin/sh`: their stubs start with it and their scripts run with it.
  `make test` is unchanged, and CI does not run the target.
