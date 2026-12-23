- `make test` now starts with `./tests/`, the slowest package, so a run ends
  sooner. It prints nothing until that package ends, and a failure in another
  package shows only then.
