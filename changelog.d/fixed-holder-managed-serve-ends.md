- The managed holder checks again that its state folder is empty just before
  it opens its event log, removes a `start.sock` that fails its check after
  binding, stops serving a refused start once its service or terminal ended,
  and ends a released start whose attach and control service ended by itself
  with `serve-ended`, exit 2, instead of 0.
