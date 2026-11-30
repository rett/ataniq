- `ah-release build` refuses a path inside a release of more than 255
  bytes (`bad-name`), the USTAR limit, where it allowed 512: the builder
  and `ah-switch` now share one rule for the names, the length and the
  depth (16 folders) of a path inside a release.
