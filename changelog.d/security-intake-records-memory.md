- `ataniq-intake review` and `integrate` hold a fixed number of verification
  records in memory, however many a records folder has. Before, the lookups kept
  every record of the tip, so an account that fills the folder it shares (up to
  100000 names of 1 MiB each) could make the integrating account's command run
  out of memory. `review` keeps the newest three and counts the others, and
  `integrate` keeps one and counts the matches for its refusal. The output and
  the choice of the record are the same. Every record is still read and decoded,
  so the time grows with the folder, and the quota that root sets on the
  checking account bounds it.
