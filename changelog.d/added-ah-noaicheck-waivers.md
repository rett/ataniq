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
  3 when nothing else is a finding), not as a finding (`HIT`, exit 1), only
  by the narrow rule: the path of the hit is the exact spelling the check
  followed to read the file (never a cleaned or resolved one: absolute, with no
  `.`, `..` or empty part, under `/etc` or `/usr`; a `..` after a link is read
  as the kernel reads it, and a path the check builds from another, a source
  name, a home's startup files, a relative Caddy import, a glob or a walk, is
  built from its parent's spelling); no part of that spelling is a link (an
  lstat walk of exactly it finds none, a configured home or a startup or
  import folder that is a link included, and two homes that reach one folder by
  different spellings both named, whichever comes first in `/etc/passwd`); the file was reached by one name;
  every folder from the root down and the file are owned by root and not
  writable by group or others; the file was read by the check and the hit is
  the one that read gave (a hit at the same path from a walk, a folder's open
  or the release tree is not waived and marks the path, so that no line waives
  anything at it; the check tells a read's hit from another by its error and
  never by its words, since a folder that fails with EFBIG says "file too
  large" too); and every read of it returned the bytes the line pins (the
  check hashes what it parsed, never a second read made to report). A file
  reached through a link, by two names, outside `/etc` and `/usr` (a profile
  in a home, a release folder) or in a folder that is not root's stays a
  finding, and the report adds a note that says why (`NOTE waiver not applied,
  REASON: PATH`): the owner fixes the file; nothing is followed or judged name
  by name. Waiving `env-source` or `path` accepts whatever the unresolved
  source or PATH folder reaches at login: that is not pinned. A changed,
  unread or twice-differently-read file, or a waiver file that does not follow
  the grammar leaves the hit a finding, and an unusable waiver file is itself
  `HIT incomplete waivers untrusted|malformed|unreadable`. The budget, time,
  entries, bytes, memory, nesting, a walk's depth, an import chain stopped at
  its depth bound (`HIT incomplete caddy-import-depth`), a required file that
  is not there (`HIT incomplete env-file`, `HIT incomplete caddy-import`: no
  file was read, so no hash pins it), an `XDG_CONFIG_HOME` the check could not
  use (`HIT incomplete env-xdg`, its own name: whether the folders below it
  were scanned depends on other files, not on the bytes of the one that sets
  it), an input, the process list, the package database, the firewall
  listing, a unit link and a policy of the release are never waivable. A line
  covers only an incomplete result that comes from the file's own bytes: a
  result that depends on a value a home's user gave (an `XDG_CONFIG_HOME` with
  `*`, `?`, `[`, a space, a tab or a newline in it) is `HIT incomplete env-xdg` on the user's file that
  gives it, never a notice on the root file that sources below it. The
  boot check is a tripwire for the owner's own mistakes and for drift: it does
  not stop a local account that wants to hide a tool, but no local account can
  turn its own file into a notice.
