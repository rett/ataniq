- `ataniqd admin pair --add` shows the new credential's claims and waits for
  approval at the seat. Before installing an older daemon, run
  `ataniqd check-key-add-rollback --managed CONFIG` on the stopped gate to
  check for a key-add marker or journal record. Both commands also read
  control journals upgraded in place from version 1.
