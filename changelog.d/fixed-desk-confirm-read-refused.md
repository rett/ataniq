- The desk now ends its session when a read it makes after you confirm an
  action and before it sends the action fails with a refusal other than
  `forbidden` (the window status read, for one). It used to treat that
  refusal as the action's own, draw another screen and show the seat comparison
  code of a request it could no longer confirm, which the earlier refused read
  had hidden. Until a pass of reads succeeds the desk treats the window status
  as unreadable.
