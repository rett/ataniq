- `ataniq-probe pass-fds` takes an optional `--connect FD,FD2 DEV:INO PATH`.
  It connects to the socket at `PATH` only when that entry is a socket with
  that device and inode (no link is followed), after every walk and file,
  waits up to 10 seconds for one admission byte from the holder, and places
  the connection at `FD` and `FD2`. Any failure is exit 98 and starts nothing;
  `--read` and `--write` are unchanged. Nothing passes the option yet.
