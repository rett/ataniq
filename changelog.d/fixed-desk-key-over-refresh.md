- A key pressed while the managed desk refreshes its data now waits, with the
  note `Key waits.` if it would do something, and acts when the refresh changed
  nothing, so the `y` of a start or a stop no longer has to be pressed again. If
  anything on the screen or anything the key could act on changed, the desk still
  drops the key, sends nothing for it and shows `Key missed. Press again.` if the
  key would still do something. On the compose screen a waiting Ctrl-S is dropped,
  with that note, when you type on.
