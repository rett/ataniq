- The console started with `--daemon` no longer decides approvals at the desk.
  Its approvals view shows each card and the card's status on the seat, offers
  no sign-off, approve or deny and draws no confirm code, and says "decide on
  the seat" with the card's reference and four-word tag in the list and on the
  card. It sends no `owner.decide` to the daemon, whatever the daemon says of
  the decider's place. The pair-a-phone view is unchanged.
