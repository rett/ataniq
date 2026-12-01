- `share/ah-fetch`, the authority host's pull helper, run by the owner as
  `sudo ah-fetch ID` in tmux: a thin POSIX sh wrapper whose every check of
  the fetched bytes is the installed `ah-switch`'s. It refuses unless it
  runs as root with a terminal, reads `/etc/authority-host/fetch.conf`
  line by line (`AI_HOST`, an address; `AI_PORT`; `EXPORT`; `SIGN_KEY`;
  `SIGNERS`; never sourced, each value checked), takes a single-run lock
  and needs systemd 257. It fetches the one file `EXPORT/ID.tar` with sftp
  in a transient systemd unit (a dynamic user, systemd's sandbox, address
  filters that let through only `AI_HOST`, the key, `known_hosts` and the
  batch as credentials) into a bounded tmpfs at `/run/ah-fetch/in`. The
  unit checks its own sandbox in its one, unprivileged step, then waits at
  a gate for one byte that the helper sends only once systemd's own record
  of the unit (`systemctl show`) says that check exited 0 and the gate
  runs, and only when `ah-switch netproof UNIT --allow AI_HOST` exits 0.
  Root copies the archive, runs `ah-switch stage ID --from ARCHIVE`
  (passing `--counter-jump N` and `--second-builder-digest HEX`, the
  archive's SHA-256 a second builder printed, whose shape it checks and
  which the stage compares with the archive; every pull carries it unless
  the release's only changes are the fixed ones), signs
  `SHA256SUMS` with `ssh-keygen -Y sign` in a cleared environment (the
  passphrase is the owner's consent), verifies it against
  `allowed_signers`, shows `ah-switch --dry`, asks for a yes and switches
  with hangup, interrupt and terminate ignored (the dry run and the switch
  get the same `--counter-jump N` as the stage, since the switch applies
  the counter rule again), then prints
  `ah-switch status`; the owner types the ack. Every output from the AI
  host or the switch is shown made visible, nothing typed is echoed or
  logged, and any failure stops before the signing prompt. A stage not
  switched to is kept with its archive and a root-only marker holding the
  archive's SHA-256: `--resume ID` stages it again (and reuses its
  signature only when it verifies), `--drop ID` and `--clean` remove kept
  stages, `--local FILE.tar` skips the fetch only, `--fetch-only ID` (for a
  baseline) runs the same gated fetch, keeps root's copy as
  `/var/lib/ah-fetch/ID.tar` and prints its path and SHA-256 without staging
  or signing anything, with a hint whose stage command carries
  `--second-builder-digest HEX`, `HEX` typed from an independent rebuild's
  own output and never copied from the printed SHA-256, which the stage
  compares with it (an archive of the ID already kept there
  with no marker is never replaced: every run of the ID but `--resume` is
  refused until `--drop ID` removes it), and `--self-test`
  prints the pinned unit line and the tool list and runs nothing. After a
  healthy switch it prints one notice line when the installed helper
  differs from the live release's `share/ah-fetch`, or the release has
  none, and never copies, replaces or runs that copy. An empty
  `--counter-jump` or `--second-builder-digest` is a usage error, and a
  Ctrl-C at a prompt of `--resume` removes the kept stage, its archive and
  its marker, so that a new pull of the release is not refused. The unit's
  check of its own sandbox strips the carriage return that real ssh and
  sftp put at the end of each line before it matches a refused connect,
  so that it passes on a real host, and the pull qualification's checks of
  ssh, sftp and sshd output strip it too.
