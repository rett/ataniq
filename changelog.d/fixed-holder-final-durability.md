- The lead holder now reports a failure if it cannot sync the exit event or
  open, sync or close the state directory after renaming `final.json`. It keeps
  the visible record even when its durability is uncertain.
