- Upgrading a seat host: the seat unit of a release built from 0.0.14 on takes
  its gate from `SEAT_GATE_ARGS`, no longer from `SEAT_GATE`. A `seat.env` that
  has only the old line leaves the new seat without a gate: it exits at once,
  and the switch fails its health check after it stopped the services. Before
  switching, add one line to `/etc/authority-host/seat/seat.env`, with the
  address and port of the old `SEAT_GATE` and the pin file the seat uses:
  `SEAT_GATE_ARGS="--gate ADDR:PORT --gate-pin-file PIN_FILE"`, for example
  `PIN_FILE` = `/etc/authority-host/seat/gate.pin`. Keep the old line for a
  rollback and any `SEAT_NOTIFY_ARGS` line. `DEPLOY.md` of the authority host
  has the step, "Upgrading a seat that has `SEAT_GATE`", and the README the
  section "Upgrading from `SEAT_GATE`".
