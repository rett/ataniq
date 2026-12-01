- `ataniq-seat --seat-journal DIR` keeps the seat's own append-only journal on
  the authority host: for every control card decision the seat relays, the
  canonical bytes of the card the phone was shown, their digest, the decision,
  the assertion's credential ID and the time, written and synced before the
  decision is sent, and its outcome after; and the seat's own acts on a desk
  (close, lock, brake off, unlock). The file is `DIR/seat-journal.v1.jsonl`,
  one canonical record to a line chained by digest, with the folder at mode
  0700 and the file at 0600 under an exclusive lock. For a start card the
  digest is the `card_sha256` the home signs into the launch record, so the
  owner can compare the two without trusting the daemon. Without the flag, or
  while the journal cannot be opened, written or is full, the seat relays no
  control card decision (fixed codes `seat-journal-off`,
  `seat-journal-unusable`, `seat-journal-failed`, `seat-journal-full`);
  Qargi decisions, pairing and reading go on. A torn last line is cut and
  noted, and any other damage refuses the journal.
  `ataniq-seat journal-check --seat-journal DIR [--card-sha256 HEX]` reads it
  without a lock or a change and prints the counts, the decisions with no
  outcome, and the decisions of a digest. The seat's guard now also passes
  the control port through, which it did not before, so the control pages
  and decisions are reachable once the gate offers them.
