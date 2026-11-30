- `ah-switch stage ID --from FILE.tar` stages a release archive of
  `ah-release build`: when `--from` names a regular file it is read in Go
  and refused (`archive-invalid`, `bad-entry`, `bad-name`, `empty-folder`
  or a limit's code, with nothing kept) unless every header is byte for
  byte the canonical one, the paths are sorted with each folder first and
  none twice, only folders and regular files appear, the padding is zero
  and the two zero end blocks end the file, all within the switch's entry,
  size and per-file limits. It is extracted with the import's rules for
  new files and checked as a folder is; what was parsed, written again,
  must have the archive's own length and SHA-256, which the summary prints
  as its `digest:` (the SHA-256 of `SHA256SUMS`, still the signed object,
  follows as `sums digest:`). A folder `--from` stages as before.
- The switch's import and `ah-switch stage` refuse a file with an execute
  bit outside `bin/` (`bad-mode`) and an empty folder other than `bin`,
  `etc` and `share` (`empty-folder`), the builder's own rules.
