- `ataniqd admin`, root's commands of a managed daemon's admin socket, run as
  root on a managed host: `break-glass list` shows the live desk control
  connections, and `break-glass open --conn CONN --lead TARGET --minutes N
  --ops OP[,OP] [--reason TEXT]` opens a window of 1 to 30 minutes on one of
  them that never allows start (a stop-only window in this phase), journaled
  with root's reason and told to the seat; `pair` shows a one-time pairing
  code only as a QR drawing and confirms the first seat credential on a typed
  `yes` (a later one needs the seat's confirmation and is refused with
  `seat-confirm-needed`); `desk unlock` and `desk brake-off --desk ACCOUNT`
  act on one desk. The client checks the socket's path (root's, mode 0600)
  and that the daemon's hello came from the configured daemon user. No build
  serves the socket yet, so on a host every command ends at exit 20 (no
  admin socket), or at exit 10 where there is no managed configuration; a
  build with a tag refuses them at exit 2.
