- On restart the gate withdraws unfinished pairing cards and checks approved
  additions against the key list. Both the full credential ID digest and the
  public key digest must match. The daemon logs whether the key was added.
  The owner checks **Paired passkeys** at the seat. If
  the gate cannot record the outcome, it refuses `pair --add` until a later
  start records it.
