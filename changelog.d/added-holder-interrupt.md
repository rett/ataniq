- In the dev launch build, the holder of a managed lead can write one interrupt
  key, Escape, to its lead when the daemon requests it. It does so for every
  runtime whose screens are recorded, also for a lead that takes no messages.
  Its status says `takes_interrupt` while the lead runs, and stops saying it
  when the lead's input is broken. A client can put the interrupted message back
  into its composer, and then takes no message until the lead is stopped and
  started again. How else a client build reacts to the key has not been shown
  yet. The release and canary holders answer `disabled`.
