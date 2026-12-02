- The managed inputs file has a version 2 with a `card` member, root's words for
  a lead's start card: the definition revision, the provider (with its three
  launch rules, each `true`), the sandbox and egress, and the budget. Version 1
  files stay valid and raise no card. In the dev launch build only,
  `ataniqd devlaunch request-start` now plans the start card from the registry,
  the home's ledger row and that file, and shows those words with the SHA-256 of
  the file as the definition's digest; they are root's statement, not checked
  values. It still starts nothing. Every other build refuses to plan from them
  (`start-facts-unchecked`). See `docs/managed-provisioning.md`.
