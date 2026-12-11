- `ataniq-render lookup` now prints the plain provider job id of the attempt,
  as the owner decided, where it printed only that a job id was recorded.
  Keys, URLs and every other field of the answer stay withheld, and a job id
  that is not plain visible ASCII, or that holds a URL, prints as
  `[withheld]`. See `docs/render-broker.md`.
