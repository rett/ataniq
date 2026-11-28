- The owner channel refuses a request that names a control principal when it
  has no way to name the principal of a card whose count was lost (no
  `PrincipalOf`). Before, such a card fell back to the scratch owner channel
  after a restart. The error is `ErrNoPrincipalOf`, and requests of no principal
  are taken as before.
