- Version 2 of the managed inputs file adds a `card` member for a lead's
  definition revision, provider (with its three launch rules set to `true`),
  sandbox, egress and budget. Version 1 files stay valid and raise no card.
  The dev launch daemon plans a desk start card from the registry, the home's
  ledger row and the inputs file. The plan records root's stated values with
  the SHA-256 of the file as the definition's digest. Every other build
  refuses to plan from them (`start-facts-unchecked`).
  See `docs/managed-provisioning.md`.
