- When a lead's start found that the daemon's launch registry and the home's
  launch log hold different records at the same place, it refused that start and
  told nobody. The owner now gets the same notice as from the regular catch-up
  with the home, once for one fork. From then on every start is refused, also of
  other leads, until the next launch check on a new connection to the home,
  because two records at one place of a log that only grows are a real fork and
  not a race. Stops still work.
