- When the daemon still reports a window request pending after the desk's card
  for it ran out, the desk keeps the connection-wide close for that request and
  no longer offers a second window request, instead of showing no request until
  the next status read shows it ended.
