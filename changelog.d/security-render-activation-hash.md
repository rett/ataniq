- The release activation draft includes the render broker and witness hashes
  when both executables are present. Both services and the anchor relay now
  verify their running executable against the signed record (the waiver on
  scratch) before opening state, keys or sockets.
