- The desk guide now describes how `ataniq-desk` authenticates the daemon:
  the desk socket must be root's, made by the system manager, and the broker
  sends nothing until the daemon's greeting has come with the kernel-checked
  credentials of the user `desk.conf` names. It no longer says the broker
  checks the socket's peer user.
