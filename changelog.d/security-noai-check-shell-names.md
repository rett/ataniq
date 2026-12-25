- The authority host's no-AI check now finds a provider key in forms of a shell
  file that hid it. A command behind a redirection (`2>/dev/null export
  NAME=value`) is read, and a source of what a command prints (`. <(cmd)`,
  `. /dev/stdin`, fish's `cmd | source`) is `incomplete`. So is a word behind
  `>!`, `>>!`, `>&!`, `&>!`, `&>>!` or `<>!` (`. >! file`), which is the
  redirection's file for some shells and a word of the command for others, a word
  behind the file of `&>` or `&>>` (`cmd &>file . other`), which starts another
  command in dash, each of `>>|`, `>&|`, `&>|`, `>>&|` and `>>&!` (zsh's, the last
  csh's too), a source with a descriptor where its path stands (`. 10>file`), a
  command that starts with a `<(...)`, and a
  `<(` in a `[[ ... ]]` conditional that is not closed before the `]]` or holds a
  `]]`. Where a written name
  is a finding, a name the check cannot know is `incomplete`: `declare "$n=v"`,
  `env "$n=v" cmd`, csh's `setenv $n v`, fish's `set $n v` and `${!n:=v}`, and
  so is an option that is an expansion (`set $x`). `${NAME[0]:=v}` and zsh's
  `${=NAME:=v}` name the variable. A `NAME=value` among the words of a command
  counts (`nohup env NAME=value cmd`, also `echo NAME=value`, but not those of
  `alias` or `set`), and a command behind `exec`, `time`, `noglob`, `nocorrect`
  or `-`, or right after the `]]` of a conditional, is read. An assigning
  expansion also counts in backquotes and in a here-document with an unquoted
  delimiter, a setting of `GLOBIGNORE` in every way the check reads is
  `incomplete`, and a quote that shells read differently (`"${X:-it's}"`) is
  `incomplete` and hides nothing after it, nor does an apostrophe in a comment
  between parentheses. In a fish file the words after a `(cmd)` are read as part
  of the command around it. A profile that uses such a form now fails the check,
  so run the boot check after the update and before a reboot.
