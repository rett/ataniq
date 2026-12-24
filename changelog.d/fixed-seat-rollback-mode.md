- `ataniq-seat check-journal-rollback` now refuses when the seat journal holds a
  decision on a start card whose permission mode has a capital letter, for
  example `acceptEdits`. A seat older than these modes reads such a journal as
  damaged and refuses every control decision. Before, the check passed. If this
  is the only reason it prints, a seat that knows these modes may still be
  installed.
