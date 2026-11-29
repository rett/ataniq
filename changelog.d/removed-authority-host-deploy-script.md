- `deploy/authority-host/deploy.sh`, the push driver for the authority host, is
  removed with its tests and its guide sections, and so is the deploying
  account it needed on the host: a `NOPASSWD` rule for `ah-switch --from`, an
  incoming folder and a deploy key forwarded from the laptop. Nothing pushes to
  the authority host any more; releases are pulled by the owner with
  `ah-fetch`. A host set up under the old guide removes the account by the
  steps of `DEPLOY.md`, "Removing the deploying account of an older host".
