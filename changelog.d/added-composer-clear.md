- The managed desk of a dev launch build says when a message was not sent because
  the lead's composer holds text: `not sent: the composer holds other text; stop
  and start the lead`. Before, the line was the one of a lead that is working or
  not at its prompt. The receipt's reason is `composer`, and nothing was written.
  While the lead's screen is still changing, the line stays the old one: what the
  composer holds is not certain then.
  The lead's holder can also take its own earlier, unsent message out of the
  composer before it writes a new one. This removal is switched off: it needs a
  removal key for the version of the agent, and no version has one yet. Once one
  has, a receipt with the reason `earlier-removed` says that an earlier message
  was removed, and `not-done` means that nothing of this message was written.
  Canary and scratch leads never have text removed.
