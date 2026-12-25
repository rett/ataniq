- `ataniq-intake review` prints, for each path that needs its own sign-off,
  the argument `--accept-path-sha256 HEX` to paste into `integrate`: the
  SHA-256 of the raw bytes of the path, as 64 lower-case hex digits. The line
  holds only bytes that the command made, and the escaped path stands on a
  line of its own above it. `integrate` takes the flag, repeatable, makes the
  review itself first and refuses a review that moved, and a digest that no
  flagged path of that review has. A refusal of an incomplete sign-off names
  each path at the end of its own line and the argument to add on the next,
  and names a path that was accepted and is not flagged without an argument.
  Every blank in a path is shown as `\x20` there, in the refusals and in the
  reasons of the flags, so that a long path padded with blanks cannot imitate
  a line of the command. `--accept-path` stays for a path that you type
  yourself, and `--ordinary` takes neither. A value of `--accept-path` that does not unescape is no
  longer repeated in the usage error.
