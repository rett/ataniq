- A home on btrfs starts again after a reboot. New enrollments recognise the
  store by the filesystem identifier and inode (binding version 2). Earlier
  versions pinned the device number, which btrfs assigns anew at each mount, and
  refused with `store identity mismatch`. A plain copy, a btrfs snapshot or
  another filesystem at the enrolled path is still refused. A block-level copy
  of the whole filesystem (an LVM snapshot or a `dd` image) is no longer refused
  by this check when it sits on another device. The witness head comparison is
  what detects an outdated one. Nothing detects a copy at the same head. Only
  the witness session keeps two from running at once. On xfs the identifier
  follows the block device number, so a version 2 home there is still refused
  when that number changes, by a reboot or in such a copy. Version 1 bindings
  are read as before and are not converted. Retire a version 1 home on btrfs and
  enroll a new root at the next epoch, and keep its old records. An enrollment
  that an earlier version prepared and did not finalize must start again in a
  new root. Managed commands now print the owner's next step when the binding
  does not match the store.
