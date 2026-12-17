- `ataniqd init --managed` now seals control history for a new identity and
  verifies it on repeat. A clean `init --restored` seals the new incarnation.
  `check-key-add-rollback` refuses missing, replaced or unsealed history even
  before the first key addition.
