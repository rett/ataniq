- The managed desk can show whether the selected lead is being recorded. With
  the optional `desk.conf` line `recordings=ABSOLUTE_PATH` (an absolute clean
  path, at most once), the selection row shows `recording`,
  `last screen recorded TIME` (the last write in UTC), `not recorded` or
  `recording state unknown` after the view status. The desk reads the folder
  without following a link, only the headers of the newest segments and a
  bounded number of entries, off the screen and with a deadline of one
  second. It writes nothing there and never shows a path from it. Without the
  line the desk behaves as before. The AI host desk kit's check accepts
  the optional `recordings` line.
