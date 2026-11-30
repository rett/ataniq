- `ah-switch stage` compares its checked copy with the live release before
  the summary and its digests: every path that is added, removed or changed
  (an execute bit alone included) is listed as expected or unexpected, and
  each unexpected file but a program of `bin/` (`MANIFEST`, `etc/`,
  `share/` or any other path) is shown as an escaped diff against the live
  copy; programs are never shown. An added or changed file outside `bin/`
  whose old or new copy holds a byte other than printable ASCII, tab and
  newline (a carriage return or a control byte, say) cannot be shown as
  text and fails the stage with `compare-failed`, naming it; only a removed
  one is listed as holding bytes that are not shown. Every path, in the
  list and in the diff headers, is printed whole and escaped, never cut
  (a path of a release is at most 255 bytes). Expected
  are a `MANIFEST` whose `id`, `counter` and `commit` lines alone differ,
  each naming its release (a `commit` value that starts with the short
  commit of the release ID), and a unit of `etc/systemd/` that differs only
  by the release ID. With no current release there is nothing to show a
  change against, so a first release is staged only from an archive with
  a matching `--second-builder-digest` (below); without one the stage fails
  with `first-release-needs-builder` before it copies anything. A
  comparison that cannot be made whole or shown whole (a read, a bound, a
  file that no longer matches its sums, a live release that does not
  verify, a line that cannot be written) fails the stage with
  `compare-failed`, before anything is signed, and keeps no copy. A diff is
  never cut: one that would pass a bound (a text file over 256 KiB, more
  than 1048576 cells to compare, a line over 512 bytes once escaped, more
  than 200 lines or 32 KiB for one file, more than 2000 lines for the
  whole comparison) fails the stage the same way, naming the path and the
  bound.
  `--second-builder-digest HEX`, for a stage from a release archive only,
  takes the SHA-256 a second builder printed for the archive (64 lowercase
  hex digits); the stage compares it with the archive's own as soon as it
  has read the archive and fails with `builder-digest-mismatch`, naming
  both, when they differ. When they are equal the archive is byte for byte
  what the tagged source builds, so every change (a program, a script, a
  unit, `MANIFEST`, a path added or removed) is expected and shown without
  a diff, and no bound of a diff can fail the stage; its last line and the
  summary's `changes:` line say that every change is explained by a
  matching second build, where otherwise they give the counts.
