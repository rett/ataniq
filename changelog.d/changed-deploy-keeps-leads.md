- The dev launch deploy keeps the running managed leads. Before it renames
  anything, the root helper lists the managed units, compares the running
  daemon's `managed-handover` line with the new daemon's `lead-handover` line,
  and prints `leads before N`, `leads plan keep|end|none`,
  `leads holder-build same|differs` and `leads closing N`. It refuses with
  `leads-would-end` when the restart would end running leads, and with
  `leads-unknown` when it cannot tell which run. After the restart it prints
  `leads after reattached R closed C`, and fails with `failed: leads` when a lead
  that was to be kept ended. A lead that was already closing before the deploy
  is no such lead. When no lead was loaded and the new daemon still closed one,
  the deploy is a success with one `notice:` line. A loaded lead alone no longer
  stops the deploy: `refused: leads-loaded` is gone, and `--end-leads` now lets
  the helper install although leads end. The first deploy of this change still
  ends the leads, because the running daemon does not write its line yet, so it
  needs `--end-leads`. The deploy helper must be reinstalled first, from the
  checkout that runs `deploy.sh`.
