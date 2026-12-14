- Root can request an additional seat credential with `add` on `pair.code`.
  Confirmation raises a five-minute approval card for the presenting principal
  and leaves the key list unchanged. One of the 16 card slots is kept for root.
  A valid `pair --add --replace` withdraws a pending card. After revocation
  of the last owner key, plain `pair --replace` also withdraws it so owner
  recovery can proceed. Pairing status clears when the card ends. If the
  daemon cannot record the end, further adds wait for restart and recovery.
