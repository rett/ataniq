- `ah-fetch` prints a tree digest next to the SHA-256 of `SHA256SUMS`, and
  repeats it above the signing prompt. `SHA256SUMS` covers file contents only,
  so a changed executable bit or an added empty folder left the digest a second
  builder compares as it was, while the helper lists both as unexpected changes.
  The tree digest is the SHA-256 of the sorted `d PATH` (folder), `x PATH` (file
  with an execute bit) and `f PATH` (other file) lines of the release folder; the
  second builder must match both digests, and the helper prints the exact command
  to run in the folder of his own build (the header and `--self-test` give it
  too).
