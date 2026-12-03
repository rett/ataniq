- A start card that waits for the seat now survives its lead's row leaving the
  directory and returning. The desk used to forget the card when the row left,
  so on its return it showed no comparison code and offered a second start
  request while the daemon still held the first (refused as `start-pending`).
  It now keeps the card, shows its code again once the lead's status confirms
  the same window and launch, and forgets it when the window or launch changed
  or the card ran out.
