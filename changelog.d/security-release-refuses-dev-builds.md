- `ah-release build` and `ah-release check`, and the no-AI check that
  `ah-switch` and the boot check run on a release, now refuse a file of the
  release's `bin/` that was built with the canary, owner-channel or dev launch
  build tag, that holds the dev build's mark, or that is an executable whose
  Go build information cannot be read: `FAIL: tagged-binary` for the builder
  and the check (a build makes nothing), `HIT tagged-binary` for the no-AI
  check. The detail names the tag, or says `mark` or `unreadable`.
