- `ataniq-home check` and `serve --check` print `home check ok` only when the
  installation binding is absent, not configured or valid for this store, and
  its ledger replays. A binding that `status` calls `invalid` or `unknown` is
  refused, with the owner's next step for an identity mismatch. The check
  before the enrollment still passes, and the check still writes nothing and
  asks no witness, so it does not find an older state restored in place.
