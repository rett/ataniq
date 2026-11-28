- `ah-switch` now reads, in step 1 and before anything is stopped, moved or
  imported, the variables the `ExecStart=` lines of a release's units refer to
  (`$NAME` and `${NAME}`) and the `Environment=` lines and `EnvironmentFile=`
  files that should set them, as they are on the host, and refuses a switch
  forward when one is set by none of them (`unit-env-missing`, naming the unit,
  the variable and the file), in a dry run as in a real switch and with
  `--root`. A variable set but empty is refused too, unless the unit declares
  it optional with a `# ah-switch-optional-env: NAME` comment (the seat's
  `SEAT_NOTIFY_ARGS`); an `EnvironmentFile=-` file may be missing. A rollback
  prints a warning instead. Before, such a host failed its health check after
  the services had been stopped, as when a seat unit that took `SEAT_GATE_ARGS`
  met a `seat.env` that still held only `SEAT_GATE`.
