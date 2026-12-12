- The render broker releases reserved units when a submission is refused before
  connecting (`TRANSPORT_REFUSED`) or its wall clock expires before dispatch
  (`WALL_CLOCK_SPENT`). The call still counts. Any other submission without a
  complete answer, including a failed or timed-out connection attempt, returns
  `PROVIDER_NO_ANSWER`. The outcome is uncertain and the units stay reserved.
  The witness independently checks owner signatures before registering an
  envelope, reconciling spend or releasing quarantine. The new witness refuses
  a version 1 document and the broker answers `BROKER_DOWN`.
  Before the deploy on scratch, the lead stops the dev render sockets and
  services and the owner installs or renews the dev waiver. If the witness
  restarts against version 1 state, the smoke check can fail or the witness
  can exit just after the deploy reports success. On the authority host, the
  owner retires the old slot with `anchor-retire`. On scratch, the lead moves both
  state folders aside intact, keeps them as evidence and starts the units,
  including the sockets. The owner enrolls the new instance key on the
  authority host and re-pins its verified fingerprint on Qargi's side. On
  scratch, the lead restarts the broker and re-provisions the operator
  configuration. The owner re-enters the credentials, the lead restarts the
  broker to load them, and the owner signs a new envelope for the new key.
  The lead registers it on scratch.
  See [Upgrading the dev witness](docs/render-broker.md#upgrading-the-dev-witness).
