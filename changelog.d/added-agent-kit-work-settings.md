- The dev agent kit takes `--settings work` for a Claude lead that does real work,
  with `--write` and `--update`. The lead then gets a second managed settings file
  of the pack's dev profile, which lets it run every shell command without asking:
  the sandbox, its own account and the network limit are the walls. The guard hook,
  the deny list and every switch stay as they are, and two more entries keep the
  managed instructions and skills on. Without the option the kit writes what it
  wrote before. An update keeps the kind of settings only when it is named again,
  and its first step says when the kind changes. That needs no define and no
  `--start fresh`. A lead with the work settings takes no message from the desk yet,
  because the send table has no row for that file.
