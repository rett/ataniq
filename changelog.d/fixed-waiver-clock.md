- Setting the clock back no longer extends a running dev lead's waiver.
  The daemon and launcher count time asleep and keep the original deadline
  across planned restarts. A daemon upgrade from handover format 1 ends
  running leads because the old file lacks the boot deadline. After the first
  start with this build, an earlier launcher refuses every start.
