- The desk no longer loses the view of a lead with little output when its
  renderer takes more than five seconds to start. The daemon now waits up to 20
  seconds for the desk to take a line of a view. When a lead's renderer has
  failed too often, the desk now shows `view failed: too many restarts` instead
  of `View unavailable`, and asks the daemon for nothing. A renderer that dies as
  soon as it is started now counts as a failure.
