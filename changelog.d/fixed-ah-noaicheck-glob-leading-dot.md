- `ah-noaicheck` matches a glob as the invoking shell and systemd do: a name
  that begins with a dot is matched by a pattern that begins with an explicit
  dot (`. /etc/extra.d/.*.conf`, `EnvironmentFile=/etc/app.d/.*.env`) and by
  no other. Before, every dot-prefixed match was dropped, so a provider
  assignment in a dot file that such a glob reads was neither a finding nor an
  incomplete result.
- `ah-noaicheck` no longer takes a glob for fully read when the profile that
  sources it changes what the glob matches, or runs a command it does not read:
  `shopt -s dotglob`, `setopt globdots`, `extglob`, `extendedglob`,
  `nocaseglob` (or `shopt`, `setopt`, `unsetopt` or `set -o` with an
  expansion), an assignment to `GLOBIGNORE`, a glob qualifier or extended
  pattern right after the sourced path (`. ~/d/*(D)`), and `eval` with an
  argument are each `HIT incomplete env-syntax FILE`. Before, a provider
  assignment in a dot file such a profile read, or in what `eval` ran, was
  neither a finding nor an incomplete result.
