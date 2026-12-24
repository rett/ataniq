- Output that scrolls blank lines off the screen in a loop no longer stalls a
  session view that keeps the rows that scroll off. 64 KiB of it could keep the
  view busy for most of a minute on the largest terminal.
