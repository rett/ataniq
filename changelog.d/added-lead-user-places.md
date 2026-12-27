- A lead with the identity `user` has four places in its sandbox that build and
  test tools look for: a machine id of its own at `/etc/machine-id`, which stays
  the same over the starts of one workspace and does not tell the host's, an
  empty `/mnt` that it cannot write, and a new, empty temporary folder at
  `/var/tmp` and at `/run/lock`. A host without a usable machine id refuses the
  start. The profile digest of this identity changes, so render root's inputs
  file again with the current kit before the next start. The other identities
  are as they were.
