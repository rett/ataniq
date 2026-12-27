- In the dev launch build with a verified phase 2 waiver, the managed desk
  serves `lead.send`: one message, after a fixed header line, to a running
  lead's holder, under a control window that allows send. The window status
  offers send (`offered_ops`) only while the lead's holder says in its status
  that it takes messages (`takes_messages`), which its send table decides. Each
  send has a durable admission and a receipt: `done` when submitted, `not-done`
  with the holder's reason when nothing was written, and `uncertain` otherwise.
  An uncertain send locks its launch until a later send names it. The refusal
  of a send to a locked launch names the uncertain message, so the desk can
  name it to the owner after a new login too. The daemon
  never sends again by itself, admits six sends a minute per principal and
  never stores the text. Release and canary builds, and a phase 1 waiver, have
  no send.
