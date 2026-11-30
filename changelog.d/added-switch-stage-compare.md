- `ah-switch stage` compares its checked copy with the live release before
  the summary and its digests: every path that is added, removed or changed
  (an execute bit alone included) is listed as expected or unexpected, and
  each unexpected text file of `etc/`, `share/` or `MANIFEST` is shown as an
  escaped diff against the live copy; programs are never shown. Expected
  are a `MANIFEST` whose `id`, `counter` and `commit` lines alone differ,
  each naming its release (a `commit` value that starts with the short
  commit of the release ID), and a unit of `etc/systemd/` that differs only
  by the release ID. With no current release every path is new and
  unexpected. A comparison that cannot be made whole or shown whole (a read,
  a bound, a file that no longer matches its sums, a live release that does
  not verify, a line that cannot be written) fails the stage with
  `compare-failed`, before anything is signed, and keeps no copy.
  `--second-builder-match`, for a stage from a release archive only, says
  that the archive's digest matched a second builder's: a changed program
  of `bin/` is then an expected change.
