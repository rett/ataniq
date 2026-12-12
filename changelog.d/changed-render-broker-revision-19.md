- The render broker releases reserved units when a submission is refused before
  connecting (`TRANSPORT_REFUSED`) or its wall clock expires before dispatch
  (`WALL_CLOCK_SPENT`). The call still counts. If the connection fails after
  it was established, `PROVIDER_NO_ANSWER` leaves the outcome uncertain and
  the units reserved. The witness independently checks owner signatures before
  registering an envelope, reconciling spend or releasing quarantine. The new
  witness refuses a version 1 document and the broker answers `BROKER_DOWN`.
  On scratch, the lead stops the dev render sockets and services before
  running the deploy. Otherwise the helper can fail after installation when
  it tries to restart an active witness. On the authority host, the owner
  retires the old slot with `anchor-retire`. On scratch, the lead moves both
  state folders aside intact, keeps them as evidence and starts the units,
  including the sockets. The owner enrolls the new instance key on the
  authority host and re-pins its verified fingerprint on Qargi's side. On
  scratch, the lead restarts the broker and re-provisions the operator
  configuration. The owner re-enters the credentials, the lead restarts the
  broker to load them, and the owner signs a new envelope for the new key.
  See [Restored AI host](docs/render-broker.md#restored-ai-host).
