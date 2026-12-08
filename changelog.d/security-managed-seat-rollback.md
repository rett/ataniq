- The scratch deploy helper refuses a pre-enrollment daemon while the gate
  holds a key list (`keys.log`) or an enrollment marker (`keys.enrolled`).
  On any other managed host, before rolling back to a pre-enrollment daemon,
  stop the daemon and its activation sockets and run the installed daemon's
  `ataniqd check-legacy-rollback --managed CONFIG` as the daemon user.
  Proceed only if it verifies pristine enrollment.
