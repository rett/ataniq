- The control journal records seat credential additions. It syncs
  `key-add.used` before each `key-add` record and restores the marker on
  open. Older daemons cannot read a journal containing these records.
