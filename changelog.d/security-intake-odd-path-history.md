- The review of a merge that the host built, in the owner channel's build, asks
  for a sign-off for a path with an odd name (a colon, a `~` and a digit, a
  control character and the like) that a commit of the branch adds and a later
  one removes, or changes and a later one changes back. Such a path enters the
  history although the net change does not show it, and its name was no reason
  for a flag before. The card lists it as `history-only` and says that it was
  flagged in a commit of the branch. A review under a policy asked for that
  sign-off already, because an odd path is never on the policy's `ordinary`
  list; the reason it prints now also says `an odd path` and why. The review of
  a lead branch without a policy flags the same paths as before. In every
  review the reason of a `history-only` flag on a path outside the net change now
  says "added and removed again, or changed and changed back".
