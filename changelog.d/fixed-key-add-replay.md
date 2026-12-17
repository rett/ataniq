- The control journal now rejects out-of-order key-add records on replay,
  including approvals without a request, keys added without approval and
  duplicate final records. Older journals that voided a request before
  approval still open.
