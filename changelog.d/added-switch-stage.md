- `ah-switch stage ID --from INCOMING_DIR [--counter-jump N]` copies an
  incoming release folder with the switch's own import into a new
  root-owned folder of `/var/lib/authority-host/stage` (made mode 0700 the
  first time, outside `releases/`; the input must lie apart from both),
  and checks only that copy: links, special and hard-linked files, every
  name and sum of `SHA256SUMS`, no `SHA256SUMS.sig` brought with it
  (`signature-brought`), `MANIFEST` and `SHA256SUMS` in printable ASCII
  (`not-printable`), `MANIFEST` against the typed ID, the command lists,
  the units' environment and the counter rule of a switch; a units'
  environment it cannot check whole (an `EnvironmentFile=` whose specifier
  it does not resolve, so the variables are not checked), which a switch
  only notes, fails the stage with `unit-env-missing`. It then prints
  a one-screen summary, every value quoted, and the SHA-256 of
  `SHA256SUMS`, the bytes a signature covers, and exits 0; any step that
  fails exits 1 and keeps no copy. It takes the switch lock shared, never
  makes the state folder, a lock file, a journal, `deploy.json` or an
  import record, writes nothing in `releases/` and runs no file of the
  release. `--root DIR` runs it on a test tree without `--allow-exec`.
