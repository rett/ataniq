- In the dev launch build, the holder's recorder reports `recording` only
  once a screen was written, and `snapshot-wait` from its attach until then.
  A connection that gives no screen within 30 seconds is ended with
  `no-snapshot` and tried again a minute later, so a lead whose output never
  comes to a quiet point no longer shows as recording while nothing is
  written.
