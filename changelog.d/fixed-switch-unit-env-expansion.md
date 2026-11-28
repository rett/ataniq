- `ah-switch`'s unit environment check (step 1) now counts only the variables
  systemd expands in an `Exec*=` line: `$NAME` as a whole word and `${NAME}`
  anywhere, not `--opt=$NAME`, not a variable inside the word of a shell
  (`/bin/sh -c 'exec app $NAME'`), and nothing in a line whose executable has
  the `:` prefix. Before, such a line could refuse a switch for a variable
  that systemd leaves alone.
