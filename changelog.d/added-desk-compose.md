- The managed desk can send a message to a lead: `m` opens a compose screen
  while the open control window's status offers send for the selected lead and
  the window holds it, and `w` asks for send where the status offers it. Only a
  daemon of the dev launch build with a phase 2 waiver offers sending. Ctrl-S
  shows the lead, the launch and the whole text as the lead receives it, header
  first, and only `y` on that prompt sends, with the guard of the stop prompt.
  The result reads `sent`, `not sent` with a plain reason (the draft is kept,
  and the next try has a new command ID) or `uncertain` (never sent again by
  itself). The next send to that launch names the uncertain one after `y`. An
  unresolved send by itself withholds no stop, start or brake-stop. `m` is not
  offered once six sends are unresolved, and at eight unresolved commands no
  start, stop, send or brake-stop is offered. When the directory shows a newer
  launch of the lead, the unresolved sends of the ended launch free their
  places, with one note that names the newest ID and says that it is unknown
  whether they arrived. The note does not replace a result on the screen, and
  the desk's exit names each of them in a line of its own. While a paste is
  open, the footer says that every key goes into it, and the confirmation marks
  blank cells at the end of a line. The text stays out of receipts, notes,
  errors and the exit diagnostic.
