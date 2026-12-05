- The managed holder can check assertion 3 under its socket filter. After the
  probe reports, the holder counts queued loopback and abstract socket
  connections on its existing listeners. It checks again just before writing the
  release frame. A hit observed by either check refuses the start. A connection
  arriving after a listener's last empty read is not counted before the frame.
