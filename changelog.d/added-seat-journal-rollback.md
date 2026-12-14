- The seat understands `key-add` cards and the `key-probation` and
  `clock-back` refusals. It syncs `key-add.used` before relaying key changes
  and before recording either refusal on any card or act.
  Before installing an older seat, stop the seat and run
  `ataniq-seat check-journal-rollback --seat-journal DIR`. Proceed only on
  exit 0. The check refuses while a writer holds the journal lock and
  checks the marker in the folder opened for that journal even if the
  folder is renamed.
