- On the scratch machine, waiver expiry stops running dev leads. The launcher
  enforces the deadline even while the daemon is down. Its waiver-uses record
  lists open launches at expiry. It marks a launch `stopping` while its
  remaining groups await proof of exit after a verified SIGTERM, and
  `unstoppable` for other unproven stops. It records expiry signals with
  `asked_by` set to `expiry`.
