- `ah-release check` also reports the two rules the switch's import and
  `ah-switch stage` hold: a file with an execute bit outside `bin/`
  (`FAIL: exec-outside-bin`) and an empty folder other than `bin`, `etc`
  and `share` (`FAIL: empty-folder`), each with the path it is about.
