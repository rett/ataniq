- Closing the seat gate client now clears the connection immediately, even
  when the client closes before its supervisor starts. The supervisor waits
  for the first session's workers to finish.
