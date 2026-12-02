- Stopping a scratch lead no longer signals a unit of an older epoch whose
  launch intent the registry never recorded: such a unit is shown `unknown`
  (`stale-unit`) and left alone. A late unit of a recorded launch whose reply
  was lost is still stopped.
