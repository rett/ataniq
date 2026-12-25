- In the dev launch build with a verified phase 2 waiver, the managed desk
  serves `lead.interrupt`: one request that a running lead's holder write its
  interrupt key, under a control window that lists interrupt. The window status
  offers it (`offered_ops`) only while the lead's holder says in its status that
  it takes one (`takes_interrupt`). The daemon reads the waiver and asks the
  holder again at each interrupt, admits one to a lead in five seconds, and
  never sends one again by itself. Each interrupt has a durable admission and a
  receipt: `done` when the key was written, `not-done` when nothing was written,
  and `uncertain` otherwise. One refused before its admission is answered
  `interrupt-refused` with the reason. Release and canary builds, and a phase 1
  waiver, have no interrupt.
