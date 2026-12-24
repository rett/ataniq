- In the dev launch build, a recorder that fell behind the lead's output no
  longer waits without an end for a fresh screen while it reports `recording`.
  After 30 seconds it reports `no-snapshot` and tries again a minute later.
  What was recorded before stays.
