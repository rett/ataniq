- The daemon's log now says what happened at a managed start. A refused
  preflight is logged as `start plan of ROLE: refused CODE`, which replaces the
  line with `no card is asked for`: that line was false when the refusal came
  after a card, when the desk sent the approved start or in the last check
  before the bind. The log also has a result line for each desk start that was
  admitted, in the form that a start of the root desk or the seat already had:
  it begins with `managed start of PROJECT/lead, card` and holds codes only.
