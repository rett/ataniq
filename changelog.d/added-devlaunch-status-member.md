- The `hello` and `status` results of the daemon may carry a `dev_launch`
  member (the waiver's digest, its eight words, when it ends, its epoch and its
  projects). Only a daemon built for the dev launch mode on a scratch machine
  sends it, never a release build, and clients refuse a malformed one.
  `ataniqd status` prints it first, as a `dev-launch` line.
