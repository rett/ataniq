- The authority host's pull helper `ah-fetch` no longer goes on when you were
  not shown what you decide on. A stage summary that could not be written to
  the terminal whole stops the run before the signature and removes the stage,
  and a dry run's output that could not be shown whole stops it before the
  question and keeps the signed stage for `ah-fetch --resume ID`. The result of
  the switch never depends on the terminal. The helper's check of its sandbox
  accepts only ssh's own refusal line, with at most one control byte at its
  end. The pull qualification fails a check whose evidence it could not read:
  a failed `systemctl show`, an unreadable `sshd.log` or a failed
  `nft list ruleset`.
