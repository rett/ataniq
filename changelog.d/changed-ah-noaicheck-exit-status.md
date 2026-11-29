- `ah-noaicheck` marks every hit as a finding (`HIT`), a notice (`NOTICE`, an
  incomplete result the owner waived) or a note (`NOTE`, an installed package
  that is not in a filled `packages.allow`), in the text and, as `class`, in
  `--json`, and tells them apart by its exit status: 0 clean, 1 when any hit is
  a finding, 3 when there are hits and none is one (before, any hit exited 1).
  A finding is what the check found (an agent binary, installer, credential
  path, provider-key variable, agent process, forbidden package, unit, port,
  firewall difference or outbound proxy target) and also every incomplete
  result, a check that did not finish or could not see a place: the budget
  spent, a walk stopped by its depth, an input that is not a regular file, a
  process list it cannot use, a file or folder it could not read, parse or
  resolve, a release policy left unset, a pinned firewall digest without a
  listing. Where the place lies makes no incomplete result a lesser one,
  since a shell startup file can route around any rule that depends on it;
  only the owner's waiver of a root-owned file under `/etc` or `/usr` (see
  the waiver entry) accepts one. A source inside a function
  body in a startup file that the check cannot resolve is now `HIT incomplete
  env-source <file>` (it was the note `deferred-source`), and an
  `XDG_CONFIG_HOME` that the check cannot use is `HIT incomplete env-xdg
  <file>`. The text's last line counts the findings (`FAILED n hit(s)`), or reads `ok with n notice(s) and m
  note(s)`; `--json` has `result` `notice` for a report with no finding.
