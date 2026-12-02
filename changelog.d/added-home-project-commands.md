- `ataniq-home project seed|confirm|open --config FILE --project NAME --actor
  WORD --authorization WORD` enrolls a managed project at the home for the
  enrolled daemon, one ledger step per command: it serves the witness link,
  claims a session, opens the store with its launch log (the first managed
  command creates the log), appends and advances the step and yields the
  session. A repeated step prints `already applied`. A step whose claim
  follows a yield waits for the owner's `slot-reclaim-ack` at the witness.
  `ataniq-home pins` also prints `home_key_id`, the ledger's authority, store,
  incarnation and ID, and the launch log's `log_id` (or `log_id=absent`) once
  a binding exists, for the daemon's managed configuration.
