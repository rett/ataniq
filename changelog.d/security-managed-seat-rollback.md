- The scratch deploy helper gates a legacy daemon install on the installed
  daemon's rollback check, run as the daemon user with the service and its
  activation sockets stopped. A failed check preserves the binaries and
  pins and restores previously active units. A candidate whose help lists
  the enrollment check follows the ordinary deploy path.
