- With an active dev render service, the deploy helper refuses an unreadable
  clock or waiver timestamp and enforces the loader's five-minute allowance
  before `signed_at` during preflight. Install rechecks the prepared waiver
  immediately before the first rename so expiry during staging leaves the
  installed executables and pins in place.
