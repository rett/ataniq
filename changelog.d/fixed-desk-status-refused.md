- The desk no longer ends its session, and so no longer withdraws its window
  request, when the daemon refuses a window status read, as it does when the
  lead's row leaves between the directory read and the status read. The desk
  stays connected, shows `window status unavailable` with no comparison code
  and no window controls, keeps the request and its close, and reads the status
  again on the next refresh.
