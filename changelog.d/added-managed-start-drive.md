- The managed daemon of the dev launch build now carries a start after the
  seat's approval through the holder's checks: it dials the holder only
  through a folder that root made, checking the peer before the first byte,
  proves itself with the launch's secret, starts the agent once and waits for
  the holder's judgement and release. On any failure it closes the launch and
  stops what started. After a restart it stops every managed lead it finds
  open, and refuses a start of a lead it has not closed yet
  (`restart-closing`). The console has words for the new reasons
  (`status-lost`, `restart-closing`, `holder-peer` and the holder's refusals
  among them). A release build still refuses `run --managed`.
