- `ah-noaicheck` matches a glob as the invoking shell and systemd do: a name
  that begins with a dot is matched by a pattern that begins with an explicit
  dot (`. /etc/extra.d/.*.conf`, `EnvironmentFile=/etc/app.d/.*.env`) and by
  no other. Before, every dot-prefixed match was dropped, so a provider
  assignment in a dot file that such a glob reads was neither a finding nor an
  incomplete result.
