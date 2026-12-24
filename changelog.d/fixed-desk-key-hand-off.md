- The desk no longer loses a key typed in the instant after a screen appears. The
  key waits until the desk is ready for it, and acts only on the screen it was
  typed at. A new screen discards it, and so does, at a prompt, a resize or the
  end of that prompt. A cancelling key takes its place, and another key typed
  meanwhile is dropped. A key pressed while the desk refreshes its data is dropped
  only when the refresh changed something or an earlier key waits, with the note
  `Key missed. Press again.` if it would have done something.
