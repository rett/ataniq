- The removal kit for development projects no longer refuses on a machine with a
  desktop session or a graphical login screen. It accepts that root may not look
  at a user-space mount point it does not search anyway, and still stops at any
  other error of its search.
