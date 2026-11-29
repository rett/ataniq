- The authority host's owner can waive an incomplete result of `ah-noaicheck`
  that is about one file, in the root-owned file
  `/etc/authority-host/noaicheck-waivers` (the file and every folder above it
  owned by root and not writable by group or others, read from the checked
  descriptor). A line is `REASON PATH SHA256` with single spaces: the reason
  word of the hit (`unreadable` for `HIT unreadable`, and for `HIT incomplete
  NAME FILE` the NAME: `path`, `env-syntax`, `env-source` or
  `release-syntax`), the exact path of the file the hit names and the sha256
  of the bytes the check read from that file, which the owner gets by copying
  the file to a place only root can write and reading and hashing that copy
  with `sha256sum`. Blank lines and `#` comment lines are allowed and nothing
  else is. A hit that matches a line is reported as a notice (`NOTICE`, exit
  3 when nothing else is a finding), not as a finding (`HIT`, exit 1), when
  the file was read by the check and the hit is the one that read gave (a hit
  at the same path from a walk, a folder's open or the release tree is not
  waived and marks the path, so that no line waives anything at it; the check
  tells a read's hit from another by its error and never by its words, since
  a folder that fails with EFBIG says "file too large" too), every read of it
  returned the bytes the line pins (the check hashes what it parsed, never a
  second read made to report), and the file and every folder above it, from
  the root down, are owned by root and not writable by group or others
  (otherwise the hit stays a finding and the report adds a note that says so;
  a profile in a home that is not root's is not waived). Waiving `env-source`
  or `path` accepts whatever the unresolved source or PATH folder reaches at
  login: that is not pinned. A changed, unread or twice-differently-read
  file, an untrusted file or folder, or a waiver file that does not follow the
  grammar leaves the hit a finding, and an unusable waiver file is itself `HIT
  incomplete waivers untrusted|malformed|unreadable`. The budget, time,
  entries, bytes, memory, nesting, a walk's depth, an import chain stopped at
  its depth bound (`HIT incomplete caddy-import-depth`), a required file that
  is not there (`HIT incomplete env-file`, `HIT incomplete caddy-import`: no
  file was read, so no hash pins it), an `XDG_CONFIG_HOME` the check could not
  use (`HIT incomplete env-xdg`, its own name: whether the folders below it
  were scanned depends on other files, not on the bytes of the one that sets
  it), an input, the process list, the package database, the firewall
  listing, a unit link and a policy of the release are never waivable.
