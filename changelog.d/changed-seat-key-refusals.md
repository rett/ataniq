- The seat gate now reports `key-probation` before asking a key on probation
  to approve a key change or opening a removal card that would leave only
  keys on probation. A key on probation can still deny a change.
  If the gate refuses a change at commit because of probation or a clock
  rollback, it reports `key-probation` or `clock-back` respectively.
