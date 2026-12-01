- `ah-switch stage` compares its checked copy with the live release before
  the summary and its digests: every path that is added, removed or changed
  (an execute bit alone included) is listed with its class, expected or
  unexpected, and no content of a file is ever shown. Expected by the fixed
  rules are a `MANIFEST` whose `id`, `counter` and `commit` lines alone
  differ, each naming its release (a `commit` value that starts with the
  short commit of the release ID), and a plain service unit
  `etc/systemd/system/NAME.service` that is byte-equal to the live one once
  the live release ID is replaced by the new one, `NAME` a valid plain
  systemd unit name (letters, digits and `:_.-` only, not starting with `.`
  or `-`, the whole name at most 255 bytes). No other file of
  `etc/systemd/` has a fixed rule: a drop-in of any unit, a template or an
  instance (`@`), a unit of any other type and the systemd manager's own
  configuration (`etc/systemd/system.conf.d/`, say) need a matching second
  build like any other change. Without a matching second build the
  stage's `SHA256SUMS`, the bytes the owner signs, must also be byte for
  byte the form the release builder writes of its own lines (one line
  `<sha256>  <path>` per file, sorted by path, nothing else: no blank line,
  no binary marker, a final newline); any other form fails the stage with
  `compare-failed` naming `SHA256SUMS` and saying that a matching second
  build is needed. `--second-builder-digest HEX`, for a stage
  from a release
  archive only, takes the SHA-256 a second builder printed for the archive
  (64 lowercase hex digits); the stage compares it with the archive's own
  as soon as it has read the archive and fails with
  `builder-digest-mismatch`, naming both, when they differ. When they are
  equal the archive is byte for byte what the tagged source builds, so
  every change is expected. Any other change (in `bin/`, `etc/`, `share/`
  or any other folder, added, changed or removed) fails the stage with
  `compare-failed`, naming the path and saying that a matching second
  build is needed, before anything is signed, and keeps no copy: in
  practice every pull carries the digest of an independent rebuild of the
  tag. The list's last line says either that every change is explained
  (by the fixed rules or by a matching second build) or which change needs
  a second build, and the summary's `changes:` line says which applied.
  Every path is printed whole and escaped, never cut (a path of a release
  is at most 255 bytes). With no current release no fixed rule explains
  any path, so a first release is staged only from an archive with a
  matching `--second-builder-digest`; without one the stage fails with
  `first-release-needs-builder` before it copies anything. A comparison
  that cannot be made whole (a read, a bound, a file that no longer matches
  its sums, a live release that does not verify, a line that cannot be
  written) fails the stage with `compare-failed` the same way.
