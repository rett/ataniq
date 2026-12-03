- If a dropped desk connection still occupies the daemon's control slot, the
  broker retries a refused parent open with bounded backoff. A successful
  reconnect returns to the view tier and requires fresh approval for control.
