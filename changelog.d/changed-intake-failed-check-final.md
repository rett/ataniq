- `ataniq-intake` treats a failed check of a policy as final for the files it
  ran on. A run of `verify --policy FILE` that ends by itself with a status
  other than 0 after a gate has begun is stored with the tree of the tip and
  prints a `Final:` line right after `Outcome: fail`. Another `verify --policy` of that
  commit, or of any commit with the same tree, is refused before anything
  starts with `refused: check-failed-final:`, the commit and the time of the
  failed run, and exit status 1. `review --policy --records` prints a
  `Failed check:` line before the verdict and counts no pass, and both forms of
  `integrate --policy` refuse the tip with the same words, whatever the newest
  record says. A stopped run, a run that ended before its first gate and a
  pass with cut output give no verdict and may be repeated. A new policy file
  starts anew. Without `--policy` nothing changes. `verify --tip ID` is new,
  with and without a policy: it takes the full commit id that the caller means
  to check and refuses with `refused: tip-moved:` when the branch is at another
  commit.
