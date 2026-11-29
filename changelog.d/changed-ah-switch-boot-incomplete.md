- `ah-switch boot` stops decisions at boot only for a finding of the no-AI
  check, and a switch, a rollback and a recovery pass a check whose hits are
  all notices. `ah-noaicheck` exits 1 when a hit is a finding (an agent
  binary, credential path, provider-key variable, forbidden package, unit,
  port or firewall difference, and every incomplete result the owner did not
  waive in `/etc/authority-host/noaicheck-waivers`) and 3 when there are hits
  and none is one: a waived incomplete result (a notice) or an installed
  package that is not in a filled `packages.allow` (a note). On exit 3 at
  boot, the host's stop list does not run: boot adds the result to
  `owed.json` (an outcome of direction `boot`, result `ok`, `incomplete`),
  prints it in `status`, lifts its inhibit and leaves decisions running. The
  boot says `decisions are not stopped` only after it lifted its inhibit; if
  it crashed before the lift, `status` and `ack` say decisions stay inhibited
  until the next boot qualifies `current`, and the `ack` leaves the inhibit
  for that boot to take over; for any other inhibit they name it as found. A
  boot settling a switch that was interrupted after it ended healthy does the
  same and owes that outcome marked incomplete. Any other command passes a
  check that exits 3 and prints the notices in its step line (`passed (phase
  post) with notices`), and owes nothing for them; `ah-release check` passes
  a shipped check that exits 3 the same way. An incomplete result the
  owner did not waive, or waived for a file that changed since, is a finding:
  it fails a switch as before and stops decisions at boot, as does a budget
  spent, which no waiver covers. Before, boot treated any hit as a failure
  and, with a hit, stopped decisions.
