- The desk no longer loses a key typed in the instant after a screen appears. The
  key waits until the desk is ready for it, and acts only on the screen it was
  typed at. A new screen or, at a prompt, a resize discards it, and a later key
  that the desk accepts takes its place. A key pressed while the desk refreshes
  its data is dropped only when the refresh changed something, with the note
  `Key missed. Press again.` if it would have done something.
