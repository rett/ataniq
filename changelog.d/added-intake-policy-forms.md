- `ataniq-intake review --policy FILE` reviews a change under the project's
  intake policy. A path that is not on the policy's list of ordinary paths, an
  executable file and an odd path need a sign-off, and the review digest covers
  the policy. The review also prints `Policy digest: HEX` and a verdict,
  `Verdict: ordinary` or `Verdict: needs-owner:` with each reason and its
  count (`flagged`, `binary`, `too-large`, `target`, `gates`, `no-pass`).
  The line of a recorded pass that was not made under the policy says so.
  `--path-rule` does not go with it.
- `ataniq-intake verify --policy FILE` runs exactly the policy's gates with the
  sandbox template that the policy names, and refuses another template
  (`refused: template`). The verification record and the output hold the
  policy's digest. `--gate` does not go with it.
- `ataniq-intake integrate --policy FILE` integrates under the policy, in the
  owner's form: each flagged path accepted by its own argument, whatever the
  size. With `--ordinary` it takes only a change whose verdict is ordinary, and
  refuses any other with the reasons (`refused: needs-owner: flagged 1`). Both
  forms refuse a target that the policy does not allow, and always `develop`,
  `master`, `main` and branches below `release/` or `hotfix/`, and a pass that
  was not made under this policy. The output and the intake record hold the
  form and the policy's digest. Without `--policy` the three subcommands print
  and record what they did before.
- `ataniq-intake classify --policy FILE [--records DIR] [--allow-empty]` lists
  the changed paths of a merge that come to the owner under the policy. It
  reads raw records of `git diff-tree` from standard input (its usage gives the
  commands that make them), judges each entry as the review does, and with
  `--records` also names the intakes that signed a listed path and those made
  under another policy. Exit status 0 means that nothing is listed, 1 that
  something is, 2 a usage error and 3 any other failure, with nothing on
  standard output unless writing to it is what failed. It starts nothing and needs neither git nor a state root.
  Only `connect`, `serve` and `classify` read standard input; the other six
  subcommands never do.
