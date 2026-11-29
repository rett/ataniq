- `ah-switch boot` owes the notices of its no-AI check once: the outcome of a
  boot whose check reported only notices replaces an unacknowledged outcome of
  an earlier boot with the same notices for the same release, so a host that
  boots many times with a waived result never fills `owed.json` (16 outcomes)
  and no later healthy boot fails on it. A finding, a failed requalification
  and the outcome of a switch or rollback each still owe their own outcome.
