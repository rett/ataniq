- The dev agent kit takes `--settings work` for a Claude lead that does real work,
  with `--write` and `--update`. The lead then gets a second managed settings file
  of the pack's dev profile, which lets it run every shell command without asking:
  the sandbox, its own account and the network limit are the walls. The guard hook,
  the deny list and every switch stay as they are, and two more entries keep the
  managed instructions and skills on. `--settings test` names the settings that a
  lead gets without the option. An update never changes the kind of settings
  silently: over the work settings, or over settings that the kit does not know, it
  refuses until the option names the kind, and its first step says what changes.
  That needs no define and no `--start fresh`. A lead with the work settings takes
  no message from the desk yet, because the send table has no row for that file.
