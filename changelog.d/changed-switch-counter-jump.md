- `ah-switch` refuses a release whose counter is more than 8 above the
  highest counter ever attempted (a host that never switched counts as 0)
  with the new failure code `counter-jump`, at the counter step and with
  nothing run, unless `--counter-jump N` names exactly that counter: a
  counter is used for good, and a jump is now always the owner's choice.
  `--counter-jump` naming another counter, or given to `--rollback-to`,
  `status`, `boot`, `recover`, `inhibit-clear` or `ack`, is a usage error.
