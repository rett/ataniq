- The installer's base phase now creates the render gate group (no members
  yet) and writes the systemd units of the render broker and its phase-1
  witness: a socket and a service each, one broker per host. Its `tmpfiles.d`
  file makes the two socket folders: the broker's owned by root with the gate
  group, the witness's by root with the broker's own group, both 0750. So the
  broker's socket is open to root and the gate group, the witness's to the
  broker's account alone; the broker may reach the internet but no local or
  private address, and the witness has no network. The units are installed,
  never enabled or started, and the owner's steps say to leave them so until
  their executables are installed. The render state folders must now lie
  directly in `/var/lib`.
