- The dev launch build of `ataniq-holder` (scratch machine only, never a
  release build) now writes `"dev_launch":true` and `"waiver_digest"`, the
  digest of the dev waiver its launch runs under, into its state file
  `holder.json` and into every line of its event log `events.jsonl`. Every
  other build writes neither member, and its file and lines are unchanged.
