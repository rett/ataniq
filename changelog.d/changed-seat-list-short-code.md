- The seat's lists of waiting desk requests, on Now and on Desk control, show
  each card's short code in place of its long id, so a request can be matched
  with the console before it is opened. The decision and the comparison of the
  code stay on the card's own page. The seat and the daemon must be updated
  together: an older seat cannot read the new list, and an older daemon sends no
  code to show.
