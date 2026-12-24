- `ataniq-intake review --policy FILE` reviews a change under the project's
  intake policy. A path that is not on the policy's list of ordinary paths, an
  executable file and an odd path need a sign-off, and the review digest covers
  the policy. The review also prints `Policy digest: HEX` and a verdict,
  `Verdict: ordinary` or `Verdict: needs-owner:` with each reason and its
  count (`flagged`, `binary`, `too-large`, `target`, `gates`, `no-pass`).
  `--path-rule` does not go with it.
- `ataniq-intake verify --policy FILE` runs exactly the policy's gates with the
  sandbox template that the policy names, and refuses another template
  (`refused: template`). The verification record and the output hold the
  policy's digest. `--gate` does not go with it.
