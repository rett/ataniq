- Canary pass B preparation, both sandbox checks, preflight and step 9 now
  require `--version` to exit 0 and print exactly one line across both streams,
  either the expected version alone or the version followed by ` (Claude Code)`.
  Run `canary-run.sh --self-test` to check the rule offline. The scratch-seat
  instructions give the owner the same rule for the manual check.
