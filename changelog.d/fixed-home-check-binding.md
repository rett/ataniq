- `ataniq-home check` and `serve --check` print `home check ok` only when the
  installation binding is absent, not configured or valid for this store, and
  its ledger replays. A binding that `status` calls `invalid` or `unknown` is
  refused, with the owner's next step for an identity mismatch. The check
  before the enrollment still passes, and the check still writes nothing and
  asks no witness, so it does not find an older state restored in place. The
  advice after an identity mismatch and the guide now name the rule, not one
  filesystem: the identifier follows the block device number on some
  filesystems, for example xfs, vfat and f2fs. On ext4 or btrfs, and when you
  are not sure, do not retire the home. The guide also says that
  `btrfs subvolume show` prints a `Parent UUID` line for every subvolume, and
  that a snapshot's line holds a UUID.
