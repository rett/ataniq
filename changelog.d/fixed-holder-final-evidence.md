- `ataniq-holder` now reports a failure if it cannot confirm that the final
  record and event log are durable, even when `final.json` is visible. This
  includes managed sessions. The holder keeps any earlier failure status and
  omits private error details from shutdown diagnostics.
