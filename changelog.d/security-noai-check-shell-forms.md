- The authority host's no-AI check no longer passes a file it may read
  differently from the shell. It now reports `incomplete` for a glob with a
  negated bracket or a character class, for a brace list in a sourced path, for
  `set -o` or a declaration with `-x` whose name is an expansion, and for a
  setting of `ZDOTDIR`, also by an assigning expansion (`${ZDOTDIR:=...}`). A
  provider name set behind `builtin` or `command`, after fish's `and`, `or`,
  `not` and `begin`, or by an assigning expansion is now a hit. Fish's `set -q`
  and `set -e` no longer count as a setting. A profile, a unit or an
  environment file that uses such a form now fails the check, so run the boot
  check after the update and before a reboot.
