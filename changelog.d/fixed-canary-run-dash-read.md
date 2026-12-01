- The canary run script's clean-up chain keeps waiting for the owner's key
  after a signal when `/bin/sh` is dash: a read that a trapped signal cut
  short made every later read of the same input fail at once under dash, so
  the second wait of a chain took the end of the input for a missing key.
  One no-op command with a redirection between the reads ends that state,
  and bash behaves as before.
