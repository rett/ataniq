- Daemon shutdown can now cancel a managed start whose holder refusal is still
  being closed. Even after both launcher names settle, the daemon keeps
  retrying the close until it proves the stop or the role's launch changes.
  On narrow desks, the command ID remains visible when the refusal text
  contains parentheses.
  The dev launcher checks current instance trust before recording a refusal
  received after the holder handoff wait.
