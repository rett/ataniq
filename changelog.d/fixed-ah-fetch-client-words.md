- `ah-fetch` no longer lets the AI host choose its own findings. The check for a
  line that imitates the unit's probe (`ah-fetch probe:`) now runs whatever the
  client's exit status, a fetch that ended well included. `No such file` is
  worded as what the AI host's output says, not as the helper's finding that a
  release is not exported, and `No space left` becomes "too large" or "too many
  entries" only from the helper's own measure of the fetch folder (its blocks
  and entries against the tmpfs's size and inodes); otherwise it is quoted as
  the AI host's words about a folder that is not full.
