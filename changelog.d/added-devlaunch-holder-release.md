- The dev launch build of `ataniq-holder` now serves a managed launch through
  to a dev-local release under the dev waiver: after the handoff and the
  managed start it releases only with the judgement (assertion 10 excused
  while no qualification record exists), its written `judged` answer, no
  production marker and the waiver read again, and writes the event line
  `dev-local-release` first. A release build still refuses `--managed` with
  `managed-not-ready` (or `managed-tag` with the canary tag).
