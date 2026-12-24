- The lead holder now answers a control request it has carried out, such as a
  stop, before it closes its connections. A lead that ended at once could close
  them first, so the stop looked failed to the one who asked. The holder waits
  for such answers at most a quarter of a second.
