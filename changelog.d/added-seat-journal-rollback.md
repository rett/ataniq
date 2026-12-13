- The seat understands `key-add` cards and the `key-probation` and
  `clock-back` refusals. It syncs `key-add.used` before relaying key changes.
  Before installing an older seat, stop the seat and run
  `ataniq-seat check-journal-rollback --seat-journal DIR`. Proceed only on
  exit 0.
