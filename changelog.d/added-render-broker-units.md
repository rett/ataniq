- The installer's base phase now creates the render gate group (no members,
  now or later) and writes the systemd units of the render broker and its
  phase-1 witness: a socket and a service for each, and a third socket for the
  broker, root's operator socket. Its `tmpfiles.d` file makes the three run
  folders: the broker's owned by root with the gate group and the witness's by
  root with the broker's own group, both 0750, and the operator socket's
  owned by root with mode 0711. So the broker's socket is open to root and the
  gate group, the witness's to the broker's account alone and the operator
  socket to root alone; the broker may reach the internet but no local or
  private address, and the witness has no network. The kit also makes the
  broker's packs folder, empty and root's, and names the gate peers file, which
  the owner writes by hand. The units are installed, never enabled or started,
  and the owner's steps say to leave them so until their executables are
  installed. The render state folders must now lie directly in `/var/lib`.
