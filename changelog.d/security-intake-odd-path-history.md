- The review of a merge that the host built, in the owner channel's build, asks
  for a sign-off for a path with an odd name (a colon, a `~` and a digit, a
  control character and the like) that a commit of the branch adds and a later
  one removes. Such a path enters the history although the net change does not
  show it, and its name was no reason for a flag before. The flag is
  `history-only`, and its reason says `an odd path` and why. A review under a
  policy asked for that sign-off already, because an odd path is never on the
  policy's `ordinary` list; the reason it prints now holds these words too. The
  review of a lead branch without a policy is unchanged.
