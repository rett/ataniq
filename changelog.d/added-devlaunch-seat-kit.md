- Added a dev seat kit that renders the scratch seat's service and HTTP front
  and prints the steps for starting or restarting the daemon, pinning the
  fingerprint of its current gate listener, verifying that only
  the proxy can connect before seat startup, and pairing the owner's phone
  in an unrecorded terminal. The lead
  logs only the pairing outcome. The kit refuses an output folder at or
  below a production marker. The kit and deploy helper recognize any entry
  in a marker directory, including a filename consisting only of newlines.
