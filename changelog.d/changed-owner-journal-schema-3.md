- The owner journal's schema number is now 3, because a request's count may
  name the control principal its card belongs to. The daemon upgrades a journal
  of number 2 when it opens it, after checking it whole, and a daemon that reads
  only up to number 2 refuses the upgraded journal as one written by a newer
  schema instead of serving its cards to the scratch owner channel. A journal is
  not taken back to number 2.
