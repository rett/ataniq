- A lead with a background task that its client reports as open no longer reads
  as idle, so no message is sent to it while that task runs. The status reports
  of a task (OSC 7501 with an `id`) replaced those of the session: a session
  report hid an open task, and a task that closed left the session unknown. A
  task whose close is lost keeps the lead `working` until it is started again.
