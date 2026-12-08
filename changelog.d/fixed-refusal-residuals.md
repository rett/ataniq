- Daemon shutdown can now cancel a managed start whose holder refusal is still
  being closed. The launch stays pending for recovery. On narrow desks, the
  command ID remains visible when the refusal text contains parentheses.
  The dev launcher checks current instance trust before recording a refusal
  received after the holder handoff wait.
