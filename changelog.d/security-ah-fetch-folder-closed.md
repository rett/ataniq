- `ah-fetch` no longer opens its fetch folder to every account while the fetch
  runs. A privileged step of the unit gives the folder to the unit's dynamic
  user only (`chown` to the unit's user, mode 0700, never 0777); as soon as the
  unit is gone the helper takes it back (`chown root:root`, `chmod 0700`)
  before anything reads it, and after the scan for stray files it refuses any
  entry of the folder that the dynamic uid does not own ("another account wrote
  there"), so a local account cannot swap in a release that the owner then
  signs.
