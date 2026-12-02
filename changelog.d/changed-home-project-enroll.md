- `ataniq-home project enroll --config FILE --project NAME --actor WORD
  --authorization WORD` replaces `project seed`, `confirm` and `open`: it
  runs the three steps in one witness session and yields once at the end, so
  a project's enrollment waits for at most one `slot-reclaim-ack` instead of
  one before each later step. A step the ledger already holds prints `already
  applied`, so running the command again finishes an enrollment that stopped
  part way.
