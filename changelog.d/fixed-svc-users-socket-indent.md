- The AI host's service-user check (`deploy/ai-host/svc-users/svc-users.sh`)
  now reads the `[Socket]` section of the desk socket unit as systemd does.
  An indented `ListenStream` or a tab-indented `SocketMode` was dropped from
  its listing, so a second listener or a wrong mode passed while systemd
  applied it. Blanks at either end of a line are now stripped, blank and
  comment lines are skipped, and a line it cannot read as `KEY=VALUE`, one
  that ends in a backslash, or a section header that is not closed stops the
  check instead of passing.
