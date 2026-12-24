- The lead registry no longer fills in a runtime or a model for a coordinator.
  Defining a coordinator without one of them is refused, and the message
  names the field. A journal written before this change, with the values
  filled in, opens and replays as before.
