- `ah-switch` now refuses a release one of whose units requires an environment
  file (`EnvironmentFile=` without a leading `-`) that does not exist, also when
  no variable is missing, because systemd would not start that unit. The check
  looked at missing variables only, so a stage passed such a release, the owner
  signed it, and the switch failed later. The refusal names the file and what to
  correct. An empty file is enough when the unit lacks no variable. A stage also
  refuses a required path with a specifier that the switch does not resolve in a
  unit that uses no variable. A glob that the switch does not read as systemd
  does (`[!a]*`, a character class, an unclosed `[`) is handled as such a path:
  the check says that it did not look. Because the file may set them, it does not
  refuse the unit's variables that are missing or empty before that path, only
  one that a later environment file sets empty. A required file that cannot be
  read no longer hides the faults of the other units, and a required path that
  is not absolute is named as such. A rollback warns and goes on.
