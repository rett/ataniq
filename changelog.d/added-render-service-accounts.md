- The installer's base phase now creates the system accounts of the render
  broker and its phase-1 witness, each with its own group, no supplementary
  group and no login shell, and a private state folder (mode 0700) for each.
  The read-only service-user check checks both accounts and both folders.
