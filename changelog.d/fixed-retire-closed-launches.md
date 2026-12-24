- A managed lead's next start now removes the runtime folders that its earlier
  launches on the same boot left behind. Before, a launch that ran kept its
  folders until the next reboot. The daemon asks the launcher to retire them
  before the start's bind, newest first and at most eight at a time. A failed
  retire never changes the start's result, but a slow removal can delay the
  start: the daemon stops waiting after three seconds, and the launcher
  finishes the removal before it serves the start. A launch of an earlier
  boot is left to the reboot, which already emptied its folders.
