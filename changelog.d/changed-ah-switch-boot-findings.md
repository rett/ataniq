- `ah-switch boot` stops decisions at boot for any finding of the no-AI check,
  and a switch, a rollback and a recovery fail on any finding. Every
  incomplete result is a finding (a profile that sources a file by a path the
  check cannot resolve, a file it cannot parse, a spent budget, a missing
  list), and nothing accepts one: the owner fixes the cause and runs the check
  again before the next boot (see the README's "After a package update,
  before a reboot"). An installed package that is not in a filled
  `packages.allow` is a note: the check exits 0, boot qualifies `current` and
  nothing is owed. Before, boot treated any hit as a failure, an unlisted
  package included, and stopped decisions.
