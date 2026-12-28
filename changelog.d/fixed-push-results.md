- `ataniq-push-request --results` keeps each request's files in journal order
  after a rerun or an interrupted branch deletion. If a disk fills up, a later
  `push` or `verdict` recovers a missing failure for every push of the commit.
