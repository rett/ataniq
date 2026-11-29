- `ah-fetch`'s scan for files of the fetch unit's dynamic uid no longer reports
  a clean result it did not establish. A clean look needs a recorded status of
  0 from every `find` and nothing on its standard error; any other status, a
  status that was not recorded, or any standard error output is an incomplete
  look that stops the run, keeping and naming any file it did find. Writable
  FUSE mounts are looked at too, each by a `find` of its own, and one that
  cannot be looked at (root has no access to it, it is not there, its name
  cannot be listed) stops the run with a message that names it.
