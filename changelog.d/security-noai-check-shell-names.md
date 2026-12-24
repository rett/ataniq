- The authority host's no-AI check now finds a provider key in forms of a shell
  file that hid it. A command behind a redirection (`2>/dev/null export
  NAME=value`) is read, and a source of a process substitution (`. <(cmd)`) is
  `incomplete`. Where a written name is a finding, a name the check cannot
  know is `incomplete`: `declare "$n=v"`, `env "$n=v" cmd`, csh's `setenv $n v`,
  fish's `set $n v` and `${!n:=v}`, and so is an option that is an expansion
  (`set $x`). `${NAME[0]:=v}` and zsh's `${=NAME:=v}` name the variable. A
  `NAME=value` among the words of any command but `alias` counts
  (`nohup env NAME=value cmd`, also `echo NAME=value`), and a command behind
  `exec`, `time`, `noglob`, `nocorrect` or `-` is read. A profile that uses
  such a form now fails the check, so run the boot check after the update and
  before a reboot.
