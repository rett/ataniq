- `ataniq-desk` authenticates the daemon by its greeting, not by the desk
  socket's peer credentials, which are root's once the system manager makes
  the socket and the daemon only inherits it. The broker now requires that
  root made the socket and that the daemon's first frame, a fixed greeting
  line, came with the kernel-checked credentials (SCM_CREDENTIALS) of the
  user that `desk.conf` names, before it sends a byte; a greeting without
  credentials, from another user, or after any other byte is refused. The
  daemon's desk listener sends that greeting to each admitted desk and
  nothing to a refused one. `desk.conf` is unchanged.
