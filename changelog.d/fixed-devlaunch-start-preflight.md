- In the dev launch build, a seat-approved start can now reach the home's bind.
  The daemon's start preflight checks the role, its registry entry, the waiver,
  the dev accounts and the host. A refusal still gives `launch-refused`, with a
  log line naming the check. Every release build still refuses `run --managed`.
