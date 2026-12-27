- A lead with the identity `user` has four places in its sandbox that build and
  test tools look for: a machine id of its own at `/etc/machine-id`, which stays
  the same over the starts of one workspace and does not tell the host's, an
  empty `/mnt` that it cannot write, and a new, empty temporary folder at
  `/var/tmp` and at `/run/lock`. A host without a usable machine id refuses the
  start, and so do inputs that put the lead's Qargi records
  (`qargi_records_inside`) at `/var` or `/run`, above one of the temporary
  folders. The profile digest of this identity changes, so render root's inputs
  file again with the current kit before the next start. The other identities
  are as they were. The dev agent kit takes `--tree-exclude FILE`: lines for the
  lead's `.git/info/exclude`, which the lead cannot write. Root installs the
  checked file beside the lead's other sources and pins its SHA-256, and the
  start shows it read-only. A later `--update` can replace it, with no write in
  the workspace. One without the option takes the lines away, and its step
  `inputs` says so. The holder, the probe and the starter must be of this build.
  The guide says what git does inside the sandbox, where its configuration is
  read-only.
