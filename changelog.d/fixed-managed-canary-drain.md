- The managed holder can check assertion 3 under its socket filter. After the
  probe reports, the holder counts queued loopback and abstract socket
  connections on its existing listeners. It checks again just before writing the
  release frame. Any hit refuses the start.
