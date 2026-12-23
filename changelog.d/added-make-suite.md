- `make suite` runs the whole test suite on one machine as groups side by
  side: `./tests/` in three groups, the other packages in one, and beside
  them `make test-patched`, `make test-canary`, `make test-ownerchannel` and
  `make test-devlaunch` one after another. It never takes a result from Go's
  test cache, prints each group's output, result and time, and fails when a
  group fails or did not run. `make suite GROUP=NAME` runs one group, and
  `sh scripts/suite.sh --list` prints the groups. An interrupted run stops
  its groups and keeps their logs. The four targets and CI are unchanged.
