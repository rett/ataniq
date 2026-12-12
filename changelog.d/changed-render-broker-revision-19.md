- The render broker releases reserved units when a submission is refused before
  connecting (`TRANSPORT_REFUSED`) or its wall clock expires before dispatch
  (`WALL_CLOCK_SPENT`). The call still counts. The witness independently checks
  owner signatures before registering an envelope, reconciling spend or
  releasing quarantine. A version 1 document prevents the render witness unit
  from opening its state and the broker answers `BROKER_DOWN`. On upgrade,
  fence the sockets, retire the old slot with `anchor-retire`, move both dev
  state folders aside, then enroll and re-pin the new instance key. Moving the
  broker folder also removes its credentials and operator configuration from
  active use. Re-provision both and have the owner sign fresh envelopes. Follow
  the [Restored AI host steps](https://github.com/rett/ataniq/blob/master/docs/render-broker.md#restored-ai-host).
