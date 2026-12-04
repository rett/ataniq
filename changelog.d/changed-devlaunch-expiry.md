- At waiver expiry, the running dev daemon refuses new starts and requests
  stops for leads with open dispatches. The dev launcher attempts stops for
  each expired waiver it has seen, even when the daemon is down, while the
  launcher process runs and trusts its waiver-uses record. When writable, the
  record attributes delivered expiry signals with `asked_by` set to `expiry`.
  The expiry snapshot lists open launches from the trusted consumed record.
  It marks a launch `stopping` when its remaining groups await proof of exit
  after a verified SIGTERM, and `unstoppable` for other unproven stops. If the
  launcher cannot trust the consumed record, it records `launches: null` and
  `unstoppable: true`.
