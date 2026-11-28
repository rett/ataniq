- The record of a control card, the card the owner decides on the seat for a
  desk's control window, its renewal and the unlock of a locked desk, is built
  and tested in `internal/approval/controlcard` (schema
  `ataniq.control-card/1`, canonical bytes, digest and a fresh short code per
  card). The owner's
  decision on such a card is a passkey assertion over a new challenge domain,
  `ataniq.seat.control/1` (`ownerwire.ControlChallenge`), which a login or a
  Qargi decision never satisfies, and `card.ToolInputLabel` is the label of a
  permission card's tool input. No command raises or shows these cards yet.
