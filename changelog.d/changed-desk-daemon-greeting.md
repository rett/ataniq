- `ataniq-desk` authenticates the daemon by its greeting, not by the desk
  socket's peer credentials, which are root's once the system manager makes
  the socket and the daemon only inherits it. The broker now requires that
  root made the socket and that the daemon's first frame, a fixed greeting
  line, came with the kernel-checked credentials (SCM_CREDENTIALS) of the
  user that `desk.conf` names, before it sends a byte; a greeting without
  credentials, from another user, or after any other byte is refused. The
  daemon's desk listener sends that greeting only to a desk it admits; a peer
  whose user is not the desk's gets one version 2 `unauthorized` line and the
  connection closes, with no greeting. `desk.conf` is unchanged. The desk
  guide describes this: the desk socket must be root's, made by the system
  manager, and the broker sends nothing until the daemon's greeting has come
  with the kernel-checked credentials of the user `desk.conf` names. It no
  longer says the broker checks the socket's peer user.
