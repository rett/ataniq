- Added a dev seat kit that renders the scratch seat's service and HTTP front
  and prints the steps for choosing a gate port the daemon account can bind,
  starting or restarting the daemon, and pinning its current gate listener.
  The owner checks proxy-only access before seat startup. Pairing uses an
  unrecorded terminal and the lead logs only the outcome. The kit refuses an
  output folder at or below a production marker. The kit and deploy helper
  recognize newline-only filenames in marker directories.
