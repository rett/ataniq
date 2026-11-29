- The authority host guides now describe a release that is pulled, not pushed.
  `deploy/authority-host/DEPLOY.md` is rewritten for `ah-fetch`: the export
  folder on the AI host (a chrooted, read-only sftp account), the fetch key and
  the signing key on the authority host (by default
  `/root/ataniq-signing/owner_ed25519`), the helper's config (`AI_HOST` is an
  address), the fetch that runs as a transient systemd unit with a dynamic user
  and no standing account, the `--local` fallback, the rules for pasting, the
  pull by hand until the helper is installed (with the same `systemd-run` line
  the helper prints, its own check of the sandbox and the second line after
  every unit that started; systemd 256 or newer), the removal of the deploying account of an older host, and
  a failure row for every refusal and notice of the helper. The README and
  `docs/outward-keys.md` say the same: no deploy key, no `NOPASSWD` rule for the
  switch, and no release key on the laptop.
