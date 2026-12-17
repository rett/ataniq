- `ataniqd init --managed` now seals control history for a new identity and
  verifies it on repeat. A clean `init --restored` seals the new incarnation.
  Both commands check the state directory and its ancestors before writing
  the daemon lock or identity.
  `check-key-add-rollback` refuses missing, replaced or unsealed history even
  before the first key addition.
