- The dev launch build of `ataniq-holder` (never a release build) checks its
  host and its own place at every start, before it reads its command line: it
  writes the dev mark line on standard error and refuses, exit 2, a production
  host and an executable outside the dev folder or not named as the holder
  (`--version` is exempt from the folder rule only).
