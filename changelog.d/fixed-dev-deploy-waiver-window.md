- With an active dev render service, the deploy helper refuses an unreadable
  clock or waiver timestamp and enforces the loader's five-minute allowance
  before `signed_at` during preflight.
