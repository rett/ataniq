- The dev configuration kit renders `desk.conf` with a third line,
  `recordings=` and the dev layout's recordings folder, so that the desk shows
  each lead's recording state. Since an older desk refuses that key, the kit
  prints a read-only check after the file's line, `check desk.conf: ...`,
  that greps the installed desk for the words only a newer desk holds, and
  the guide's `seat-desk` step says how the line gets onto a machine that is
  already set up.
