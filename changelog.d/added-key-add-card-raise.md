- Root can request an additional seat credential with `add` on `pair.code`.
  Confirmation raises a five-minute approval card for the presenting principal
  and leaves the key list unchanged. One of the 16 card slots is kept for root.
  Only a valid `pair --add --replace` can withdraw a pending card. If the
  withdrawal cannot be recorded, further adds wait for restart and recovery.
