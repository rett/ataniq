- The dev launch build of `ataniq-home` (never a release build) checks its host
  and its own place at every start, before it reads its configuration: it
  writes the dev mark line on standard error and refuses a production host and
  an executable outside the dev folder. `serve --managed` and `project enroll`
  in that build also refuse a home, witness or daemon key listed in the
  production pins file, and every launch record it writes names the dev
  waiver's digest.
