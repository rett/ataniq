- The installer's base phase now creates the render gate group (no members
  yet) and writes the systemd units of the render broker and its phase-1
  witness: a socket and a service each, one broker per host. The broker's
  socket is open to root and the gate group, the witness's to the broker's
  account alone; the broker may reach the internet but no local or private
  address, and the witness has no network. The units are installed, never
  enabled or started, and the owner's steps say to leave them so. The render
  state folders must now lie directly in `/var/lib`.
