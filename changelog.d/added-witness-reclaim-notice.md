- The authority host's witness can push a notice to the owner's phone through
  the seat's notifier: on every reclaim, every claim after a yield and the
  first ownership change held for acknowledgement. A test notice the push
  service accepted at each witness start makes the notice path ready, and only
  then can `slot-policy --auto-reclaim on` succeed; a notice that is not
  delivered makes it not ready again until a later one is. New: the witness
  configuration's `notice_socket` and the notifier's `--witness-notices`.
  The witness counts a notice delivered only when the notifier's socket is
  served by the user `seat-notify`, as the kernel reports it; on a host
  without that user it has no notice path.
