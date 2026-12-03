- On the scratch machine, waiver expiry stops running dev leads. The launcher
  enforces the deadline even while the daemon is down. Its waiver-uses record
  names the open launches, marks a launch `unstoppable` when it cannot prove the stop,
  and records expiry signals with `asked_by` set to `expiry`.
