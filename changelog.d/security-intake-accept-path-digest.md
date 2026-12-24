- `ataniq-intake integrate` takes `--accept-path-sha256 HEX`, repeatable, to
  sign off a flagged path by the SHA-256 of its raw bytes, as 64 lower-case hex
  digits. The command makes the review itself first and refuses a review that
  moved, and a digest that no flagged path of that review has. `--accept-path`
  stays for a path that you type yourself, and `--ordinary` takes neither. A
  value of `--accept-path` that does not unescape is no longer repeated in the
  usage error.
