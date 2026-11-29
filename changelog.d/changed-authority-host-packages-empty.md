- The authority host's package allowlist stays empty by rule. With an empty
  `packages.allow` the no-AI check prints `NOTE packages not enforced` and
  nothing else, also under `--require-policy` (which no longer makes it a
  `HIT policy packages.allow empty`) and without making the run incomplete,
  so `ah-release check` and a switch accept the empty list. A package named in
  `forbidden-packages.list` is still a hit. `ah-release baseline` takes
  `--packages` as optional and then keeps the source's own, empty,
  `share/packages.allow`; a `--packages` file with no entry is accepted too
  and writes an empty list.
